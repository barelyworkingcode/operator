package serve

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/protocol"
)

func (s *session) startEcho(info reqInfo, f protocol.Frame) {
	var p struct {
		Events int `json:"events"`
	}
	if len(f.Params) > 0 {
		if err := json.Unmarshal(f.Params, &p); err != nil {
			s.refuse(info, protocol.CodeBadParams, "echo params are {\"events\": N}", "")
			return
		}
	}
	if p.Events < 0 || p.Events > maxEchoEvents {
		s.refuse(info, protocol.CodeBadParams, fmt.Sprintf("events is 0 to %d", maxEchoEvents), "")
		return
	}
	c := s.begin(info, true)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.echo(c, p.Events)
	}()
}

func (s *session) echo(c *call, events int) {
	for seq := 1; seq <= events; seq++ {
		ev, _ := json.Marshal(map[string]int{"seq": seq})
		if !s.emit(c, protocol.Frame{ID: c.id, Type: protocol.TypeEvent, Event: ev}) {
			s.abort(c)
			return
		}
	}
	end := protocol.Frame{ID: c.id, Type: protocol.TypeEnd}
	for {
		select {
		case f, ok := <-c.inbox:
			if !ok || f.Type == protocol.TypeEnd {
				s.finish(c, end, nil)
				return
			}
			if !s.emit(c, f) {
				s.abort(c)
				return
			}
		case <-c.ctx.Done():
			return
		}
	}
}

// abort ends a request whose frame could not be written, unless the output
// itself is dead or the request already ended: a request never ends silently.
func (s *session) abort(c *call) {
	if s.out.Err() != nil {
		return
	}
	perr := &protocol.Error{Code: protocol.CodeFailed, Message: "a frame for this request could not be sent"}
	s.finish(c, errorFrame(c.id, perr), perr)
}

func (s *session) stream(f protocol.Frame) {
	c := s.lookup(f.ID)
	switch {
	case c == nil:
		// A request may have just ended; ids are reused, so a late frame is dropped.
	case c.events && f.Type == protocol.TypeEnd:
		s.finish(c, protocol.Frame{ID: c.id, Type: protocol.TypeEnd}, nil)
	case c.inbox == nil:
		s.finish(c, errorFrame(c.id, &protocol.Error{Code: protocol.CodeBadFrame, Message: fmt.Sprintf("method %q has no byte stream", c.method)}),
			errors.New("frame sent to a request without a stream"))
	case len(f.Data) > protocol.MaxDataBytes:
		s.finish(c, errorFrame(c.id, &protocol.Error{Code: protocol.CodeBadFrame, Message: fmt.Sprintf("a data frame holds at most %d bytes", protocol.MaxDataBytes)}),
			errors.New("data frame too large"))
	default:
		select {
		case c.inbox <- f:
		case <-c.ctx.Done():
		}
	}
}

func (s *session) cancel(f protocol.Frame) {
	c := s.lookup(f.ID)
	if c == nil {
		return
	}
	if c.events {
		s.finish(c, protocol.Frame{ID: c.id, Type: protocol.TypeEnd}, nil)
		return
	}
	perr := &protocol.Error{Code: protocol.CodeCancelled, Message: "the caller cancelled the request"}
	s.finish(c, errorFrame(c.id, perr), perr)
}

// endStreams runs at EOF: each open stream drains what it has read, then ends.
func (s *session) endStreams() {
	s.mu.Lock()
	var ending []*call
	for _, c := range s.open {
		if c.inbox != nil {
			close(c.inbox)
		}
		if c.events {
			ending = append(ending, c)
		}
		if c.held {
			c.cancel()
		}
	}
	s.mu.Unlock()
	for _, c := range ending {
		s.finish(c, protocol.Frame{ID: c.id, Type: protocol.TypeEnd}, nil)
	}
}

func (s *session) begin(info reqInfo, stream bool) *call {
	c := &call{reqInfo: info}
	c.ctx, c.cancel = context.WithCancel(s.ctx)
	if stream {
		c.inbox = make(chan protocol.Frame, inboxFrames)
	}
	s.mu.Lock()
	s.open[info.id] = c
	s.mu.Unlock()
	return c
}

func (s *session) lookup(id string) *call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.open[id]
}

// emit sends a non-final frame; it fails once the request has ended.
func (s *session) emit(c *call, f protocol.Frame) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		return false
	}
	return s.out.Write(f) == nil
}

func (s *session) requestOf(f protocol.Frame) Request {
	return Request{ID: f.ID, Method: f.Method, Trace: f.Trace, Params: f.Params, Caller: s.caller}
}

func (s *session) finishResult(c *call, result any, err error, nilEnds bool) {
	switch {
	case err != nil:
		s.finish(c, errorFrame(c.id, asProtocolError(err)), err)
		return
	case nilEnds && result == nil:
		s.finish(c, protocol.Frame{ID: c.id, Type: protocol.TypeEnd}, nil)
		return
	}
	b, merr := json.Marshal(result)
	if merr != nil {
		perr := &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("encode the result: %v", merr)}
		s.finish(c, errorFrame(c.id, perr), perr)
		return
	}
	s.finish(c, protocol.Frame{ID: c.id, Type: protocol.TypeResponse, Result: b}, nil)
}

