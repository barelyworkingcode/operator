package session

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// sider is a harness that answers a side question on a fork of its conversation.
type sider interface {
	side(ctx context.Context, m Message) (string, error)
}

var errSideHeld = errors.New("the harness takes no side question")

// sideRefusal is the harness's refusal of a fork or of its prompt.
type sideRefusal string

func (r sideRefusal) Error() string { return string(r) }

// isBtw is true for a send of "/btw <question>" to a headless session whose harness forks its conversation.
func isBtw(rec *Record, text string) bool {
	q, ok := strings.CutPrefix(text, "/btw ")
	if !ok || strings.TrimSpace(q) == "" || isTerminalSession(rec) {
		return false
	}
	a, ok := adapter.Lookup(rec.Meta().Adapter)
	if !ok {
		return false
	}
	_, fork := a.(adapter.Forker)
	return fork
}

// btw asks the question on a fork of the conversation and answers with the fork's reply; the running turn goes on.
func (m *Manager) btw(ctx context.Context, rec *Record, run Running, p SendParams, req serve.Request, hasImages bool) (SendResult, error) {
	if hasImages {
		return SendResult{}, badParams("a /btw question takes text alone, so the images were not sent")
	}
	before := rec.Status()
	refused := func(msg string) error {
		return &protocol.Error{Code: protocol.CodeFailed, Message: msg, Hint: "op wait local/" + rec.Name()}
	}
	pr, ok := run.(sider)
	if !ok {
		return SendResult{}, refused(fmt.Sprintf("session local/%s is %s, so /btw was not sent", rec.Name(), before.State))
	}
	msg := Message{Text: p.Text, From: req.Caller, Trace: req.Trace, Re: p.Re, Authority: m.authorityOf(req.Caller)}
	answer, err := pr.side(ctx, msg)
	switch {
	case errors.Is(err, errSideHeld):
		return SendResult{}, refused(fmt.Sprintf("session local/%s is %s, so /btw was not sent", rec.Name(), rec.Status().State))
	case errors.As(err, new(sideRefusal)):
		return SendResult{}, refused(fmt.Sprintf("%s refused /btw: %v", rec.Name(), err))
	case err != nil:
		return SendResult{}, refused(fmt.Sprintf("%s gave no answer to /btw", rec.Name()))
	}
	after := rec.Status()
	return SendResult{Name: rec.Name(), StateBefore: before.State, StateAfter: after.State, Unanswered: after.Unanswered, Btw: answer}, nil
}

// side writes the fork request and waits, outside p.mu, for the fork's answer, which it journals.
func (p *proc) side(ctx context.Context, m Message) (string, error) {
	f, ok := p.a.(adapter.Forker)
	p.mu.Lock()
	held := p.held || p.stopReason != ""
	p.mu.Unlock()
	if !ok || held {
		return "", errSideHeld
	}
	line, ch := f.Fork(wrapMessage(m, p.rec.Dir()))
	p.sendMu.Lock()
	_, err := p.stdin.Write(line)
	p.sendMu.Unlock()
	if err != nil {
		return "", err
	}
	select {
	case r := <-ch:
		if r.Error != "" {
			return "", sideRefusal(r.Error)
		}
		if err := p.rec.AppendOut(r.Echo); err != nil {
			p.logError("session.transcript", err)
		}
		return r.Text, nil
	case <-p.exited:
		return "", ErrNotRunning
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// writeSide writes a fork's next request. The stdout pump calls it on its own goroutine, since sendMu may be held across a blocked write.
func (p *proc) writeSide(line []byte) {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if _, err := p.stdin.Write(line); err != nil {
		p.logError("session.btw", err)
	}
}
