package serve

import (
	"context"
	"encoding/json"
	"fmt"

	"barelyworkingcode/operator/internal/protocol"
)

// Stream is the event side of one request served by a StreamHandler.
type Stream struct {
	s *session
	c *call
}

// StreamHandler serves a request that sends events before its result. Its (result, nil) ends
// the request with a response and (nil, err) with an error. When Done fires first, the server
// has already sent end and drops what the handler returns.
type StreamHandler func(ctx context.Context, req Request, s *Stream) (any, error)

func (s *Server) HandleStream(method string, h StreamHandler) { rated(method); s.streams[method] = h }

// Event sends one event frame. It fails once the request has ended.
func (st *Stream) Event(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode an event: %w", err)
	}
	return st.s.sendFrame(st.c, protocol.Frame{ID: st.c.id, Type: protocol.TypeEvent, Event: b})
}

// sendFrame emits f on c and names the request when it has already ended.
func (s *session) sendFrame(c *call, f protocol.Frame) error {
	if !s.emit(c, f) {
		return fmt.Errorf("the %s request has ended", c.method)
	}
	return nil
}

// Done is closed when the request ends for any reason: the caller's end or cancel, the end of
// its input, or a connection that can no longer be written.
func (st *Stream) Done() <-chan struct{} { return st.c.ctx.Done() }

func (s *session) startStream(info reqInfo, f protocol.Frame, h StreamHandler) {
	c := s.begin(info, false)
	c.events = true
	st := &Stream{s: s, c: c}
	req := Request{ID: f.ID, Method: f.Method, Trace: f.Trace, Params: f.Params, Caller: s.caller}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		result, err := h(c.ctx, req, st)
		if err != nil {
			s.finish(c, errorFrame(c.id, asProtocolError(err)), err)
			return
		}
		b, merr := json.Marshal(result)
		if merr != nil {
			perr := &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("encode the result: %v", merr)}
			s.finish(c, errorFrame(c.id, perr), perr)
			return
		}
		s.finish(c, protocol.Frame{ID: c.id, Type: protocol.TypeResponse, Result: b}, nil)
	}()
}
