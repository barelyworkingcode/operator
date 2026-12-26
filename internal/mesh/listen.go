package mesh

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/zero"
)

const (
	// Port is the TCP port a node answers on, inside the tailnet only.
	Port = 7180

	whoIsTimeout = 5 * time.Second
)

// listen answers protocol connections from the tailnet until ctx ends. It returns once the listener is open.
func (s *Service) listen(ctx context.Context, tn peernet.Network, srv *serve.Server) error {
	ln, err := tn.Listen(Port)
	if err != nil {
		return err
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.accept(ctx, ln, tn, srv)
	}()
	s.listenZero(ctx, tn)
	return nil
}

// listenZero serves Protocol Zero on its fixed port until ctx ends. A bind failure is logged: the node
// still serves the protocol.
func (s *Service) listenZero(ctx context.Context, tn peernet.Network) {
	zln, err := tn.Listen(zero.Port)
	if err != nil {
		s.log("error", "mesh.zero", "", err)
		return
	}
	hs := &http.Server{Handler: zero.Handler(s.stateDir), ReadHeaderTimeout: 10 * time.Second}
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		<-ctx.Done()
		_ = hs.Close()
	}()
	go func() {
		defer s.wg.Done()
		if err := hs.Serve(zln); err != nil && ctx.Err() == nil {
			s.log("error", "mesh.zero", "", err)
		}
	}()
}

func (s *Service) accept(ctx context.Context, ln net.Listener, tn peernet.Network, srv *serve.Server) {
	var (
		mu    sync.Mutex
		conns = map[net.Conn]struct{}{}
		wg    sync.WaitGroup
	)
	go func() {
		<-ctx.Done()
		_ = ln.Close()
		mu.Lock()
		for c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() == nil {
				s.log("error", "mesh.listen", "", err)
			}
			break
		}
		// Read before the connection is registered: once the context ends it is closed, and the
		// address of a closed tailnet connection is a nil dereference.
		remote, ok := remoteOf(conn)
		if !ok {
			_ = conn.Close()
			continue
		}
		mu.Lock()
		conns[conn] = struct{}{}
		if ctx.Err() != nil {
			_ = conn.Close()
		}
		mu.Unlock()
		wg.Add(1)
		var once sync.Once
		release := func() {
			once.Do(func() {
				mu.Lock()
				delete(conns, conn)
				mu.Unlock()
				wg.Done()
			})
		}
		connCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		stop := context.AfterFunc(ctx, cancel)
		reply := &leaveReplyConn{Conn: conn}
		connCtx = context.WithValue(connCtx, leaveReplyKey{}, func(id string, after func()) {
			stop()
			reply.mu.Lock()
			reply.id, reply.after = id, after
			reply.mu.Unlock()
			release()
		})
		go func() {
			defer cancel()
			defer stop()
			defer release()
			s.serveConn(connCtx, reply, remote, tn, srv)
			_ = conn.Close()
		}()
	}
	wg.Wait()
}

func (s *Service) serveConn(ctx context.Context, conn net.Conn, remote string, tn peernet.Network, srv *serve.Server) {
	wctx, cancel := context.WithTimeout(ctx, whoIsTimeout)
	id, err := tn.WhoIs(wctx, remote)
	cancel()
	if err != nil {
		s.log("error", "mesh.refuse", "", err)
		return
	}
	caller := protocol.Caller{
		Carrier:  protocol.CarrierTailnet,
		Role:     protocol.RoleWorker,
		Device:   id.Device,
		DeviceID: id.ID,
		Login:    id.Login,
		Tags:     id.Tags,
	}
	_ = srv.ServeCaller(ctx, conn, conn, caller)
}

// remoteOf is conn's remote address, or false when the connection is already gone: a tailnet closed
// under the call has no endpoint left, and asking it panics.
func remoteOf(conn net.Conn) (addr string, ok bool) {
	defer func() {
		if recover() != nil {
			addr, ok = "", false
		}
	}()
	return conn.RemoteAddr().String(), true
}

// leaveReplyKey carries the release hook only on accepted tailnet connections.
type leaveReplyKey struct{}

type leaveReplyConn struct {
	net.Conn
	mu    sync.Mutex
	id    string
	after func()
}

func (c *leaveReplyConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.mu.Lock()
	var frame protocol.Frame
	var after func()
	if c.after != nil && (err != nil || (json.Unmarshal(p, &frame) == nil && frame.ID == c.id &&
		(frame.Type == protocol.TypeResponse || frame.Type == protocol.TypeError))) {
		after, c.after = c.after, nil
	}
	c.mu.Unlock()
	if after != nil {
		_ = c.Conn.Close()
		after()
	}
	return n, err
}
