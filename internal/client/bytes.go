package client

import (
	"context"
	"encoding/json"
	"fmt"

	"barelyworkingcode/operator/internal/protocol"
)

// ByteStream is one open byte-stream request.
type ByteStream struct {
	c      *Conn
	id     string
	frames chan protocol.Frame
}

// OpenBytes sends the request of a byte stream. The host's frames come on Frames.
func (c *Conn) OpenBytes(ctx context.Context, method string, params any) (*ByteStream, error) {
	req, err := c.request("", method, params)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	frames := make(chan protocol.Frame, streamBuffer)
	req.ID = register(c, c.bytes, frames)
	if err := c.out.Write(req); err != nil {
		drop(c, c.bytes, req.ID)
		return nil, fmt.Errorf("send %s: %w", method, err)
	}
	return &ByteStream{c: c, id: req.ID, frames: frames}, nil
}

// routeBytes gives a frame of a byte stream to its reader and closes the reader's channel after
// the final frame. It reports whether f belonged to one.
func (c *Conn) routeBytes(f protocol.Frame) bool {
	c.mu.Lock()
	ch := c.bytes[f.ID]
	final := f.Type == protocol.TypeResponse || f.Type == protocol.TypeError || f.Type == protocol.TypeEnd
	if ch != nil && final {
		delete(c.bytes, f.ID)
	}
	c.mu.Unlock()
	if ch == nil {
		return false
	}
	select {
	case ch <- f:
	case <-c.stop:
	}
	if final {
		close(ch)
	}
	return true
}

// endBytes closes every open byte stream's channel once the connection has ended.
func (c *Conn) endBytes() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, ch := range c.bytes {
		close(ch)
		delete(c.bytes, id)
	}
}

// Frames carries the data and control frames, then the one final frame (response, error or
// end). It is closed after the final frame, or when the connection ends first.
func (s *ByteStream) Frames() <-chan protocol.Frame { return s.frames }

// Data sends keystrokes or output bytes, in frames of at most protocol.MaxDataBytes.
func (s *ByteStream) Data(b []byte) error {
	for len(b) > 0 {
		n := min(len(b), protocol.MaxDataBytes)
		if err := s.c.out.Write(protocol.Frame{ID: s.id, Type: protocol.TypeData, Data: b[:n]}); err != nil {
			return fmt.Errorf("send data: %w", err)
		}
		b = b[n:]
	}
	return nil
}

func (s *ByteStream) Control(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode a control message: %w", err)
	}
	if err := s.c.out.Write(protocol.Frame{ID: s.id, Type: protocol.TypeControl, Control: raw}); err != nil {
		return fmt.Errorf("send control: %w", err)
	}
	return nil
}

// End tells the host this side is done; the host answers with its own final frame.
func (s *ByteStream) End() error {
	if err := s.c.out.Write(protocol.Frame{ID: s.id, Type: protocol.TypeEnd}); err != nil {
		return fmt.Errorf("send end: %w", err)
	}
	return nil
}
