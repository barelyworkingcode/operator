package krun

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/container"
)

const (
	// channelWait bounds how long Open waits for a VM that has just started to answer.
	channelWait  = 90 * time.Second
	channelRetry = 250 * time.Millisecond
	drainWait    = 5 * time.Second
)

// hostPort asks podman which loopback port the VM's channel port is published on.
func (r *Runtime) hostPort(ctx context.Context, name string) (string, error) {
	out, err := r.Run(ctx, "port", "port", name, fmt.Sprintf("%d/tcp", guestPort))
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	host, port, err := net.SplitHostPort(strings.TrimSpace(line))
	if err != nil || host != "127.0.0.1" {
		return "", &Error{Op: "port", Msg: fmt.Sprintf("the channel port of %s is published on %q, not on 127.0.0.1", name, line)}
	}
	return net.JoinHostPort(host, port), nil
}

// Open connects to the node in the VM. spec names the process `op node pipe` would be; the channel
// is that pipe, so only the node's own protocol runs over it. It waits for the node's answer, so a
// VM that has only just started is not an error; no log line is read.
func (r *Runtime) Open(ctx context.Context, name string, spec container.OpenSpec) (container.Channel, error) {
	addr, err := r.hostPort(ctx, name)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(channelWait)
	var last error
	for {
		// The token is read on every try: a channel another op opened meanwhile has spent it and stored the next.
		token, err := r.readToken(ctx, name)
		if err != nil {
			return nil, err
		}
		conn, next, err := dialChannel(ctx, addr, token)
		if err == nil {
			// Not cancelled with ctx: the node has spent the token, and losing the next one closes the channel for good.
			if perr := r.putToken(context.WithoutCancel(ctx), curName(name), next); perr != nil {
				conn.Close()
				return nil, perr
			}
			return newChannel(conn), nil
		}
		last = err
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, &Error{Op: "open", Msg: fmt.Sprintf("the node in %s did not answer on its channel within %s: %v", name, channelWait, last)}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(channelRetry):
		}
	}
}

// dialChannel sends the token and reads the answer: "ok <next token>". A listener that is not up yet
// resets or closes the connection; the caller tries again.
func dialChannel(ctx context.Context, addr, token string) (net.Conn, string, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, "", err
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(conn, token+"\n"); err != nil {
		conn.Close()
		return nil, "", err
	}
	// One byte at a time: whatever follows the answer is the node's, not ours.
	var line strings.Builder
	one := make([]byte, 1)
	for {
		if _, err := io.ReadFull(conn, one); err != nil {
			conn.Close()
			if errors.Is(err, io.EOF) {
				err = errors.New("the node closed the channel without answering")
			}
			return nil, "", err
		}
		if one[0] == '\n' {
			break
		}
		line.WriteByte(one[0])
		if line.Len() > 256 {
			conn.Close()
			return nil, "", errors.New("the channel answer is too long")
		}
	}
	next, found := strings.CutPrefix(line.String(), "ok ")
	if !found || next == "" {
		conn.Close()
		return nil, "", errors.New("the channel answer is not ok")
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, next, nil
}

type channel struct {
	conn net.Conn
	once sync.Once
}

func newChannel(c net.Conn) *bufferedChannel {
	return &bufferedChannel{channel: channel{conn: c}, r: bufio.NewReader(c)}
}

type bufferedChannel struct {
	channel
	r *bufio.Reader
}

func (c *bufferedChannel) Read(b []byte) (int, error)  { return c.r.Read(b) }
func (c *bufferedChannel) Write(b []byte) (int, error) { return c.conn.Write(b) }

// Close ends the stream we write, which makes the node end the connection, then waits for that.
func (c *bufferedChannel) Close() error {
	c.once.Do(func() {
		if tc, ok := c.conn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
		_ = c.conn.SetReadDeadline(time.Now().Add(drainWait))
		_, _ = io.Copy(io.Discard, c.r)
		_ = c.conn.Close()
	})
	return nil
}

// Exit has no process to report: the channel ends when the node ends the connection.
func (c *bufferedChannel) Exit() (int, string, error) { return 0, "", nil }
