package link

import (
	"context"
	"errors"
	"io"
	"net"
	"runtime"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/state"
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

// DialLocal connects to an already-running local node without starting a daemon.
func DialLocal(ctx context.Context, deps base.Deps, trace string) (*client.Conn, error) {
	sess, err := SessionEnv(deps)
	if err != nil {
		return nil, err
	}
	return client.ConnectAs(ctx, localDialTransport{stateDir: deps.StateDir}, trace, sess)
}

// ProbeLocal dials an already-running local node and completes hello without starting a daemon.
func ProbeLocal(ctx context.Context, deps base.Deps, trace string) (*client.Conn, bool) {
	if deps.StateDir == "" {
		return nil, false
	}
	rawSessionEnv, _ := DepsEnv(deps, session.SessionEnv)
	conn, err := client.ConnectAs(ctx, localDialTransport{stateDir: deps.StateDir}, trace, rawSessionEnv)
	if err != nil {
		return nil, false
	}
	return conn, true
}

// localDialTransport dials the local node socket without starting a daemon.
type localDialTransport struct{ stateDir string }

func (localDialTransport) Kind() string { return hosts.KindLocal }

func (localDialTransport) Platform(context.Context) (transport.Platform, error) {
	return transport.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}, nil
}

func (localDialTransport) Install(context.Context, io.Reader, string) (transport.Installed, error) {
	return transport.Installed{}, errors.New("dial-only local transport installs nothing")
}

func (d localDialTransport) Dial(ctx context.Context) (io.ReadWriteCloser, error) {
	dir := d.stateDir
	if dir == "" {
		var err error
		if dir, err = state.Dir(); err != nil {
			return nil, err
		}
	}
	c, err := node.Dial(ctx, dir)
	if err != nil {
		return nil, err
	}
	return sockEnd{c}, nil
}

// sockEnd ends the way a pipe does: the node answers what it has read, then closes.
type sockEnd struct{ *net.UnixConn }

func (s sockEnd) Close() error {
	_ = s.CloseWrite()
	_ = s.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.Copy(io.Discard, s.UnixConn)
	return s.UnixConn.Close()
}
