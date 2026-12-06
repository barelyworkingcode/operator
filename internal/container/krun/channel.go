package krun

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
	// channelWait bounds how long Open waits for a VM that has just started to answer.
	channelWait  = 90 * time.Second
	channelRetry = 250 * time.Millisecond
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
		return "", r.Err("port", fmt.Sprintf("the channel port of %s is published on %q, not on 127.0.0.1", name, line), nil)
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
	subctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var tokenErr error
	conn, next, err := container.DialWithRetry(subctx, channelWait, channelRetry, channelRetry, func(cctx context.Context) (net.Conn, string, error) {
		// The token is read on every try: a channel another op opened meanwhile has spent it and stored the next.
		token, err := r.readToken(cctx, name)
		if err != nil {
			tokenErr = err
			cancel()
			return nil, "", err
		}
		return container.DialConn(cctx, "tcp", addr, func(rw io.ReadWriter) (string, error) {
			return container.ExchangeToken(rw, token)
		})
	})
	if tokenErr != nil {
		return nil, tokenErr
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, r.Err("open", fmt.Sprintf("the node in %s did not answer on its channel within %s: %v", name, channelWait, err), nil)
	}
	// Not cancelled with ctx: the node has spent the token, and losing the next one closes the channel for good.
	if perr := r.putToken(context.WithoutCancel(ctx), curName(name), next); perr != nil {
		conn.Close()
		return nil, perr
	}
	return container.NewConnChannel(conn), nil
}
