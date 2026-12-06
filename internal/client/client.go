package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/transport"
)

var ErrHostOutdated = errors.New("the host's op is older than this caller accepts")

// A call that gets no answer for QuietAfter sends a ping; a ping with no answer for PingWithin
// ends the call with a HungError. The two add up to the 30 s a caller waits on a hung node.
const (
	QuietAfter = 15 * time.Second
	PingWithin = 15 * time.Second
)

// HungError says the node on the other end took the call and the ping and answered neither.
type HungError struct {
	PID    int // the node's pid when the transport knows it, else 0
	Method string
}

func (e *HungError) Error() string {
	if e.PID > 0 {
		return fmt.Sprintf("the node (pid %d) did not answer %s or a ping within %d s; it is hung. Run `sample %d` (Linux: `kill -QUIT %d`) to see where, then `op node down`",
			e.PID, e.Method, int((QuietAfter+PingWithin)/time.Second), e.PID, e.PID)
	}
	return fmt.Sprintf("the node did not answer %s or a ping within %d s; it is hung. Find its pid with `op node top` or `ps`, run `sample <pid>`, then `op node down`",
		e.Method, int((QuietAfter+PingWithin)/time.Second))
}

// peerPID is implemented by a connection that knows the process at its far end.
type peerPID interface{ PeerPID() int }

type Conn struct {
	Hello protocol.HelloResult

	pid int

	rwc   io.ReadWriteCloser
	out   *protocol.Writer
	trace string
	done  chan struct{} // closed when the read loop ends
	stop  chan struct{} // closed by Close, so a read loop blocked on a byte stream's reader returns
	once  sync.Once

	mu      sync.Mutex
	pending map[string]chan protocol.Frame
	streams map[string]*openStream
	bytes   map[string]chan protocol.Frame // open byte streams
	nextID  int
	readErr error // set before done closes
}

// Connect dials, sends hello and checks both versions. The error wraps
// transport.ErrNoOp, wraps ErrHostOutdated (naming both versions), or is a
// *protocol.Error (caller_outdated).
func Connect(ctx context.Context, t transport.Transport, trace string) (*Conn, error) {
	return ConnectAs(ctx, t, trace, "")
}

// ConnectAs is Connect that names the session the caller runs in; "" names none.
func ConnectAs(ctx context.Context, t transport.Transport, trace, session string) (*Conn, error) {
	return ConnectHello(ctx, t, trace, protocol.Hello{Session: session})
}

// ConnectHello is Connect with a caller-built hello. The version and build fields are filled in;
// the session, role and node the caller sets are sent as they are.
func ConnectHello(ctx context.Context, t transport.Transport, trace string, hello protocol.Hello) (*Conn, error) {
	ours, err := protocol.Current()
	if err != nil {
		return nil, err
	}
	rwc, err := t.Dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("dial the %s host: %w", t.Kind(), err)
	}
	c := &Conn{
		rwc:     rwc,
		out:     protocol.NewWriter(rwc),
		trace:   trace,
		done:    make(chan struct{}),
		pending: map[string]chan protocol.Frame{},
		streams: map[string]*openStream{},
		bytes:   map[string]chan protocol.Frame{},
		stop:    make(chan struct{}),
	}
	if pp, ok := rwc.(peerPID); ok {
		c.pid = pp.PeerPID()
	}
	go c.readLoop()

	if hello.Credential == "" {
		hello.Credential = ambient.get(t.Kind())
	}
	if hello.Token == "" {
		if hk, ok := t.(interface{ HostKey() string }); ok {
			hello.Token = hk.HostKey()
		}
	}
	if hello.Token == "" {
		hello.Token = ambientTok.get(t.Kind())
	}
	hello.Version, hello.OpVersion, hello.Commit = ours, buildinfo.Version, buildinfo.Commit
	if err := c.Call(ctx, "hello", hello, &c.Hello); err != nil {
		_ = c.Close()
		return nil, err
	}
	if !ours.Accepts(c.Hello.Version) {
		_ = c.Close()
		return nil, fmt.Errorf("%w: the host speaks protocol %d, this op needs at least %d",
			ErrHostOutdated, c.Hello.Proto, ours.MinProto)
	}
	return c, nil
}

