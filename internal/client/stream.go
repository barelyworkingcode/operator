package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"barelyworkingcode/operator/internal/protocol"
)

// ErrStreamEnded is returned when the host ended a stream with end and no result.
var ErrStreamEnded = errors.New("the host ended the stream with no result")

const streamBuffer = 256

type openStream struct {
	frames chan protocol.Frame
	gone   chan struct{} // closed when the caller stops reading
}

// deliver hands an event, or the final frame of a stream, to its reader. A frame for an id
// that is not an open stream is dropped. last removes the stream.
func (c *Conn) deliver(f protocol.Frame, last bool) {
	c.mu.Lock()
	st := c.streams[f.ID]
	if last {
		delete(c.streams, f.ID)
	}
	c.mu.Unlock()
	if st == nil {
		return
	}
	select {
	case st.frames <- f:
	case <-st.gone:
	}
}

// Stream sends one request and gives each event to onEvent. It returns at the response (decoded
// into result), at an error (a *protocol.Error), or at end (ErrStreamEnded). When ctx ends first
// it sends cancel and returns ctx.Err(); an error from onEvent does the same and is returned.
func (c *Conn) Stream(ctx context.Context, method string, params any, onEvent func(json.RawMessage) error, result any) error {
	req, err := c.request("", method, params)
	if err != nil {
		return err
	}
	st := &openStream{frames: make(chan protocol.Frame, streamBuffer), gone: make(chan struct{})}
	req.ID = register(c, c.streams, st)

	abandon := func() {
		close(st.gone)
		drop(c, c.streams, req.ID)
		_ = c.out.Write(protocol.Frame{ID: req.ID, Type: protocol.TypeCancel})
	}
	if err := c.out.Write(req); err != nil {
		drop(c, c.streams, req.ID)
		return fmt.Errorf("send %s: %w", method, err)
	}
	// A stream is silent when nothing happens, so a ping on a timer tells a quiet node from a hung one.
	tick := time.NewTicker(QuietAfter)
	defer tick.Stop()
	var pinged chan error
	for {
		select {
		case <-tick.C:
			if pinged == nil {
				pinged = c.pingAsync(ctx)
			}
		case err := <-pinged:
			pinged = nil
			if pingUnanswered(ctx, err) {
				abandon()
				return &HungError{PID: c.pid, Method: method}
			}
		case f := <-st.frames:
			done, err := c.streamFrame(f, method, onEvent, result)
			if err != nil && !done {
				abandon()
			}
			if done || err != nil {
				return err
			}
		case <-c.done:
			for {
				select {
				case f := <-st.frames:
					if done, err := c.streamFrame(f, method, onEvent, result); done || err != nil {
						return err
					}
				default:
					c.mu.Lock()
					defer c.mu.Unlock()
					return c.readErr
				}
			}
		case <-ctx.Done():
			abandon()
			return ctx.Err()
		}
	}
}

// streamFrame returns done when f ended the stream; err is then its outcome.
func (c *Conn) streamFrame(f protocol.Frame, method string, onEvent func(json.RawMessage) error, result any) (done bool, err error) {
	switch f.Type {
	case protocol.TypeEvent:
		if onEvent == nil {
			return false, nil
		}
		return false, onEvent(f.Event)
	case protocol.TypeEnd:
		return true, ErrStreamEnded
	}
	return true, answer(f, method, result)
}
