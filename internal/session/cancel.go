package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// CancelWait is how long a cancel waits for the tool to end the turn. After it the session shows
// cancel_at in ps, and End session is the way out. It is a constant on purpose.
const CancelWait = 10 * time.Second

const (
	reasonCancelled = "cancelled"
	reasonRequested = "requested"
	reasonLate      = "late"

	cancelCommand    = "cancel"
	cancelledCommand = "cancelled"

	cutToolCall = "tool_call"
	cutReply    = "reply"
)

// ErrNoInterrupt is the error of a Cancel on a session that has no harness turn to end.
var ErrNoInterrupt = errors.New("the session has no turn to interrupt")

type CancelParams struct {
	Name string `json:"name"`
	Wait *bool  `json:"wait,omitempty"` // absent means true
}

type CancelResult struct {
	Name    string `json:"name"`
	State   State  `json:"state"`
	Reason  string `json:"reason"`
	Changed bool   `json:"changed"`        // a request went to the harness
	Settled bool   `json:"settled"`        // the turn has ended; true when Changed is false
	Cut     string `json:"cut,omitempty"`  // "tool_call" | "reply" | "" (the turn had finished); only when Settled and Changed
	Call    string `json:"call,omitempty"` // the interrupted call, "Name: first line" cut to 120 runes; with Cut tool_call
}

// CancelBy is who asked. Session is the caller's session name when the caller is a chief, else "".
type CancelBy struct{ Role, Session string }

// cancelState is one cancel in flight. The proc's mu guards every field but the two channels.
type cancelState struct {
	at    time.Time
	by    CancelBy
	trace string
	call  string // the newest open tool call when the request went out

	timer *time.Timer
	late  chan struct{} // closed when CancelWait passes with the turn still open
	done  chan struct{} // closed when the turn ends, or the session does

	cut, cutCall string // set before done closes: what the cancel interrupted
}

// MarkerInfo is what a cancel or cancelled marker of the transcript carries.
type MarkerInfo struct {
	Command  string   `json:"command"` // "cancel" | "cancelled"
	Role     string   `json:"role,omitempty"`
	By       string   `json:"by,omitempty"`
	At       string   `json:"at,omitempty"`
	Cut      string   `json:"cut,omitempty"`
	Call     string   `json:"call,omitempty"`
	Messages []string `json:"messages,omitempty"`
}

// markerLine is the out.jsonl line of a marker; Type is markerType.
type markerLine struct {
	Type string `json:"type"`
	MarkerInfo
}

func (m *Manager) cancel(ctx context.Context, req serve.Request) (any, error) {
	var p CancelParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`cancel params are {"name"}`)
	}
	rec, run, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	target := "local/" + rec.Name()
	if isTerminalSession(rec) {
		return nil, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("session %s runs the tool's terminal, so there is no turn to cancel", target),
			Hint: "press the tool's own key in the Terminal view: op attach " + target,
		}
	}
	if st := rec.Status(); st.State == Attached {
		return nil, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("session %s is attached to a terminal, so the cancel was not sent", target),
			Hint: "quit the terminal first",
		}
	}
	if state, reason, gone := ended(rec); gone {
		perr := notRunning(rec, state, reason)
		perr.Message = fmt.Sprintf("session %s is %s, so nothing was cancelled", target, state)
		return nil, perr
	}
	if run == nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("session %s has no running harness", target), Hint: "run: op ps"}
	}
	wait := p.Wait == nil || *p.Wait
	by := CancelBy{Role: req.Caller.Role}
	if by.Role == protocol.RoleChief {
		by.Session = req.Caller.Session
	}
	res, err := run.Cancel(ctx, by, req.Trace, wait)
	if errors.Is(err, ErrNotRunning) {
		st := rec.Status()
		return nil, notRunning(rec, st.State, st.Reason)
	}
	if err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) {
			return nil, perr
		}
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("session %s did not take the cancel: %v", target, err), Hint: "op stop " + target}
	}
	return res, nil
}

