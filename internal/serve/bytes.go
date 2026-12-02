package serve

import (
	"context"
	"encoding/json"
	"fmt"

	"barelyworkingcode/operator/internal/protocol"
)

// Bytes is the data and control side of one request served by a BytesHandler.
type Bytes struct {
	s    *session
	c    *call
	recv chan protocol.Frame
}

// BytesHandler serves a request with a two-way byte stream. Its (result, nil) ends the request
// with a response, (nil, err) with an error and (nil, nil) with end. The handler runs on after
// a cancel, which the server has already answered, so it can undo what it did; its context is
// then done.
type BytesHandler func(ctx context.Context, req Request, b *Bytes) (any, error)

func (s *Server) HandleBytes(method string, h BytesHandler) { rated(method); s.bytes[method] = h }

// Data sends the bytes in data frames of at most protocol.MaxDataBytes. It fails once the request has ended.
func (b *Bytes) Data(p []byte) error {
	for len(p) > 0 {
		n := min(len(p), protocol.MaxDataBytes)
		if err := b.s.sendFrame(b.c, protocol.Frame{ID: b.c.id, Type: protocol.TypeData, Data: p[:n]}); err != nil {
			return err
		}
		p = p[n:]
	}
	return nil
}

// Control sends one control frame. It fails once the request has ended.
func (b *Bytes) Control(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode a control message: %w", err)
	}
	return b.s.sendFrame(b.c, protocol.Frame{ID: b.c.id, Type: protocol.TypeControl, Control: raw})
}

// Recv carries the caller's data and control frames. It is closed at the caller's end, at its
// cancel and at the end of its input.
func (b *Bytes) Recv() <-chan protocol.Frame { return b.recv }

// forward moves the caller's frames to recv and closes it at the caller's end, when the request
// ends or when the input does. After that it drops what still arrives, so the read loop never blocks.
func (b *Bytes) forward() {
	open := true
	closeRecv := func() {
		if open {
			open = false
			close(b.recv)
		}
	}
	defer closeRecv()
	for {
		select {
		case f, ok := <-b.c.inbox:
			if !ok {
				return
			}
			if f.Type == protocol.TypeEnd {
				closeRecv()
				continue
			}
			if !open {
				continue
			}
			select {
			case b.recv <- f:
			case <-b.c.ctx.Done():
				return
			}
		case <-b.c.ctx.Done():
			return
		}
	}
}

func (s *session) startBytes(info reqInfo, f protocol.Frame, h BytesHandler) {
	c := s.begin(info, true)
	b := &Bytes{s: s, c: c, recv: make(chan protocol.Frame, inboxFrames)}
	req := Request{ID: f.ID, Method: f.Method, Trace: f.Trace, Params: f.Params, Caller: s.caller}
	go b.forward()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		result, err := h(c.ctx, req, b)
		switch {
		case err != nil:
			s.finish(c, errorFrame(c.id, asProtocolError(err)), err)
			return
		case result == nil:
			s.finish(c, protocol.Frame{ID: c.id, Type: protocol.TypeEnd}, nil)
			return
		}
		raw, merr := json.Marshal(result)
		if merr != nil {
			perr := &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("encode the result: %v", merr)}
			s.finish(c, errorFrame(c.id, perr), perr)
			return
		}
		s.finish(c, protocol.Frame{ID: c.id, Type: protocol.TypeResponse, Result: raw}, nil)
	}()
}
