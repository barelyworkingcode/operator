package link

import (
	"context"
	"errors"
	"io"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/transport"
)

// NodeHost reads this node's own name as local, so the name op start or op ps prints for a session
// reaches it from the node that runs it. A node that has not joined, or whose mesh.json cannot be
// read, leaves host as it is.
func NodeHost(deps base.Deps, host string) string {
	cfg, joined, err := mesh.LoadConfig(deps.StateDir)
	if err != nil || !joined || cfg.Name != host {
		return host
	}
	return hosts.Local
}

// ConnectSelf connects to the local node, naming session in hello ("" for the operator at a shell).
func ConnectSelf(deps base.Deps, trace, session string) (*client.Conn, error) {
	t, err := deps.Transports(hosts.Host{Name: hosts.Local, Kind: hosts.KindLocal})
	if err != nil {
		return nil, base.Failed("run: op node up --foreground", "%v", err)
	}
	conn, err := client.ConnectAs(context.Background(), t, trace, session)
	if err != nil {
		var se *node.StartError
		if errors.Is(err, node.ErrSocketTooLong) || errors.As(err, &se) {
			return nil, NodeError("run: op node up --foreground", err)
		}
		return nil, ConnectError(hosts.Local, t, err)
	}
	return conn, nil
}

// ProbeLocal dials an already-running local node and completes hello without starting a daemon.
func ProbeLocal(ctx context.Context, deps base.Deps, trace string) (*client.Conn, bool) {
	if deps.StateDir == "" {
		return nil, false
	}
	uconn, err := node.Dial(ctx, deps.StateDir)
	if err != nil {
		return nil, false
	}
	rawSessionEnv, _ := DepsEnv(deps, session.SessionEnv)
	conn, err := client.ConnectAs(ctx, probeTransport{conn: uconn}, trace, rawSessionEnv)
	if err != nil {
		_ = uconn.Close()
		return nil, false
	}
	return conn, true
}

type probeTransport struct{ conn io.ReadWriteCloser }

func (probeTransport) Kind() string { return hosts.KindLocal }

func (probeTransport) Platform(context.Context) (transport.Platform, error) {
	return transport.Platform{}, errors.New("probe transport does not support platform")
}

func (probeTransport) Install(context.Context, io.Reader, string) (transport.Installed, error) {
	return transport.Installed{}, errors.New("probe transport does not support install")
}

func (p probeTransport) Dial(context.Context) (io.ReadWriteCloser, error) {
	return p.conn, nil
}
