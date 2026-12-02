package vminit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

const (
	// ChannelWait bounds how long DialChannel waits for a VM that has just booted to answer.
	ChannelWait = 90 * time.Second
	// The retry starts at retryFirst and doubles to retryMax.
	retryFirst = 50 * time.Millisecond
	retryMax   = time.Second
	answerWait = 10 * time.Second
	lineMax    = 256
)

// DialChannel reaches the node in a Cloud Hypervisor VM through the VMM's vsock socket: it asks the VMM for
// the guest port with "CONNECT <port>\n", then presents token on the node's channel and returns the
// connection and the next token. A VMM or guest listener that is not up yet is tried again, with a growing
// pause, until ChannelWait has passed. The token is the node's to spend: it is spent only when the answer
// is "ok", so a try that fails before costs none.
func DialChannel(ctx context.Context, socket string, port uint32, token string) (net.Conn, string, error) {
	deadline := time.Now().Add(ChannelWait)
	pause := retryFirst
	for {
		conn, next, err := dialOnce(ctx, socket, port, token)
		if err == nil {
			return conn, next, nil
		}
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, "", fmt.Errorf("the node on vsock port %d of %s did not answer within %s: %w", port, socket, ChannelWait, err)
		}
		select {
		case <-ctx.Done():
			return nil, "", ctx.Err()
		case <-time.After(pause):
		}
		pause = min(2*pause, retryMax)
	}
}

func dialOnce(ctx context.Context, socket string, port uint32, token string) (net.Conn, string, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, "", err
	}
	_ = conn.SetDeadline(time.Now().Add(answerWait))
	next, err := handshake(conn, port, token)
	if err != nil {
		conn.Close()
		return nil, "", err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, next, nil
}

// handshake is the VMM's CONNECT, answered "OK <host port>", then the channel's "<token>", answered "ok <next>".
func handshake(rw io.ReadWriter, port uint32, token string) (string, error) {
	if _, err := fmt.Fprintf(rw, "CONNECT %d\n", port); err != nil {
		return "", err
	}
	line, err := readLine(rw)
	if err != nil {
		return "", fmt.Errorf("the VMM did not connect vsock port %d: %w", port, err)
	}
	if !strings.HasPrefix(line, "OK ") {
		return "", fmt.Errorf("the VMM answered CONNECT with %q", line)
	}
	if _, err := io.WriteString(rw, token+"\n"); err != nil {
		return "", err
	}
	line, err = readLine(rw)
	if err != nil {
		return "", fmt.Errorf("the node did not answer on its channel: %w", err)
	}
	next, ok := strings.CutPrefix(line, "ok ")
	if !ok || next == "" {
		return "", errors.New("the channel answer is not ok")
	}
	return next, nil
}

// readLine reads one line a byte at a time: what follows it is the node's stream, not ours.
func readLine(r io.Reader) (string, error) {
	var line strings.Builder
	one := make([]byte, 1)
	for line.Len() <= lineMax {
		if _, err := io.ReadFull(r, one); err != nil {
			if errors.Is(err, io.EOF) {
				err = errors.New("closed without an answer")
			}
			return "", err
		}
		if one[0] == '\n' {
			return line.String(), nil
		}
		line.WriteByte(one[0])
	}
	return "", errors.New("the answer is too long")
}