// Cancel asks the harness to end the turn it runs, through the adapter's own interrupt. It never
// signals the process group: the session, its conversation and its worktree stay. With wait it
// returns when the turn has ended or CancelWait has passed.
func (p *proc) Cancel(ctx context.Context, by CancelBy, trace string, wait bool) (CancelResult, error) {
	c, res, err := p.requestCancel(by, trace)
	if err != nil || c == nil {
		return res, err
	}
	// The send lock is free here, so a message is not held up by the wait.
	if wait {
		select {
		case <-c.done:
		case <-c.late:
		case <-ctx.Done():
			return CancelResult{}, ctx.Err()
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cancelResult(c), nil
}

// requestCancel sends the request under the send lock. It returns the cancel in flight, or a result
// when there is none to wait for.
func (p *proc) requestCancel(by CancelBy, trace string) (*cancelState, CancelResult, error) {
	ia, ok := p.a.(adapter.Interrupter)
	if !ok {
		return nil, CancelResult{}, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("the tool of %s cannot be interrupted", p.rec.Name()),
			Hint: "op stop local/" + p.rec.Name(),
		}
	}
	p.sendMu.Lock()
	defer p.sendMu.Unlock()

	p.mu.Lock()
	select {
	case <-p.exited:
		p.mu.Unlock()
		return nil, CancelResult{}, ErrNotRunning
	default:
	}
	if p.held {
		p.mu.Unlock()
		return nil, CancelResult{}, ErrAttached
	}
	if !p.inTurn {
		p.logCancel(by, trace)
		res := p.cancelResult(nil)
		p.mu.Unlock()
		return nil, res, nil
	}
	if c := p.cancel; c != nil {
		// A second cancel joins the first and sends nothing.
		p.logCancel(by, trace)
		p.mu.Unlock()
		return c, CancelResult{}, nil
	}
	lines := ia.Interrupt()
	if lines == nil {
		p.mu.Unlock()
		return nil, CancelResult{}, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("the tool of %s has not named its turn yet, so the cancel was not sent", p.rec.Name()),
			Hint: "try again in a moment",
		}
	}
	c := &cancelState{at: time.Now().UTC(), by: by, trace: trace, late: make(chan struct{}), done: make(chan struct{})}
	if n := len(p.calls); n > 0 {
		c.call = p.calls[n-1].Line
	}
	// The marker and the event go out before the request, so neither can follow what the harness says next.
	if err := p.rec.AppendOut(p.markerBytes(MarkerInfo{Command: cancelCommand, Role: by.Role, By: by.Session, At: c.at.Format(time.RFC3339Nano)})); err != nil {
		p.mu.Unlock()
		return nil, CancelResult{}, fmt.Errorf("write to the log of %s: %w", p.rec.Name(), err)
	}
	p.cancel = c
	p.update(Event{Kind: protocol.EventCancel, Reason: reasonRequested, Role: by.Role, By: by.Session, Trace: trace}, nil)
	p.logCancel(by, trace)
	c.timer = time.AfterFunc(CancelWait, func() { p.cancelLate(c) })
	p.mu.Unlock()

	for _, line := range lines {
		if _, err := p.stdin.Write(line); err != nil {
			p.mu.Lock()
			if p.cancel == c {
				p.endCancel()
			}
			p.mu.Unlock()
			return nil, CancelResult{}, fmt.Errorf("write to the harness of %s: %w", p.rec.Name(), err)
		}
	}
	return c, CancelResult{}, nil
}

// cancelResult reads the state now. A nil c is a cancel that found no turn open. The caller holds p.mu.
func (p *proc) cancelResult(c *cancelState) CancelResult {
	st := p.rec.Status()
	res := CancelResult{Name: p.rec.Name(), State: st.State, Reason: st.Reason, Settled: true}
	if c == nil {
		return res
	}
	res.Changed = true
	select {
	case <-c.done:
		res.Cut, res.Call = c.cut, c.cutCall
	default:
		res.Settled = false
	}
	return res
}

// cancelLate runs CancelWait after the request: when the turn is still open, ps shows it.
func (p *proc) cancelLate(c *cancelState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel != c {
		return
	}
	at := c.at
	p.update(Event{Kind: protocol.EventCancel, Reason: reasonLate, Role: c.by.Role, By: c.by.Session, Trace: c.trace}, func(s *Status) { s.CancelAt = &at })
	close(c.late)
}

// endCancel drops a cancel in flight without a marker: the session ended or the request failed.
// The caller holds p.mu.
func (p *proc) endCancel() {
	c := p.cancel
	if c == nil {
		return
	}
	p.cancel = nil
	c.timer.Stop()
	select {
	case <-c.late:
	default:
		close(c.late)
	}
	close(c.done)
}

// settleCancel is the cancel half of the rest rule: the reason the session rests with, and the
// outcome marker. It runs before the turn is counted, so the marker precedes the state event.
// The caller holds p.mu.
func (p *proc) settleCancel(interrupted bool, reason string) string {
	c := p.cancel
	if c == nil {
		return reason
	}
	cut, call := "", ""
	if interrupted {
		switch {
		case c.call != "":
			cut, call = cutToolCall, c.call
		case len(p.calls) > 0:
			cut, call = cutToolCall, p.calls[len(p.calls)-1].Line
		case p.turnText:
			cut = cutReply
		}
	}
	info := MarkerInfo{Command: cancelledCommand, At: time.Now().UTC().Format(time.RFC3339Nano), Cut: cut, Call: call, Messages: p.turnMessages()}
	if err := p.rec.AppendOut(p.markerBytes(info)); err != nil {
		p.logError("session.transcript", err)
	}
	c.cut, c.cutCall = cut, call
	p.endCancel()
	return reasonCancelled
}

func (p *proc) markerBytes(info MarkerInfo) []byte {
	b, _ := json.Marshal(markerLine{Type: markerType, MarkerInfo: info})
	return b
}

// turnMessages are the ids of the messages sent after the one that opened the open turn. The
// events file is the only place they are kept, so a restart of the node loses none.
func (p *proc) turnMessages() []string {
	raw, _, err := readLines(filepath.Join(p.rec.Dir(), eventsFile), 0)
	if err != nil {
		return nil
	}
	var ids []string
	for _, line := range raw {
		var ev Event
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch {
		case ev.Kind == EventTurn:
			ids = nil
		case ev.Kind == EventMessage && ev.MessageID != "":
			ids = append(ids, ev.MessageID)
		}
	}
	if len(ids) > 0 {
		ids = ids[1:]
	}
	return ids
}

func (p *proc) logCancel(by CancelBy, trace string) {
	who := by.Role
	if by.Session != "" {
		who += " " + by.Session
	}
	msg := fmt.Sprintf("cancel of %s requested by %s", p.rec.Name(), who)
	if !p.inTurn {
		msg = fmt.Sprintf("cancel of %s: no turn open (requested by %s)", p.rec.Name(), by.Role)
	}
	_ = p.logger.Log(telemetry.Entry{
		Time: time.Now(), Level: "info", Msg: msg, Op: "session.cancel", Status: "ok", Trace: trace, Session: p.rec.Name(),
	})
}

func (t *termProc) Cancel(context.Context, CancelBy, string, bool) (CancelResult, error) {
	return CancelResult{}, ErrNoInterrupt
}
