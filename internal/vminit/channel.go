package vminit

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/container"
)

const (
	// ChannelWait bounds how long DialChannel waits for a VM that has just booted to answer.
	ChannelWait = 90 * time.Second
	// The retry starts at retryFirst and doubles to retryMax.
	retryFirst = 50 * time.Millisecond
	retryMax   = time.Second
)

// DialChannel reaches the node in a Cloud Hypervisor VM through the VMM's vsock socket: it asks the VMM for
// the guest port with "CONNECT <port>\n", then presents token on the node's channel and returns the
// connection and the next token. A VMM or guest listener that is not up yet is tried again, with a growing
// pause, until ChannelWait has passed. The token is the node's to spend: it is spent only when the answer
// is "ok", so a try that fails before costs none.
func DialChannel(ctx context.Context, socket string, port uint32, token string) (net.Conn, string, error) {
	conn, next, err := container.DialWithRetry(ctx, ChannelWait, retryFirst, retryMax, func(ctx context.Context) (net.Conn, string, error) {
		return container.DialConn(ctx, "unix", socket, func(rw io.ReadWriter) (string, error) {
			return handshake(rw, port, token)
		})
	})
	if err != nil && ctx.Err() == nil {
		return nil, "", fmt.Errorf("the node on vsock port %d of %s did not answer within %s: %w", port, socket, ChannelWait, err)
	}
	return conn, next, err
}

// handshake is the VMM's CONNECT, answered "OK <host port>", then the channel's "<token>", answered "ok <next>".
func handshake(rw io.ReadWriter, port uint32, token string) (string, error) {
	if _, err := fmt.Fprintf(rw, "CONNECT %d\n", port); err != nil {
		return "", err
	}
	line, err := container.ReadLine(rw)
	if err != nil {
		return "", fmt.Errorf("the VMM did not connect vsock port %d: %w", port, err)
	}
	if !strings.HasPrefix(line, "OK ") {
		return "", fmt.Errorf("the VMM answered CONNECT with %q", line)
	}
	return container.ExchangeToken(rw, token)
}
