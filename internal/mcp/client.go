package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// Dialer opens a connection through the tailnet; the mesh service satisfies it, so this package never imports tsnet.
type Dialer interface {
	Dial(ctx context.Context, addr netip.Addr, port uint16) (net.Conn, error)
}

const (
	dialWait = 10 * time.Second
	listWait = 30 * time.Second
	callWait = 5 * time.Minute
	poolIdle = 4
	credMax  = 256
)

// viaClient is the container node's side of the path: it holds node1's endpoint and the project's credential in
// memory, and forwards each list and call to node1. It caches no tool list and no grant.
type viaClient struct {
	dial, list, call time.Duration // OP_MCP_TIMEOUT overrides all three, read once

	mu    sync.Mutex
	node1 *EndpointResult
	cred  string
	host  string // the node that made this worker container; set instead of node1 and cred
	idle  []*viaConn
	seq   int64
}

type viaConn struct {
	c  net.Conn
	br *bufio.Reader
}

func newViaClient() *viaClient {
	v := &viaClient{dial: dialWait, list: listWait, call: callWait}
	if d, err := time.ParseDuration(os.Getenv("OP_MCP_TIMEOUT")); err == nil && d > 0 {
		v.dial, v.list, v.call = d, d, d
	}
	return v
}

// HoldParams is node1 with its credential, or host alone. Each form replaces the other.
type HoldParams struct {
	Node1      EndpointResult `json:"node1,omitzero"`
	Credential string         `json:"credential,omitempty"` // required with node1: a hold replaces the endpoint and the credential together
	Host       string         `json:"host,omitempty"`
}

type HoldResult struct {
	Held bool `json:"held"`
}

type StateParams struct {
	Probe bool `json:"probe,omitempty"`
}

type StateResult struct {
	Held  bool            `json:"held"`
	Node1 *EndpointResult `json:"node1"`
	Valid string          `json:"valid"` // yes|no|unknown
}

type ViaToolsParams struct {
	MCP string `json:"mcp,omitempty"`
}

