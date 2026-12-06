package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/secret"
)

type State string

const (
	StateReady State = "ready"
	StateDown  State = "down"
)

const (
	protocolVersion = "2025-06-18"
	handshakeLimit  = 30 * time.Second
	backoffBase     = time.Second
	backoffMax      = 30 * time.Second
	// stableAfter is how long a server must stay ready for its next crash to restart at the base delay.
	stableAfter  = 30 * time.Second
	maxLine      = 16 << 20
	maxListPages = 50
)

// ErrDown is the answer for a server that is not ready: its tool list and its calls are unavailable.
var ErrDown = errors.New("mcp is down")

// Status is a server's state. Tools are the objects tools/list returned, byte for byte, and are absent
// while the server is down.
type Status struct {
	Name         string            `json:"name"`
	Command      []string          `json:"command,omitempty"`
	URL          string            `json:"url,omitempty"`
	Secret       string            `json:"secret,omitempty"`
	SecretHeader string            `json:"secret_header,omitempty"`
	Node         string            `json:"node,omitempty"`
	State        State             `json:"state"`
	Tools        []json.RawMessage `json:"tools,omitempty"`
	Schema       *ContextSchema    `json:"context_schema,omitempty"`
	Error        string            `json:"error,omitempty"` // why the server is down
}

func (e Entry) status(state State) Status {
	return Status{Name: e.Name, Command: e.Command, URL: e.URL, Secret: e.Secret, SecretHeader: e.SecretHeader, Node: e.Node, State: state}
}

type rpcClient interface {
	request(ctx context.Context, method string, params any) (json.RawMessage, error)
	notify(method string) error
}

// RPCError is a JSON-RPC error an MCP answered.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string { return fmt.Sprintf("mcp error %d: %s", e.Code, e.Message) }

// Supervisor reconnects registered MCPs with backoff when a session ends.
type Supervisor struct {
	log   func(level, msg string, err error)
	store secret.Store

	mu      sync.Mutex
	servers map[string]*server
}

// NewSupervisor takes a log function for operation boundaries; nil logs nothing.
func NewSupervisor(store secret.Store, log func(level, msg string, err error)) *Supervisor {
	if log == nil {
		log = func(string, string, error) {}
	}
	return &Supervisor{store: store, log: log, servers: map[string]*server{}}
}

