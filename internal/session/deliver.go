package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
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
	p.preempt(ctx, m)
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
		if p.a.Caps().SequentialTurns {
			// drainNext already delivered it from inbox/ while this call waited for sendMu.
			st := p.rec.Status()
			p.mu.Unlock()
			return Receipt{ID: m.ID, ReceivedAt: time.Now().UTC(), Before: st.State, After: st.State, Unanswered: st.Unanswered}, nil
		}
		// The switch back delivered it from the inbox while this call waited for sendMu.
		p.mu.Unlock()
		return Receipt{}, ErrAttached
	}
	st := p.rec.Status()
	before, turns := st.State, st.Turns
	if p.a.Caps().SequentialTurns && p.inTurn {
		p.mu.Unlock()
		return Receipt{ID: m.ID, ReceivedAt: time.Now().UTC(), Before: before, After: before, Unanswered: st.Unanswered}, nil
	}
	p.mu.Unlock()

	return p.deliverOne(ctx, m, before, turns)
}

// deliverOne writes m to stdin, awaits any prompt reply, and records the receipt under p.mu.
// The caller holds p.sendMu and must not hold p.mu.
func (p *proc) deliverOne(ctx context.Context, m Message, before State, turns int) (Receipt, error) {
	cleared, err := p.coldClear(ctx, -1)
	if err != nil {
		p.rec.discard(m.ID)
		return Receipt{}, err
	}
	if cleared {
		turns = p.rec.Status().Turns
	}

	wire, echo, reply, wrapped := p.wire(m)
	h := p.rec.turnWatch.Load()
	p.mu.Lock()
	opensTurn := !p.inTurn
	track := p.a.Caps().ReplaysInput && wrapped != ""
	switch {
	case track:
		p.untaken = append(p.untaken, untakenMsg{text: wrapped, opens: opensTurn && len(p.untaken) == 0 && !p.takenOpen})
		p.storeBacklog()
	case p.inTurn:
		p.turnJoined++
	}
	watchTurn := p.rec.Status().Turns + 1
	if h != nil {
		// Before the write, so a fast turn end finds the message already bound.
		h.message(p.rec, m.ID, watchTurn, opensTurn)
	}
	p.mu.Unlock()
	if !m.NoTurnNote && m.From.Carrier != noticeCarrier && isChiefRecord(p.rec) {
		noteChiefInput(p.rec, m.Topic)
	}
	if len(echo) > 0 {
		p.mu.Lock()
		p.pendingEcho = echo
		p.mu.Unlock()
	}
	if _, err := p.stdin.Write(wire); err != nil {
		if len(echo) > 0 {
			p.mu.Lock()
			p.pendingEcho = nil
			p.mu.Unlock()
		}
		if track {
			p.mu.Lock()
			p.takeInput(wrapped, false)
			p.mu.Unlock()
		}
		if h != nil {
			h.forget(p.rec, m.ID, watchTurn)
		}
		p.rec.discard(m.ID)
		return Receipt{}, fmt.Errorf("write to the harness of %s: %w", p.rec.Name(), err)
	}
	handled, err := p.awaitReply(ctx, m.ID, reply)
	if h != nil && (handled || err != nil) {
		h.forget(p.rec, m.ID, watchTurn)
	}
	if err != nil {
		return Receipt{}, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.flushEchoLocked()
	ended := p.rec.Status().State.Ended()
	if !handled && !ended {
		switch {
		case m.From.Carrier != noticeCarrier:
			p.noticeTurn = ""
		case opensTurn && p.rec.Status().Turns == turns:
			p.noticeTurn = m.Text
		}
	}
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

// drainNext delivers the oldest waiting inbox message after a sequential turn ends.
// Launched in a goroutine from afterTurn so the stdout pump never waits on p.sendMu.
func (p *proc) drainNext() {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()

	p.mu.Lock()
	if p.held || p.released || p.stopReason != "" {
		p.mu.Unlock()
		return
	}
	select {
	case <-p.exited:
		p.mu.Unlock()
		return
	default:
	}
	m, ok, err := p.rec.nextInbox()
	if err != nil {
		p.logError("session.inbox", err)
		p.mu.Unlock()
		return
	}
	if !ok {
		if p.inTurn {
			if err := p.settleAfterWrite(); err != nil {
				p.logError("session.state", err)
			}
			p.refreshStall()
			p.syncCold()
		}
		p.mu.Unlock()
		return
	}
	st := p.rec.Status()
	before, turns := st.State, st.Turns
	p.mu.Unlock()

	if _, err := p.deliverOne(context.Background(), m, before, turns); err != nil {
		p.logError("session.send", err)
	}
}

// flushEchoLocked appends a staged EchoUser line to out.jsonl once. The caller holds p.mu.
func (p *proc) flushEchoLocked() {
	if len(p.pendingEcho) == 0 {
		return
	}
	echo := p.pendingEcho
	p.pendingEcho = nil
	if err := p.rec.AppendOut(echo); err != nil {
		p.logError("session.transcript", err)
	}
}

// nextInbox returns the oldest message waiting in inbox/, or false when none waits.
func (r *Record) nextInbox() (Message, bool, error) {
	entries, err := os.ReadDir(filepath.Join(r.dir, inboxDir))
	if err != nil {
		return Message{}, false, fmt.Errorf("read the inbox of %s: %w", r.meta.Name, err)
	}
	for _, de := range entries {
		if de.IsDir() || strings.HasPrefix(de.Name(), ".") {
			continue
		}
		var m Message
		if err := readJSON(filepath.Join(r.dir, inboxDir, de.Name()), &m); err != nil {
			return Message{}, false, fmt.Errorf("read %s from the inbox of %s: %w", de.Name(), r.meta.Name, err)
		}
		return m, true, nil
	}
	return Message{}, false, nil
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
// that does not echo user messages also gets the out.jsonl line to append once stdin.Write succeeds.
// A harness that answers a prompt without a turn also gets a channel for that answer.
// The last value is the wrapped text, empty for a raw slash send.
func (p *proc) wire(m Message) ([]byte, []byte, <-chan adapter.PromptReply, string) {
	var echo []byte
	if m.RawSlash {
		if e, ok := p.a.(adapter.UserEchoer); ok {
			echo = e.EchoUser(m.Text)
		}
		if rm, ok := p.a.(adapter.ReplyMessager); ok {
			b, ch := rm.MessageWithReply(m.Text)
			return b, echo, ch, ""
		}
		return p.a.Message(m.Text), echo, nil, ""
	}
	wrapped := wrapMessage(m, p.rec.Dir())
	if e, ok := p.a.(adapter.UserEchoer); ok {
		echo = e.EchoUser(wrapped)
	}
	return p.a.Message(wrapped), echo, nil, wrapped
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

// preemptNote ends a notice that an owner message interrupted, when the node sends it again.
const preemptNote = "(preempted by an owner message; sent again)"

// preempt cancels an open turn a notice started when the owner's message arrives, so the owner never waits
// behind a monitor turn. The notice goes again once the session rests after the owner's turn.
func (p *proc) preempt(ctx context.Context, m Message) {
	if !m.From.Human {
		return
	}
	if _, ok := p.a.(adapter.Interrupter); !ok {
		return
	}
	p.mu.Lock()
	text := p.noticeTurn
	if !p.inTurn || text == "" || p.held {
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	if _, err := p.Cancel(ctx, CancelBy{Role: protocol.RoleOperator}, m.Trace, true); err != nil {
		p.logError("session.preempt", err)
		return
	}
	p.mu.Lock()
	p.resend = strings.TrimSuffix(text, "\n") + "\n" + preemptNote
	p.mu.Unlock()
}

// sendAgain delivers a preempted notice as a new notice.
func (p *proc) sendAgain(text string) {
	msg, err := p.rec.enqueue(text, nil, protocol.Caller{Carrier: noticeCarrier, Role: roleMonitor}, telemetry.NewTrace())
	if err == nil {
		_, err = p.Deliver(context.Background(), msg)
	}
	if err != nil && !errors.Is(err, ErrAttached) {
		p.logError("session.notice", err)
	}
}

// untakenMsg is a message written to a harness that replays its input, until the harness replays it.
type untakenMsg struct {
	text  string
	opens bool // written while nothing was open or untaken, so its receipt, not its replay, starts its turn
}

// takeInput drops the oldest untaken message whose text is text. With taken, the harness replayed it,
// so its turn runs until the next turn end. It reports whether that message waited behind other
// input, so its replay starts a turn no receipt began. The caller holds p.mu.
func (p *proc) takeInput(text string, taken bool) bool {
	i := slices.IndexFunc(p.untaken, func(u untakenMsg) bool { return u.text == text })
	if i < 0 {
		return false
	}
	queued := !p.untaken[i].opens
	p.untaken = slices.Delete(p.untaken, i, i+1)
	p.takenOpen = p.takenOpen || taken
	p.storeBacklog()
	return queued
}

// storeBacklog publishes what a harness that replays its input may still run: the messages it has not
// taken, and one for a taken message whose turn has not ended. One store, so a reader never sees a
// taken message counted in neither. The caller holds p.mu.
func (p *proc) storeBacklog() {
	n := int32(len(p.untaken))
	if p.takenOpen {
		n++
	}
	p.rec.backlog.Store(n)
}