// finish sends the one final frame of a request. A request that already ended
// sends nothing, so a cancel and a result never both reach the wire.
func (s *session) finish(c *call, f protocol.Frame, cause error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.done {
		return
	}
	c.done = true
	s.mu.Lock()
	if s.open[c.id] == c {
		delete(s.open, c.id)
	}
	s.mu.Unlock()
	c.cancel()
	if err := s.out.Write(f); err != nil && s.out.Err() == nil {
		// The frame itself failed (too large), not the connection: answer an error, never silence.
		cause = &protocol.Error{
			Code: protocol.CodeFrameTooLarge, Message: fmt.Sprintf("the %s answer does not fit in one frame: %v", c.method, err),
			Hint: "ask for less: a smaller -n, or read the files of the session directly",
		}
		_ = s.out.Write(errorFrame(c.id, cause.(*protocol.Error)))
	}
	s.log(c.reqInfo, cause)
}

// refuse ends a request that never started.
func (s *session) refuse(info reqInfo, code, message, hint string) {
	perr := &protocol.Error{Code: code, Message: message, Hint: hint}
	_ = s.out.Write(errorFrame(info.id, perr))
	s.log(info, perr)
}

// reject answers a frame that is not a request.
// An error frame ends the request it names, so a bad frame on an open id ends that request.
func (s *session) reject(id string, perr *protocol.Error) {
	if c := s.lookup(id); c != nil {
		s.finish(c, errorFrame(c.id, perr), perr)
		return
	}
	_ = s.out.Write(errorFrame(validID(id), perr))
}

// holdForOwner announces an ask and waits for its outcome. It returns true when the owner said yes; any
// other end finishes the request here. A caller that goes away first cancels the ask.
func (s *session) holdForOwner(c *call, ask owner.Ask, held <-chan owner.AskOutcome) bool {
	ev, _ := json.Marshal(map[string]owner.Ask{"ask": ask})
	if !s.emit(c, protocol.Frame{ID: c.id, Type: protocol.TypeEvent, Event: ev}) {
		s.srv.owner.CancelAsk(ask.ID, owner.AskCancelled)
		return false
	}
	select {
	case out := <-held:
		switch out.Answer {
		case owner.AskYes:
			return true
		case owner.AskExpired:
			perr := &protocol.Error{Code: protocol.CodeTimedOut, Message: fmt.Sprintf("The owner did not answer %s (%s) in time.", ask.Command, ask.ID), Hint: "run it again when the owner is back"}
			s.finish(c, errorFrame(c.id, perr), perr)
		default:
			perr := &protocol.Error{Code: protocol.CodeForbidden, Message: fmt.Sprintf("The owner said no to %s (%s).", ask.Command, ask.ID), Hint: "Do not look for another way."}
			s.finish(c, errorFrame(c.id, perr), perr)
		}
	case <-c.ctx.Done():
		s.srv.owner.CancelAsk(ask.ID, owner.AskCancelled)
	}
	return false
}

// denied is the one authorization call of a request: it decides, records, and refuses. asked is true
// when the caller may run the method once the owner says yes.
func (s *session) denied(info reqInfo, f protocol.Frame) (refused, asked bool) {
	t := targetOf(f)
	if d, marked := WrapperMarkerRefusal(f); marked {
		name := t.Name
		if f.Method == "ask" {
			name = t.To
		}
		s.srv.authz.Record(d, s.caller, f.Method, name, info.trace)
		s.auditShell(d, f.Method, name, info.trace)
		s.refuse(info, d.Code, d.Message, d.Hint)
		return true, false
	}
	d := s.srv.authz.Authorize(s.caller, s.proof, f.Method, t)
	s.srv.authz.Record(d, s.caller, f.Method, t.Name, info.trace)
	s.auditShell(d, f.Method, t.Name, info.trace)
	switch d.Outcome {
	case authz.Allow:
		return false, false
	case authz.AskOwner:
		return false, true
	}
	s.refuse(info, d.Code, d.Message, d.Hint)
	return true, false
}

// auditShell writes the authz.chief_shell line for a request of a chief-started shell, on every request but hello.
func (s *session) auditShell(d authz.Decision, method, target, trace string) {
	if s.caller.ShellStarter == "" || method == "hello" {
		return
	}
	c := s.caller
	if !c.Remote() {
		c.Node = cmp.Or(s.srv.NodeName(), "local")
	}
	s.srv.authz.AuditShell(d, c, method, target, trace)
}

// WrapperMarkerRefusal refuses a send, an ask that is delivered to an agent (not --no-forward) or a queued outbox put whose body holds an op
// wrapper tag, before anything is queued, whoever the sender. It reads the fields the handlers queue.
func WrapperMarkerRefusal(f protocol.Frame) (authz.Decision, bool) {
	var p struct {
		Text, Question, Recommendation, To string
		NoForward                          bool `json:"no_forward"`
	}
	if f.Method != "send" && f.Method != "ask" && f.Method != "outbox.put" {
		return authz.Decision{}, false
	}
	_ = json.Unmarshal(f.Params, &p)
	// A record-only ask reaches no agent. session.ask delivers to `to` even with no_forward, so only an ask
	// with no `to` is record-only.
	if f.Method == "ask" && p.NoForward && p.To == "" {
		return authz.Decision{}, false
	}
	if !protocol.ContainsWrapperMarker(p.Text + "\n" + p.Question + "\n" + p.Recommendation) {
		return authz.Decision{}, false
	}
	return authz.Decision{
		Outcome: authz.Refuse, Code: protocol.CodeForbidden, Reason: "wrapper marker",
		Message: "This needs the operator: the message text contains an op wrapper marker.",
		Hint:    "Remove the marker from the text and send it again.",
	}, true
}