// Start runs the entry's server in the background. A name already running is left alone.
func (s *Supervisor) Start(e Entry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.servers[e.Name]; ok {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	sv := &server{entry: e, state: StateDown, cancel: cancel, done: make(chan struct{}), log: s.log, relist: make(chan struct{}, 1)}
	s.servers[e.Name] = sv
	go sv.run(ctx, s.store)
}

// Stop ends the server and waits for its session to close.
func (s *Supervisor) Stop(name string) {
	s.mu.Lock()
	sv, ok := s.servers[name]
	delete(s.servers, name)
	s.mu.Unlock()
	if ok {
		sv.cancel()
		<-sv.done
	}
}

func (s *Supervisor) Close() {
	s.mu.Lock()
	all := make([]string, 0, len(s.servers))
	for n := range s.servers {
		all = append(all, n)
	}
	s.mu.Unlock()
	for _, n := range all {
		s.Stop(n)
	}
}

func (s *Supervisor) get(name string) (*server, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sv, ok := s.servers[name]
	return sv, ok
}

// Status reports one server; false when the name is not running here.
func (s *Supervisor) Status(name string) (Status, bool) {
	sv, ok := s.get(name)
	if !ok {
		return Status{}, false
	}
	return sv.status(), true
}

// Call runs a tool on the named server and returns the result object unchanged.
func (s *Supervisor) Call(ctx context.Context, name, tool string, arguments json.RawMessage, meta map[string][]string) (json.RawMessage, error) {
	sv, ok := s.get(name)
	if !ok {
		return nil, fmt.Errorf("mcp %q: %w", name, ErrNotFound)
	}
	c := sv.current()
	if c == nil {
		return nil, fmt.Errorf("mcp %q: %w", name, ErrDown)
	}
	params := struct {
		Name      string              `json:"name"`
		Arguments json.RawMessage     `json:"arguments,omitempty"`
		Meta      map[string][]string `json:"_meta,omitempty"`
	}{Name: tool, Arguments: arguments, Meta: meta}
	return c.request(ctx, "tools/call", params)
}

type server struct {
	entry  Entry
	cancel context.CancelFunc
	done   chan struct{}
	log    func(level, msg string, err error)
	relist chan struct{}

	mu     sync.Mutex
	state  State
	tools  []json.RawMessage
	schema *ContextSchema
	conn   rpcClient
	why    string
}

func (sv *server) status() Status {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	st := sv.entry.status(sv.state)
	if sv.state == StateReady {
		st.Tools = append([]json.RawMessage{}, sv.tools...)
		st.Schema = sv.schema
	} else {
		st.Error = sv.why
	}
	return st
}

func (sv *server) current() rpcClient {
	sv.mu.Lock()
	defer sv.mu.Unlock()
	if sv.state != StateReady {
		return nil
	}
	return sv.conn
}

func (sv *server) setReady(c rpcClient, tools []json.RawMessage, schema *ContextSchema) {
	sv.mu.Lock()
	sv.state, sv.conn, sv.tools, sv.schema, sv.why = StateReady, c, tools, schema, ""
	sv.mu.Unlock()
}

// setDown drops the connection and the tool list together, so a down server never offers a stale list.
func (sv *server) setDown(why string) {
	sv.mu.Lock()
	sv.state, sv.conn, sv.tools, sv.schema, sv.why = StateDown, nil, nil, nil, why
	sv.mu.Unlock()
}

func backoff(attempt int) time.Duration {
	d := backoffBase
	for i := 0; i < attempt && d < backoffMax; i++ {
		d *= 2
	}
	return min(d, backoffMax)
}

func (sv *server) run(ctx context.Context, store secret.Store) {
	defer close(sv.done)
	session := sv.session
	if sv.entry.URL != "" {
		session = func(ctx context.Context) (time.Duration, error) {
			return sv.httpSession(ctx, store)
		}
	}
	attempt := 0
	for ctx.Err() == nil {
		readyFor, err := session(ctx)
		if ctx.Err() != nil {
			return
		}
		sv.log("warn", "mcp "+sv.entry.Name+" down", err)
		if readyFor >= stableAfter {
			attempt = 0
		}
		delay := backoff(attempt)
		attempt++
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// session runs one process from spawn to exit and returns how long it was ready and why it ended.
func (sv *server) session(ctx context.Context) (time.Duration, error) {
	cmd := exec.Command(sv.entry.Command[0], sv.entry.Command[1:]...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		sv.setDown(err.Error())
		return 0, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		sv.setDown(err.Error())
		return 0, err
	}
	if err := cmd.Start(); err != nil {
		sv.setDown(err.Error())
		return 0, err
	}
	c := newConn(stdin, func(method string) {
		if method == "notifications/tools/list_changed" {
			select {
			case sv.relist <- struct{}{}:
			default:
			}
		}
	})
	exited := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		c.fail(errors.New("the process ended"))
		close(exited)
	}()
	go c.read(stdout)
	end := func(cause error) (time.Duration, error) {
		_ = cmd.Process.Kill()
		<-exited
		if cause == nil {
			cause = waitErr
		}
		why := "the process ended"
		if cause != nil {
			why = cause.Error()
		}
		sv.setDown(why)
		return 0, cause
	}

	hctx, stop := context.WithTimeout(ctx, handshakeLimit)
	tools, schema, err := handshake(hctx, c)
	stop()
	if err != nil {
		return end(err)
	}
	sv.setReady(c, tools, schema)
	sv.log("info", "mcp "+sv.entry.Name+" ready", nil)
	readyAt := time.Now()
	for {
		select {
		case <-ctx.Done():
			_, _ = end(nil)
			return time.Since(readyAt), nil
		case <-exited:
			_, err := end(nil)
			return time.Since(readyAt), err
		case <-sv.relist:
			lctx, stop := context.WithTimeout(ctx, handshakeLimit)
			fresh, err := listTools(lctx, c)
			stop()
			if err != nil {
				_, err = end(err)
				return time.Since(readyAt), err
			}
			sv.mu.Lock()
			sv.tools = fresh
			sv.mu.Unlock()
		}
	}
}

func handshake(ctx context.Context, c rpcClient) ([]json.RawMessage, *ContextSchema, error) {
	init := map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "op", "version": "1"},
	}
	rawInit, err := c.request(ctx, "initialize", init)
	if err != nil {
		return nil, nil, fmt.Errorf("initialize: %w", err)
	}
	schema, err := ParseContextSchema(rawInit)
	if err != nil {
		return nil, nil, fmt.Errorf("initialize: %w", err)
	}
	if err := c.notify("notifications/initialized"); err != nil {
		return nil, nil, fmt.Errorf("initialized: %w", err)
	}
	tools, err := listTools(ctx, c)
	return tools, schema, err
}

