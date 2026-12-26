// Package portmap serves the mesh port maps of op port: a loopback port on one node that forwards TCP to a
// loopback port on another. Maps live in memory only.
package portmap

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

type End struct {
	Node string `json:"node"` // mesh node name; never "local" on the wire
	Port int    `json:"port"` // 1..65535
}

type Map struct {
	ID      string    `json:"id"` // 8 lowercase hex
	Src     End       `json:"src"`
	Dst     End       `json:"dst"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires,omitzero"`
	Conns   int       `json:"conns"` // forwarded connections open now (source node)
	Bytes   int64     `json:"bytes"` // bytes forwarded both ways since created (source node)
}

type AddParams struct {
	Map
	Side       string `json:"side"` // "src" | "dst": the end this node holds
	TTLSeconds int64  `json:"ttl_seconds,omitempty"`
}

const (
	sideSrc = "src"
	sideDst = "dst"
)

var idPattern = regexp.MustCompile(`^[0-9a-f]{8}$`)
var namePattern = regexp.MustCompile(`^[a-z0-9-]{0,40}$`)

// Service holds this node's ends of the port maps and serves port.add, port.ls, port.rm, port.dial and the
// share.* methods. StateDir, when set, holds shares.json, the persistent shared-service rules.
type Service struct {
	Logger   telemetry.Logger
	StateDir string
	Dial     interface {
		DialPeer(ctx context.Context, name string) (*client.Conn, error)
	}

	mu   sync.Mutex
	maps map[string]*held
}

// held is one map as this node holds it.
type held struct {
	Map
	share bool // a shared-service rule end, not a one-off port.add map
	// containers: worker container nodes may dial this end
	containers bool
	side       string
	lns        []net.Listener // 127.0.0.1, then [::1] when it could be bound
	ctx        context.Context
	cancel     context.CancelFunc
	bytes      atomic.Int64
	timer      *time.Timer

	mu     sync.Mutex // guards conns and closed
	conns  map[net.Conn]struct{}
	closed bool
}

// track registers an open forwarded connection; it reports false once the map is closed.
func (h *held) track(c net.Conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return false
	}
	h.conns[c] = struct{}{}
	return true
}

func (h *held) untrack(c net.Conn) {
	h.mu.Lock()
	delete(h.conns, c)
	h.mu.Unlock()
}

func (s *Service) Register(srv *serve.Server) {
	srv.Handle("port.add", s.add)
	srv.Handle("port.ls", s.ls)
	srv.Handle("port.rm", s.rm)
	srv.HandleBytes("port.dial", s.dial)
	srv.Handle("share.add", s.shareAdd)
	srv.Handle("share.ls", s.shareLs)
	srv.Handle("share.enable", s.shareEnable)
	srv.Handle("share.disable", s.shareDisable)
	srv.Handle("share.rm", s.shareRm)
	s.restoreShares()
}

// Close removes every map: it closes each listener and each forwarded connection.
func (s *Service) Close(context.Context) error {
	s.mu.Lock()
	all := s.maps
	s.maps = nil
	s.mu.Unlock()
	for _, h := range all {
		h.close()
	}
	return nil
}

func badParams(format string, a ...any) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf(format, a...)}
}

func validPort(p int) bool { return p >= 1 && p <= 65535 }

