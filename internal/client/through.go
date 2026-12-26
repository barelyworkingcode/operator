package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/transport"
)

// Through reaches the node of a tailnet peer by way of this machine's own node, which holds the
// tailnet identity. session is the session the caller runs in; "" names none.
func Through(local transport.Transport, host, session, trace string) transport.Transport {
	return through{local: local, host: host, session: session, trace: trace}
}

// ThroughCred is Through whose first hop says hello with the peer login cred: the owner's proof, checked by the node
// that minted it. The session is none.
func ThroughCred(local transport.Transport, host, cred, trace string) transport.Transport {
	return through{local: local, host: host, cred: cred, trace: trace}
}

type through struct {
	local                transport.Transport
	host, session, trace string
	cred                 string // the credential of the first hop's hello
}

func (through) Kind() string { return "tailnet" }

func (t through) Platform(ctx context.Context) (transport.Platform, error) {
	c, err := ConnectAs(ctx, t, t.trace, t.session)
	if err != nil {
		return transport.Platform{}, err
	}
	defer c.Close()
	return transport.Platform{OS: c.Hello.OS, Arch: c.Hello.Arch}, nil
}

func (through) Install(context.Context, io.Reader, string) (transport.Installed, error) {
	return transport.Installed{}, errors.New("a tailnet node gets its op from the release store: run on the chief: op release add <build>")
}

// LocalNodeError is a failure to reach or greet this machine's own node, as opposed to the peer.
type LocalNodeError struct{ Err error }

func (e *LocalNodeError) Error() string { return e.Err.Error() }
func (e *LocalNodeError) Unwrap() error { return e.Err }

func (t through) Dial(ctx context.Context) (io.ReadWriteCloser, error) {
	conn, err := ConnectHello(ctx, t.local, t.trace, protocol.Hello{Session: t.session, Credential: t.cred})
	if err != nil {
		return nil, &LocalNodeError{err}
	}
	st, err := conn.OpenBytes(ctx, "forward", map[string]string{"host": t.host})
	if err != nil {
		_ = conn.Close()
		return nil, &LocalNodeError{err}
	}
	return &forwardConn{conn: conn, st: st}, nil
}

// forwardConn is the inner protocol of a forward request. A forward error reaches the inner
// client as its read error.
type forwardConn struct {
	conn *Conn
	st   *ByteStream

	pending []byte
	final   error // only Read touches it

	once sync.Once
}

func (c *forwardConn) Read(p []byte) (int, error) {
	for len(c.pending) == 0 {
		if c.final != nil {
			return 0, c.final
		}
		f, ok := <-c.st.Frames()
		switch {
		case !ok:
			c.final = io.EOF
		case f.Type == protocol.TypeData:
			c.pending = f.Data
		case f.Type == protocol.TypeError && f.Error != nil:
			c.final = f.Error
		case f.Type == protocol.TypeResponse, f.Type == protocol.TypeEnd, f.Type == protocol.TypeError:
			c.final = io.EOF
		}
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	return n, nil
}

func (c *forwardConn) Write(p []byte) (int, error) {
	if err := c.st.Data(p); err != nil {
		return 0, fmt.Errorf("send to the tailnet node: %w", err)
	}
	return len(p), nil
}

// closeWait bounds the wait of a full close for the peer to end its side: a dead peer never does.
const closeWait = 5 * time.Second

// Close ends the stream and waits for the forwarding node to finish it. Past closeWait it cancels the request, so
// the node drops the peer too.
func (c *forwardConn) Close() error {
	var err error
	c.once.Do(func() {
		_ = c.st.End()
		late := time.NewTimer(closeWait)
		defer late.Stop()
		for open := true; open; {
			select {
			case _, open = <-c.st.Frames():
			case <-late.C:
				_ = c.conn.out.Write(protocol.Frame{ID: c.st.id, Type: protocol.TypeCancel})
				open = false
			}
		}
		err = c.conn.Close()
	})
	return err
}
