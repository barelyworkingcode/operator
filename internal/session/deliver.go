package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
)

const titleRunes = 60

var ErrAttached = errors.New("the session is attached; the message waits in the inbox")

// Deliver writes m to the harness, then records the receipt: the message event, busy, and the
// move from inbox/ to sent/, under the session's lock so a turn end cannot fall between them.
//
// The write itself runs outside that lock. A harness that stops reading stdin until its stdout
// is drained would otherwise wait on the pump, and the pump on the lock. A write that cannot
// finish ends when the harness does, which Stop makes happen. A message that did not reach the
// harness leaves the inbox, so no later wait mistakes it for work in flight.
func (p *proc) Deliver(ctx context.Context, m Message) (Receipt, error) {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()

	p.mu.Lock()
	if p.held {
		p.mu.Unlock()
		return Receipt{}, ErrAttached
	}
	select {
	case <-p.exited:
		p.mu.Unlock()
		p.rec.discard(m.ID)
		return Receipt{}, ErrNotRunning
	default:
	}
	if !p.rec.queued(m.ID) {
		// The switch back delivered it from the inbox while this call waited for sendMu.
		p.mu.Unlock()
		return Receipt{}, ErrAttached
	}
	before, turns := p.rec.Status().State, p.rec.Status().Turns
	p.mu.Unlock()

	cleared, err := p.coldClear(ctx, -1)
	if err != nil {
		p.rec.discard(m.ID)
		return Receipt{}, err
	}
	if cleared {
		turns = p.rec.Status().Turns
	}

	wire, reply, err := p.wire(m)
	if err != nil {
		p.rec.discard(m.ID)
		return Receipt{}, err
	}
	if _, err := p.stdin.Write(wire); err != nil {
		p.rec.discard(m.ID)
		return Receipt{}, fmt.Errorf("write to the harness of %s: %w", p.rec.Name(), err)
	}
	handled, err := p.awaitReply(ctx, m.ID, reply)
	if err != nil {
		return Receipt{}, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	ended := p.rec.Status().State.Ended()
	if !handled {
		p.inTurn = !ended
	}

	from := m.From
	msgEv := Event{Kind: EventMessage, MessageID: m.ID, From: &from, Trace: m.Trace}
	if !handled {
		msgEv.Turn = turns + 1
	}
	errs := []error{
		p.rec.Update(msgEv, func(s *Status) {
			s.Received++
			if !handled {
				s.Unanswered++
			}
			if s.Title == "" {
				s.Title = titleOfMessage(m)
			}
		}),
	}
	if !ended && !handled {
		errs = append(errs, p.rec.Update(Event{Kind: EventState, State: Busy, Reason: "message", MessageID: m.ID, Trace: m.Trace}, func(s *Status) {
			s.State, s.Reason = Busy, "message"
		}))
	}
	errs = append(errs, p.rec.markSent(m.ID), p.rec.markConversationUsed())
	receipt := Receipt{
		ID: m.ID, ReceivedAt: time.Now().UTC(), Before: before, After: p.rec.Status().State,
		Unanswered: p.rec.Status().Unanswered,
	}
	if !ended && !handled && p.rec.Status().Turns > turns {
		// A turn ended while the write ran. The pump saw the message in the inbox and kept the
		// session busy; with the receipt made, the idle rule is due again.
		errs = append(errs, p.settleAfterWrite())
	}
	p.refreshStall()
	p.syncCold()
	return receipt, errors.Join(errs...)
}

// settleAfterWrite applies the rest rule for a turn end that came before the receipt.
// The caller holds p.mu.
func (p *proc) settleAfterWrite() error {
	empty, err := p.rec.InboxEmpty()
	if err != nil || !empty {
		return err
	}
	p.inTurn = false
	turns := p.rec.Status().Turns
	_, err = p.rec.settle(nil, "turn_end", "", turns, func(s *Status) { s.Unanswered = 0 })
	return err
}

// discard removes a queued message that will not be delivered, and wakes the waiters that saw it.
func (r *Record) discard(id string) {
	r.mu.Lock()
	if r.trash != "" {
		r.mu.Unlock()
		return
	}
	err := os.Remove(filepath.Join(r.dir, inboxDir, id+".json"))
	removeMessageImages(r.dir, id)
	r.mu.Unlock()
	if err == nil {
		_ = r.Update(Event{}, nil)
	}
}

// titleOf is the first line of a message, cut at 60 code points, with no ellipsis.
func titleOf(text string) string {
	return firstLine(text, titleRunes)
}

// titleOfMessage is titleOf the text, or [image: <label>] for a message with images and no text.
func titleOfMessage(m Message) string {
	if strings.TrimSpace(m.Text) == "" && len(m.Images) > 0 {
		return "[image: " + m.Images[0].Name + "]"
	}
	return titleOf(m.Text)
}

func (p *proc) Hold(trace string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.exited:
		return false, nil
	default:
	}
	if empty, err := p.rec.InboxEmpty(); err != nil || !empty {
		return false, err
	}
	ok, err := p.rec.UpdateIf(func(s Status) bool { return s.State == Idle || s.State == NeedsYou },
		Event{Kind: EventState, State: Attached, Reason: reasonAttach, Trace: trace},
		func(s *Status) { s.State, s.Reason = Attached, reasonAttach })
	if err != nil && ok {
		_, _ = p.rec.settle(func(s Status) bool { return s.State == Attached }, reasonAttachFailed, trace, 0, nil)
		return false, err
	}
	p.held = ok
	if ok {
		p.stopStall()
		p.stopCold()
	}
	return ok, err
}

// queued is true while the message's file is in inbox/.
func (r *Record) queued(id string) bool {
	_, err := os.Stat(filepath.Join(r.dir, inboxDir, id+".json"))
	return err == nil
}

// wire is the harness input for m: wrapped text, or the typed line for a raw slash send. A harness
// that answers a prompt without a turn also gets a channel for that answer.
func (p *proc) wire(m Message) ([]byte, <-chan adapter.PromptReply, error) {
	if m.RawSlash {
		if e, ok := p.a.(adapter.UserEchoer); ok {
			if err := p.rec.AppendOut(e.EchoUser(m.Text)); err != nil {
				return nil, nil, fmt.Errorf("record the message for %s: %w", p.rec.Name(), err)
			}
		}
		if rm, ok := p.a.(adapter.ReplyMessager); ok {
			b, ch := rm.MessageWithReply(m.Text)
			return b, ch, nil
		}
		return p.a.Message(m.Text), nil, nil
	}
	wrapped := wrapMessage(m, p.rec.Dir())
	if e, ok := p.a.(adapter.UserEchoer); ok {
		if err := p.rec.AppendOut(e.EchoUser(wrapped)); err != nil {
			return nil, nil, fmt.Errorf("record the message for %s: %w", p.rec.Name(), err)
		}
	}
	return p.a.Message(wrapped), nil, nil
}

// awaitReply waits, outside p.mu, for the harness's answer to a raw prompt. Handled is true when the harness
// consumed the line and started no turn. A refusal or an exit removes the message from the inbox.
func (p *proc) awaitReply(ctx context.Context, id string, reply <-chan adapter.PromptReply) (bool, error) {
	if reply == nil {
		return false, nil
	}
	select {
	case r := <-reply:
		if r.Error != "" {
			p.rec.discard(id)
			return false, fmt.Errorf("%s refused the message: %s", p.rec.Name(), r.Error)
		}
		return r.Handled, nil
	case <-p.exited:
	case <-ctx.Done():
	}
	p.rec.discard(id)
	return false, fmt.Errorf("%s gave no answer to the message", p.rec.Name())
}