func (s *Service) add(_ context.Context, req serve.Request) (any, error) {
	var p AddParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, badParams(`port.add params are {"id","src":{"node","port"},"dst":{"node","port"},"side"}`)
	}
	switch {
	case !idPattern.MatchString(p.ID):
		return nil, badParams("port.add id must be 8 lowercase hex characters")
	case p.Side != sideSrc && p.Side != sideDst:
		return nil, badParams(`port.add side must be "src" or "dst"`)
	case !validPort(p.Src.Port) || !validPort(p.Dst.Port):
		return nil, badParams("port.add ports must be 1..65535")
	case p.Src.Node == "" || p.Dst.Node == "" || p.Src.Node == p.Dst.Node:
		return nil, badParams("port.add needs two different nodes")
	case p.TTLSeconds < 0:
		return nil, badParams("port.add ttl_seconds must not be negative")
	case !namePattern.MatchString(p.Name):
		return nil, badParams("port.add name must be up to 40 characters of a-z, 0-9 and -")
	}
	h := &held{Map: p.Map, side: p.Side, conns: map[net.Conn]struct{}{}}
	h.Created = time.Now().UTC()
	h.Conns, h.Bytes, h.Expires = 0, 0, time.Time{}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	s.mu.Lock()
	if _, dup := s.maps[h.ID]; dup {
		s.mu.Unlock()
		h.cancel()
		return nil, &protocol.Error{Code: protocol.CodeExists, Message: "port map " + h.ID + " exists"}
	}
	if h.side == sideSrc {
		if err := s.installSrc(h); err != nil {
			s.mu.Unlock()
			h.cancel()
			return nil, &protocol.Error{Code: protocol.CodeExists, Message: fmt.Sprintf("127.0.0.1:%d is in use on %s", h.Src.Port, h.Src.Node)}
		}
	}
	if s.maps == nil {
		s.maps = map[string]*held{}
	}
	s.maps[h.ID] = h
	if p.TTLSeconds > 0 {
		ttl := time.Duration(p.TTLSeconds) * time.Second
		h.Expires = h.Created.Add(ttl)
		h.timer = time.AfterFunc(ttl, func() { s.expire(h) })
	}
	s.mu.Unlock()
	s.audit("portmap.add", h, req.Trace)
	return h.snapshot(), nil
}

// installSrc binds the listeners of a src end and starts accepting on them. The caller holds s.mu.
func (s *Service) installSrc(h *held) error {
	ln, err := listenTCP("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(h.Src.Port)))
	if err != nil {
		return err
	}
	h.lns = []net.Listener{ln}
	// Best effort: a browser may try localhost on [::1] first.
	if ln6, err := listenTCP("tcp", net.JoinHostPort("::1", strconv.Itoa(h.Src.Port))); err == nil {
		h.lns = append(h.lns, ln6)
	}
	for _, l := range h.lns {
		go s.accept(h, l)
	}
	return nil
}

func (s *Service) ls(context.Context, serve.Request) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Map{}
	for _, h := range s.maps {
		if h.side == sideSrc && !h.share {
			out = append(out, h.snapshot())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return map[string]any{"maps": out}, nil
}

func (s *Service) rm(_ context.Context, req serve.Request) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" {
		return nil, badParams(`port.rm params are {"id"}`)
	}
	s.mu.Lock()
	if sh, ok := s.maps[p.ID]; ok && sh.share {
		s.mu.Unlock()
		return nil, badParams("port.rm cannot remove share %s; run: op port share rm %s", p.ID, sh.Name)
	}
	s.mu.Unlock()
	h := s.take(p.ID)
	if h == nil {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "no port map " + p.ID, Hint: "run: op port ls"}
	}
	h.close()
	s.audit("portmap.rm", h, req.Trace)
	return map[string]any{"id": p.ID, "removed": true}, nil
}

// expire removes a map whose ttl has passed, unless it was removed already.
func (s *Service) expire(h *held) {
	s.mu.Lock()
	current := s.maps[h.ID] == h
	if current {
		delete(s.maps, h.ID)
	}
	s.mu.Unlock()
	if current {
		s.audit("portmap.expire", h, "")
		h.close()
	}
}

// take removes the map from the table and returns it, or nil when this node does not hold it.
func (s *Service) take(id string) *held {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := s.maps[id]
	delete(s.maps, id)
	return h
}

// snapshot is the map with its live counters.
func (h *held) snapshot() Map {
	m := h.Map
	m.Bytes = h.bytes.Load()
	h.mu.Lock()
	m.Conns = len(h.conns)
	h.mu.Unlock()
	return m
}

// close ends the map: its listeners and every forwarded connection.
func (h *held) close() {
	h.cancel()
	if h.timer != nil {
		h.timer.Stop()
	}
	for _, l := range h.lns {
		_ = l.Close()
	}
	h.mu.Lock()
	h.closed = true
	for c := range h.conns {
		_ = c.Close()
	}
	h.mu.Unlock()
}

func (s *Service) audit(op string, h *held, trace string) {
	if s.Logger == nil {
		return
	}
	if trace == "" {
		trace = telemetry.NewTrace()
	}
	_ = s.Logger.Log(telemetry.Entry{Time: time.Now(), Level: "info", Op: op, Status: "ok", Trace: trace,
		Msg: fmt.Sprintf("port %s %s:%d -> %s:%d", h.ID, h.Src.Node, h.Src.Port, h.Dst.Node, h.Dst.Port)})
}