func (c *Conn) readLoop() {
	defer close(c.done)
	in := protocol.NewReader(c.rwc)
	for {
		f, err := in.Next()
		var fe *protocol.FrameError
		switch {
		case errors.As(err, &fe):
			continue
		case err != nil:
			c.mu.Lock()
			c.readErr = fmt.Errorf("the host connection ended: %w", err)
			c.mu.Unlock()
			c.endBytes()
			return
		}
		if c.routeBytes(f) {
			continue
		}
		switch f.Type {
		case protocol.TypeResponse, protocol.TypeError:
			c.mu.Lock()
			ch := c.pending[f.ID]
			delete(c.pending, f.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- f
				continue
			}
			c.deliver(f, true)
		case protocol.TypeEvent:
			c.deliver(f, false)
		case protocol.TypeEnd:
			c.deliver(f, true)
		}
	}
}

// Call sends one request and waits for its response. A host error comes back as a *protocol.Error.
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	return c.CallTrace(ctx, "", method, params, result)
}

// CallTrace is Call with a trace id of its own for this request; "" keeps the connection's.
func (c *Conn) CallTrace(ctx context.Context, trace, method string, params, result any) error {
	return c.call(ctx, trace, method, params, result, true)
}

// call is CallTrace; watch false skips the hung-node check, which the ping itself needs.
func (c *Conn) call(ctx context.Context, trace, method string, params, result any, watch bool) error {
	req, err := c.request(trace, method, params)
	if err != nil {
		return err
	}
	ch := make(chan protocol.Frame, 1)
	req.ID = register(c, c.pending, ch)

	if err := c.out.Write(req); err != nil {
		drop(c, c.pending, req.ID)
		return fmt.Errorf("send %s: %w", method, err)
	}
	var quiet <-chan time.Time
	if watch {
		t := time.NewTimer(QuietAfter)
		defer t.Stop()
		quiet = t.C
	}
	var pinged chan error
	for {
		select {
		case f := <-ch:
			return answer(f, method, result)
		case <-c.done:
			select {
			case f := <-ch: // the answer arrived just before the connection ended
				return answer(f, method, result)
			default:
			}
			return c.lastReadErr()
		case <-ctx.Done():
			drop(c, c.pending, req.ID)
			_ = c.out.Write(protocol.Frame{ID: req.ID, Type: protocol.TypeCancel})
			return ctx.Err()
		case <-quiet:
			pinged = c.pingAsync(ctx)
			quiet = nil
		case err := <-pinged:
			var perr *protocol.Error
			if pingUnanswered(ctx, err) {
				drop(c, c.pending, req.ID)
				return &HungError{PID: c.pid, Method: method}
			}
			if err == nil || errors.As(err, &perr) {
				// The node answers; the call is slow, not lost. Ask again after another quiet spell.
				t := time.NewTimer(QuietAfter)
				defer t.Stop()
				quiet = t.C
			}
			pinged = nil
		}
	}
}

// pingAsync sends a ping and delivers its outcome; context.DeadlineExceeded means no answer in PingWithin.
func (c *Conn) pingAsync(ctx context.Context) chan error {
	out := make(chan error, 1)
	go func() {
		pctx, cancel := context.WithTimeout(ctx, PingWithin)
		defer cancel()
		out <- c.call(pctx, "", "ping", nil, nil, false)
	}()
	return out
}

// pingUnanswered is true when err shows the node did not answer a ping.
func pingUnanswered(ctx context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil
}

func answer(f protocol.Frame, method string, result any) error {
	if f.Type == protocol.TypeError {
		if f.Error == nil {
			return fmt.Errorf("the host answered %s with an error frame that has no error", method)
		}
		return f.Error
	}
	if result == nil || len(f.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(f.Result, result); err != nil {
		return fmt.Errorf("decode the %s result: %w", method, err)
	}
	return nil
}

// request is the frame of a request without its id; an empty trace is the connection's.
func (c *Conn) request(trace, method string, params any) (protocol.Frame, error) {
	if trace == "" {
		trace = c.trace
	}
	req := protocol.Frame{Type: protocol.TypeRequest, Method: method, Trace: trace}
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return req, fmt.Errorf("encode %s params: %w", method, err)
		}
		req.Params = b
	}
	return req, nil
}

// register stores v in table under the next id, "c<n>", and returns the id.
func register[T any](c *Conn, table map[string]T, v T) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextID++
	id := "c" + strconv.Itoa(c.nextID)
	table[id] = v
	return id
}

func drop[T any](c *Conn, table map[string]T, id string) {
	c.mu.Lock()
	delete(table, id)
	c.mu.Unlock()
}

func (c *Conn) lastReadErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readErr
}

// Close ends the connection and waits for the host side to exit.
func (c *Conn) Close() error {
	c.once.Do(func() { close(c.stop) })
	err := c.rwc.Close()
	<-c.done
	return err
}