// listTools follows nextCursor to the end and keeps each tool object as the MCP wrote it.
func listTools(ctx context.Context, c rpcClient) ([]json.RawMessage, error) {
	tools := []json.RawMessage{}
	var cursor string
	for page := 0; page < maxListPages; page++ {
		var params any = map[string]any{}
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		raw, err := c.request(ctx, "tools/list", params)
		if err != nil {
			return nil, fmt.Errorf("tools/list: %w", err)
		}
		var res struct {
			Tools      []json.RawMessage `json:"tools"`
			NextCursor string            `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("tools/list: %w", err)
		}
		tools = append(tools, res.Tools...)
		if res.NextCursor == "" {
			return tools, nil
		}
		cursor = res.NextCursor
	}
	return nil, errors.New("tools/list: too many pages")
}

type response struct {
	result json.RawMessage
	err    error
}

// conn is one JSON-RPC session over a child's stdio, one JSON message per line.
type conn struct {
	w        io.Writer
	onNotify func(method string)

	wmu sync.Mutex

	mu      sync.Mutex
	next    int64
	pending map[int64]chan response
	dead    chan struct{}
	deadErr error
}

func newConn(w io.Writer, onNotify func(string)) *conn {
	return &conn{w: w, onNotify: onNotify, pending: map[int64]chan response{}, dead: make(chan struct{})}
}

func (c *conn) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.deadErr != nil {
		return
	}
	c.deadErr = err
	close(c.dead)
}

type jsonRPCMessage struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id,omitempty"`
	Method  string `json:"method,omitempty"`
	Params  any    `json:"params,omitempty"`
	Error   any    `json:"error,omitempty"`
}

func rpcRequest(id int64, method string, params any) ([]byte, error) {
	return json.Marshal(jsonRPCMessage{JSONRPC: "2.0", ID: id, Method: method, Params: params})
}

func rpcNotify(method string) ([]byte, error) {
	return json.Marshal(jsonRPCMessage{JSONRPC: "2.0", Method: method})
}

func newLineScanner(r io.Reader) *bufio.Scanner {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), maxLine)
	return sc
}

func (c *conn) writeLine(b []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err := c.w.Write(append(b, '\n'))
	return err
}

func (c *conn) notify(method string) error {
	b, err := rpcNotify(method)
	if err != nil {
		return err
	}
	return c.writeLine(b)
}

// request sends one request and waits for its answer, for the end of ctx, or for the connection to die.
func (c *conn) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	if c.deadErr != nil {
		err := c.deadErr
		c.mu.Unlock()
		return nil, fmt.Errorf("%w: %v", ErrDown, err)
	}
	c.next++
	id := c.next
	ch := make(chan response, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	drop := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}
	b, err := rpcRequest(id, method, params)
	if err == nil {
		err = c.writeLine(b)
	}
	if err != nil {
		drop()
		return nil, fmt.Errorf("%w: %v", ErrDown, err)
	}
	select {
	case r := <-ch:
		return r.result, r.err
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	case <-c.dead:
		drop()
		return nil, fmt.Errorf("%w: %v", ErrDown, c.deadErr)
	}
}

type inbound struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *RPCError       `json:"error"`
}

func (c *conn) read(r io.Reader) {
	sc := newLineScanner(r)
	for sc.Scan() {
		var m inbound
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			continue
		}
		switch {
		case m.Method != "" && len(m.ID) > 0:
			// A request from the server: this client offers no roots, sampling or other capability.
			if b, err := json.Marshal(jsonRPCMessage{JSONRPC: "2.0", ID: m.ID, Error: map[string]any{"code": -32601, "message": "method not found"}}); err == nil {
				_ = c.writeLine(b)
			}
		case m.Method != "":
			c.onNotify(m.Method)
		default:
			var id int64
			if json.Unmarshal(m.ID, &id) != nil {
				continue
			}
			c.mu.Lock()
			ch := c.pending[id]
			delete(c.pending, id)
			c.mu.Unlock()
			if ch == nil {
				continue
			}
			if m.Error != nil {
				ch <- response{err: m.Error}
			} else {
				ch <- response{result: m.Result}
			}
		}
	}
	err := sc.Err()
	if err == nil {
		err = io.EOF
	}
	c.fail(err)
}