type ViaCallParams struct {
	MCP       string          `json:"mcp"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

func (s *Service) registerVia(srv *serve.Server) {
	srv.Handle("mcp.hold", s.hold)
	srv.Handle("mcp.state", s.state)
	srv.Handle("mcp.via.tools", s.viaTools)
	srv.Handle("mcp.via.call", s.viaCall)
}

func (s *Service) hold(_ context.Context, req serve.Request) (any, error) {
	if err := localDoor(req.Caller, "mcp.hold"); err != nil {
		return nil, err
	}
	var p HoldParams
	var sent struct{ Node1, Credential, Host json.RawMessage } // which keys came, even with an empty value
	if json.Unmarshal(req.Params, &p) != nil || json.Unmarshal(req.Params, &sent) != nil {
		return nil, badParams(`mcp.hold params are {"node1": {"name", "addr", "port"}, "credential": "<credential>"} or {"host": "<node>"}`)
	}
	if sent.Host != nil {
		if sent.Node1 != nil || sent.Credential != nil {
			return nil, badParams("mcp.hold: host goes without node1 and credential")
		}
		if hosts.ValidName(p.Host) != nil || p.Host == hosts.Local {
			return nil, badParams("mcp.hold: host is not a node name")
		}
		s.via.hold(p)
		return HoldResult{Held: true}, nil
	}
	if err := validEndpoint(p.Node1); err != nil {
		return nil, badParams("mcp.hold: " + err.Error())
	}
	if p.Credential == "" {
		return nil, badParams("mcp.hold: a hold carries the credential; one without it changes nothing")
	}
	if !strings.HasPrefix(p.Credential, CredentialPrefix) || len(p.Credential) > credMax || strings.ContainsAny(p.Credential, " \t\r\n\"\\") {
		return nil, badParams("mcp.hold: the credential is not an MCP credential")
	}
	s.via.hold(p)
	return HoldResult{Held: true}, nil
}

func validEndpoint(e EndpointResult) error {
	if e.Name == "" || len(e.Name) > 253 || strings.ContainsAny(e.Name, " \t\r\n/:") {
		return errors.New("node1.name is not a host name")
	}
	if _, err := netip.ParseAddr(e.Addr); err != nil {
		return errors.New("node1.addr is not an address")
	}
	if e.Port < 1 || e.Port > 65535 {
		return errors.New("node1.port is not a port")
	}
	return nil
}

func (s *Service) state(ctx context.Context, req serve.Request) (any, error) {
	if err := localDoor(req.Caller, "mcp.state"); err != nil {
		return nil, err
	}
	var p StateParams
	if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
		return nil, badParams(`mcp.state params are {"probe": true|false}`)
	}
	node1, held := s.via.snapshotEndpoint()
	out := StateResult{Held: held, Node1: node1, Valid: "unknown"}
	if !held {
		out.Valid = "no"
		return out, nil
	}
	if p.Probe {
		_, reached, err := s.via.roundTrip(ctx, s.lis, "list", frameReq{Op: "list"}, s.via.list, true)
		out.Valid = probeVerdict(reached, err)
	}
	return out, nil
}

// probeVerdict: node1 said the credential is unknown -> no; node1 not reached -> unknown; any other answer -> yes.
func probeVerdict(reached bool, err error) string {
	var pe *protocol.Error
	switch {
	case !reached:
		return "unknown"
	case errors.As(err, &pe) && strings.HasPrefix(pe.Message, "unauthorized"):
		return "no"
	}
	return "yes"
}

// viaDoor admits a local caller and a worker container's node. SessionProject then proves which project the node is for.
func viaDoor(c protocol.Caller, verb string) error {
	if c.WorkerNode() {
		return nil
	}
	return localDoor(c, verb)
}

func noAccess(code string) error {
	return &protocol.Error{Code: code, Message: "this session has no MCP access", Hint: "relaunch the project: op project launch <project>"}
}

func (s *Service) viaTools(ctx context.Context, req serve.Request) (any, error) {
	if err := viaDoor(req.Caller, "mcp.via.tools"); err != nil {
		return nil, err
	}
	var p ViaToolsParams
	if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
		return nil, badParams(`mcp.via.tools params are {"mcp": "<mcp, optional>"}`)
	}
	if s.SessionProject != nil {
		if project := s.SessionProject(req.Caller); project != "" {
			if chief, ok := s.pinnedChief(); ok {
				return s.relay(ctx, chief, "mcp.relay.tools", RelayToolsParams{Project: project, ViaToolsParams: p})
			}
			return s.tools(ToolsParams{MCP: p.MCP}, project)
		}
	}
	// What this node holds is for its own sessions, never for another node.
	if req.Caller.WorkerNode() {
		return nil, noAccess(protocol.CodeForbidden)
	}
	if host := s.via.heldHost(); host != "" {
		return s.relay(ctx, host, "mcp.via.tools", p)
	}
	res, _, err := s.via.roundTrip(ctx, s.lis, "list", frameReq{Op: "list", MCP: p.MCP}, s.via.list, true)
	return res, err
}

func (s *Service) viaCall(ctx context.Context, req serve.Request) (any, error) {
	if err := viaDoor(req.Caller, "mcp.via.call"); err != nil {
		return nil, err
	}
	var p ViaCallParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.MCP == "" || p.Tool == "" {
		return nil, badParams(`mcp.via.call params are {"mcp": "<mcp>", "tool": "<tool>", "arguments": {...}}`)
	}
	if s.SessionProject != nil {
		if project := s.SessionProject(req.Caller); project != "" {
			if chief, ok := s.pinnedChief(); ok {
				return s.relay(ctx, chief, "mcp.relay.call", RelayCallParams{Project: project, ViaCallParams: p})
			}
			return s.call(ctx, CallParams{MCP: p.MCP, Tool: p.Tool, Arguments: p.Arguments}, project)
		}
	}
	if req.Caller.WorkerNode() {
		return nil, noAccess(protocol.CodeForbidden)
	}
	if host := s.via.heldHost(); host != "" {
		return s.relay(ctx, host, "mcp.via.call", p)
	}
	res, _, err := s.via.roundTrip(ctx, s.lis, "call", frameReq{Op: "call", MCP: p.MCP, Tool: p.Tool, Arguments: p.Arguments}, s.via.call, false)
	return res, err
}

func (v *viaClient) hold(p HoldParams) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.node1, v.cred, v.host = nil, p.Credential, p.Host
	if p.Host == "" {
		n := p.Node1
		v.node1 = &n
	}
	// A connection made under the old endpoint or credential must not serve the new one.
	for _, c := range v.idle {
		_ = c.c.Close()
	}
	v.idle = nil
}

func (v *viaClient) heldHost() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.host
}

func (v *viaClient) snapshotEndpoint() (*EndpointResult, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.node1 == nil {
		return nil, false
	}
	n := *v.node1
	return &n, v.cred != ""
}

func (v *viaClient) take() (*viaConn, EndpointResult, string, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.node1 == nil || v.cred == "" {
		return nil, EndpointResult{}, "", false
	}
	n, cred := *v.node1, v.cred
	for len(v.idle) > 0 {
		c := v.idle[len(v.idle)-1]
		v.idle = v.idle[:len(v.idle)-1]
		if alive(c) {
			return c, n, cred, true
		}
		_ = c.c.Close()
	}
	return nil, n, cred, true
}

// put returns a healthy connection to the pool, unless the endpoint or credential changed meanwhile.
func (v *viaClient) put(c *viaConn, n EndpointResult, cred string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.node1 == nil || *v.node1 != n || v.cred != cred || len(v.idle) >= poolIdle {
		_ = c.c.Close()
		return
	}
	v.idle = append(v.idle, c)
}

// alive reports whether an idle connection is still open. Node1 sends nothing unasked except a goodbye, so a
// read that returns anything but a timeout means the connection is gone.
func alive(c *viaConn) bool {
	_ = c.c.SetReadDeadline(time.Now().Add(time.Millisecond))
	_, err := c.br.Peek(1)
	_ = c.c.SetReadDeadline(time.Time{})
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func (v *viaClient) dialNode1(ctx context.Context, d Dialer, n EndpointResult, cred string) (*viaConn, error) {
	addr, err := netip.ParseAddr(n.Addr)
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, v.dial)
	defer cancel()
	raw, err := d.Dial(dctx, addr, uint16(n.Port))
	if err != nil {
		return nil, err
	}
	_ = raw.SetDeadline(time.Now().Add(v.dial))
	first, _ := json.Marshal(struct {
		V          int    `json:"v"`
		Credential string `json:"credential"`
	}{1, cred})
	if _, err := raw.Write(append(first, '\n')); err != nil {
		_ = raw.Close()
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})
	return &viaConn{c: raw, br: bufio.NewReaderSize(raw, 64<<10)}, nil
}

func unreachable(n EndpointResult, within time.Duration, cause error) error {
	return &protocol.Error{
		Code:    protocol.CodeFailed,
		Message: fmt.Sprintf("cannot reach node1 (%s:%d) within %s: %s", n.Name, n.Port, within, cause),
		Hint:    "check that node1 runs and is on the tailnet: op node show",
	}
}

// roundTrip sends one frame to node1 and returns the result bytes. A list may retry once on a fresh connection; a
// call is never retried after its frame was written, because the tool may have run.
func (v *viaClient) roundTrip(ctx context.Context, lis *listener, op string, rq frameReq, within time.Duration, retry bool) (json.RawMessage, bool, error) {
	var d Dialer
	if lis != nil {
		d, _ = lis.p.(Dialer)
	}
	if d == nil {
		return nil, false, &protocol.Error{Code: protocol.CodeFailed, Message: "this node has no tailnet to reach node1", Hint: "run: op node show"}
	}
	if len(rq.Arguments) > requestMax-4096 {
		return nil, false, &protocol.Error{Code: protocol.CodeBadParams, Message: "the call arguments are longer than node1 accepts"}
	}
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	for attempt := 0; ; attempt++ {
		c, n, cred, ok := v.take()
		if !ok {
			return nil, false, noAccess(protocol.CodeFailed)
		}
		fresh := c == nil
		if fresh {
			var err error
			if c, err = v.dialNode1(ctx, d, n, cred); err != nil {
				return nil, false, unreachable(n, v.dial, err)
			}
		}
		res, wrote, err := v.exchange(ctx, c, rq)
		if err == nil {
			v.put(c, n, cred)
			return res, true, nil
		}
		var w *wireError
		if errors.As(err, &w) {
			// An answer of node1: the connection is sound unless node1 ended it.
			if w.code == wireUnauthorized || w.code == wireClosed {
				_ = c.c.Close()
			} else {
				v.put(c, n, cred)
			}
			return nil, true, w.pe
		}
		_ = c.c.Close()
		if ctx.Err() != nil || errors.Is(err, os.ErrDeadlineExceeded) {
			if wrote && op == "call" {
				return nil, false, &protocol.Error{
					Code:    protocol.CodeFailed,
					Message: fmt.Sprintf("node1 did not answer within %s; the tool may have run", within),
					Hint:    "check the MCP's effect before you call it again",
				}
			}
			return nil, false, unreachable(n, within, errors.New("no answer"))
		}
		if op == "list" && retry && attempt == 0 && !fresh {
			continue
		}
		if wrote && op == "call" {
			return nil, false, unreachable(n, within, errors.New("node1 closed the connection; call was not retried"))
		}
		return nil, false, unreachable(n, within, err)
	}
}

// wireError is an error frame of node1, kept apart from a transport failure.
type wireError struct {
	code string
	pe   *protocol.Error
}

func (e *wireError) Error() string { return e.pe.Error() }
func (e *wireError) Unwrap() error { return e.pe }

// exchange writes one frame and reads its answer. wrote tells whether any byte of the frame may have reached node1.
func (v *viaClient) exchange(ctx context.Context, c *viaConn, rq frameReq) (res json.RawMessage, wrote bool, err error) {
	stop := context.AfterFunc(ctx, func() { _ = c.c.Close() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		_ = c.c.SetDeadline(dl)
	}
	v.mu.Lock()
	v.seq++
	id := v.seq
	v.mu.Unlock()
	rq.ID = json.RawMessage(fmt.Sprint(id))
	line, merr := json.Marshal(rq)
	if merr != nil {
		return nil, false, merr
	}
	wrote = true
	if _, err := c.c.Write(append(line, '\n')); err != nil {
		return nil, wrote, err
	}
	for {
		b, err := readFrame(c.br, protocol.MaxFrameBytes)
		if err != nil {
			return nil, wrote, err
		}
		var f struct {
			ID     json.RawMessage `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *wireErr        `json:"error"`
		}
		if json.Unmarshal(b, &f) != nil {
			return nil, wrote, errors.New("node1 sent a frame that is not JSON")
		}
		if f.Error != nil && (len(f.ID) == 0 || string(f.ID) == "null") {
			return nil, wrote, fromWire(*f.Error)
		}
		if string(f.ID) != fmt.Sprint(id) {
			continue
		}
		if f.Error != nil {
			return nil, wrote, fromWire(*f.Error)
		}
		_ = c.c.SetDeadline(time.Time{})
		return f.Result, wrote, nil
	}
}

func fromWire(w wireErr) error {
	code := protocol.CodeFailed
	switch w.Code {
	case wireUnauthorized, wireDenied:
		code = protocol.CodeForbidden
	case wireNotFound:
		code = protocol.CodeNotFound
	}
	msg := w.Message
	if w.Code == wireUnauthorized && !strings.HasPrefix(msg, "unauthorized") {
		msg = "unauthorized: " + msg
	}
	return &wireError{code: w.Code, pe: &protocol.Error{Code: code, Message: msg, Hint: w.Hint}}
}
