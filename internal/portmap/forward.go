package portmap

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"time"

	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const dialTimeout = 10 * time.Second

// listenTCP and dialTCP open every socket of a map, so a test can stand in for the [::1] family on a kernel without IPv6.
var (
	listenTCP = net.Listen
	dialTCP   = func(ctx context.Context, addr string) (net.Conn, error) {
		d := net.Dialer{Timeout: dialTimeout}
		return d.DialContext(ctx, "tcp", addr)
	}
)

// dialLoopback dials the target port on 127.0.0.1, then on [::1]: a server bound to "localhost" may listen on either.
func dialLoopback(ctx context.Context, port int) (net.Conn, error) {
	c, err := dialTCP(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		c, err = dialTCP(ctx, net.JoinHostPort("::1", strconv.Itoa(port)))
	}
	return c, err
}

// accept forwards every connection made to one source listener until the map is closed.
func (s *Service) accept(h *held, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go s.forward(h, c)
	}
}

// halfClose ends the write side of c, or closes it when it has no write side to end.
func halfClose(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
		return
	}
	_ = c.Close()
}

// forward is the source end of one connection: it opens port.dial on the target and copies both ways.
// A client half-close is sent as the stream end; the target's own EOF comes back as the control {"eof":true}.
func (s *Service) forward(h *held, c net.Conn) {
	defer c.Close()
	if !h.track(c) {
		return
	}
	defer h.untrack(c)
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	pc, err := s.Dial.DialPeer(ctx, h.Dst.Node)
	if err != nil {
		return
	}
	defer pc.Close()
	bs, err := pc.OpenBytes(ctx, "port.dial", map[string]string{"id": h.ID})
	if err != nil {
		return
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close(); _ = pc.Close() })
	defer stop()
	go func() {
		buf := make([]byte, protocol.MaxDataBytes)
		for {
			n, err := c.Read(buf)
			if n > 0 {
				h.bytes.Add(int64(n))
				if bs.Data(buf[:n]) != nil {
					cancel()
					return
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					_ = bs.End()
				} else {
					cancel()
				}
				return
			}
		}
	}()
	for f := range bs.Frames() {
		switch f.Type {
		case protocol.TypeData:
			h.bytes.Add(int64(len(f.Data)))
			if _, err := c.Write(f.Data); err != nil {
				return
			}
		case protocol.TypeControl:
			var ctl struct {
				EOF bool `json:"eof"`
			}
			if json.Unmarshal(f.Control, &ctl) == nil && ctl.EOF {
				halfClose(c)
			}
		default:
			return
		}
	}
}

// dial serves port.dial on the target: the bytes of one forwarded connection to a loopback port. It serves only a
// map this node holds as the target whose source node is the caller's device.
func (s *Service) dial(ctx context.Context, req serve.Request, b *serve.Bytes) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" {
		return nil, badParams(`port.dial params are {"id"}`)
	}
	s.mu.Lock()
	h := s.maps[p.ID]
	s.mu.Unlock()
	// A share dst takes any host node, and a worker container node only when the rule says so. A one-off map
	// binds to its own source node, which is never a worker container.
	if h == nil || h.side != sideDst || (req.Caller.WorkerNode() && !h.containers) || (!h.share && req.Caller.Device != mesh.DevicePrefix+h.Src.Node) {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "no port map " + p.ID + " for this caller"}
	}
	c, err := dialLoopback(ctx, h.Dst.Port)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "nothing listens on 127.0.0.1:" + strconv.Itoa(h.Dst.Port) + " on " + h.Dst.Node}
	}
	defer c.Close()
	if !h.track(c) {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "port map " + p.ID + " was removed"}
	}
	defer h.untrack(c)

	toCaller := make(chan error, 1)
	go func() {
		buf := make([]byte, protocol.MaxDataBytes)
		for {
			n, err := c.Read(buf)
			if n > 0 {
				if werr := b.Data(buf[:n]); werr != nil {
					toCaller <- werr
					return
				}
			}
			if errors.Is(err, io.EOF) {
				toCaller <- b.Control(map[string]bool{"eof": true})
				return
			}
			if err != nil {
				toCaller <- err
				return
			}
		}
	}()
	recv, copied := b.Recv(), toCaller
	for recv != nil || copied != nil {
		select {
		case f, ok := <-recv:
			if !ok {
				halfClose(c)
				recv = nil
				continue
			}
			if f.Type == protocol.TypeData {
				if _, err := c.Write(f.Data); err != nil {
					return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "write to 127.0.0.1:" + strconv.Itoa(h.Dst.Port) + ": " + err.Error()}
				}
			}
		case err := <-copied:
			if err != nil {
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "the connection to 127.0.0.1:" + strconv.Itoa(h.Dst.Port) + " ended: " + err.Error()}
			}
			copied = nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return map[string]any{}, nil
}
