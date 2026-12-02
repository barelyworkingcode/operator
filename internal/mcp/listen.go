package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// ListenPort is the tailnet port of the MCP listener. It binds inside the node's tailnet stack, so no host
// interface answers on it.
const ListenPort = 7181

const (
	listenOff       = "off"
	listenPending   = "pending"
	listenListening = "listening"
	listenRefused   = "refused"

	firstFrameMax  = 512
	requestMax     = 1 << 20
	firstFrameWait = 10 * time.Second
	goodbyeWait    = time.Second
	writeWait      = 10 * time.Second
	prewarmWait    = 2 * time.Minute
)

// TLSProvider is the tailnet side of the listener; the mesh service satisfies it, so this package never imports tsnet.
type TLSProvider interface {
	Name() (string, error)
	// Plain is the node's name when the network needs no TLS: the listener then serves unencrypted and fetches no certificate.
	Plain() (name string, ok bool)
	Config() (*tls.Config, error)
	Listen(port uint16) (net.Listener, error)
	Prewarm(ctx context.Context) error
	OnReady(func()) // called each time the tailnet comes up
	SelfAddr() (netip.Addr, error)
	// ErrKind names a Name error: joining, no-tailnet, no-magicdns, no-https, or "" for any other.
	ErrKind(err error) string
}

// ListenerStatus is the "listener" field of mcp.ls. State "listening" means the listener accepts connections.
type ListenerStatus struct {
	State string `json:"state"` // off|pending|listening|refused
	Name  string `json:"name,omitempty"`
	Port  int    `json:"port,omitempty"`
	Conns int    `json:"conns"` // authenticated connections open now
	Error string `json:"error,omitempty"`
	Hint  string `json:"hint,omitempty"`
}

type EndpointResult struct {
	Name string `json:"name"`
	Addr string `json:"addr"`
	Port int    `json:"port"`
}

// Wire codes of an error frame.
const (
	wireUnauthorized = "unauthorized"
	wireDenied       = "denied"
	wireFailed       = "failed"
	wireNotFound     = "not_found"
	wireRefused      = "refused"
	wireClosed       = "closed"
)

type wireErr struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

type frameReq struct {
	ID        json.RawMessage `json:"id"`
	Op        string          `json:"op"`
	MCP       string          `json:"mcp"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
}

// listener is the node's MCP listener on the tailnet.
// closed, up, armed and active are independent inputs. state (off, pending, listening, refused) is written
// only in startLocked, bind, fail and accept. status re-asks the network for a node that is not listening,
// so the line does not read pending for a node that never joined.
type listener struct {
	s      *Service
	p      TLSProvider
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	closed  bool
	up      bool // the tailnet is up
	armed   bool // the registry holds an MCP, so the node serves them
	active  bool // a bind goroutine runs
	state   string
	name    string
	errText string
	hint    string
	ln      net.Listener
	conns   map[*peerConn]struct{}
}

// SetTailnet gives the listener a tailnet. A node whose registry holds an MCP binds each time the tailnet comes up, and
// a node that adds its first MCP binds then; both serve list and call to a project's credential. Set it before the node serves.
func (s *Service) SetTailnet(p TLSProvider) {
	ctx, cancel := context.WithCancel(context.Background())
	l := &listener{s: s, p: p, ctx: ctx, cancel: cancel, state: listenOff, conns: map[*peerConn]struct{}{}}
	s.lis = l
	s.closeProject = l.closeProject
	p.OnReady(l.ready)
}

// ready runs each time the tailnet comes up. A node with no MCP in its registry binds nothing and fetches no
// certificate.
func (l *listener) ready() {
	if f, err := Load(l.s.stateDir); err == nil && len(f.MCPs) > 0 {
		l.mu.Lock()
		l.armed = true
		l.mu.Unlock()
	}
	l.mu.Lock()
	l.up = true
	l.startLocked(true)
}

// arm turns the listener on once the node holds an MCP to serve.
func (l *listener) arm() {
	l.mu.Lock()
	l.armed = true
	l.startLocked(false)
}

// startLocked releases l.mu. It starts a bind when the node serves MCPs, the tailnet is up and, unless
// rebind is set, none runs.
func (l *listener) startLocked(rebind bool) {
	if l.closed || !l.armed || !l.up || (l.active && !rebind) {
		l.mu.Unlock()
		return
	}
	if l.state == listenOff {
		l.state = listenPending
	}
	l.active = true
	l.wg.Add(1)
	l.mu.Unlock()
	go l.bind()
}

func (l *listener) shutdown() {
	l.mu.Lock()
	l.closed = true
	ln := l.ln
	l.ln = nil
	var open []*peerConn
	for pc := range l.conns {
		open = append(open, pc)
	}
	l.mu.Unlock()
	l.cancel()
	if ln != nil {
		_ = ln.Close()
	}
	for _, pc := range open {
		_ = pc.c.Close()
	}
	l.wg.Wait()
}

func (l *listener) fail(err error, hint string) {
	l.mu.Lock()
	l.state, l.errText, l.hint = listenRefused, err.Error(), hint
	l.mu.Unlock()
	l.s.logLine("warn", "mcp listener", err)
}

// bind opens the tailnet port, fetches the certificate, then accepts. A listener from an earlier tailnet is closed.
func (l *listener) bind() {
	defer l.wg.Done()
	defer func() {
		l.mu.Lock()
		l.active = false
		l.mu.Unlock()
	}()
	name, plain, err := l.nodeName()
	if err != nil {
		if l.p.ErrKind(err) != "joining" {
			l.fail(err, l.certHint(err))
		}
		return
	}
	ln, err := l.p.Listen(ListenPort)
	if err != nil {
		l.fail(fmt.Errorf("listen on the tailnet port %d: %w", ListenPort, err), "another program holds the port; the MCP listener needs tailnet port 7181")
		return
	}
	l.mu.Lock()
	old := l.ln
	if l.closed {
		l.mu.Unlock()
		_ = ln.Close()
		return
	}
	l.ln, l.name, l.state, l.errText, l.hint = ln, name, listenPending, "", ""
	l.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	var tln net.Listener = ln
	if !plain {
		pctx, cancel := context.WithTimeout(l.ctx, prewarmWait)
		werr := l.p.Prewarm(pctx)
		cancel()
		if werr != nil && l.ctx.Err() == nil {
			l.s.logLine("warn", "mcp listener certificate", werr)
		}
		tln = tls.NewListener(ln, serverConfig(l.p))
	}
	l.mu.Lock()
	if l.ln == ln && !l.closed {
		l.state = listenListening
	}
	l.mu.Unlock()
	l.accept(tln, ln)
}

// nodeName is the name the listener serves under: the network's own on a plain network, else the certificate name.
func (l *listener) nodeName() (name string, plain bool, err error) {
	if n, ok := l.p.Plain(); ok {
		return n, true, nil
	}
	name, err = l.p.Name()
	return name, false, err
}

func (l *listener) accept(tln net.Listener, raw net.Listener) {
	for {
		c, err := tln.Accept()
		if err != nil {
			l.mu.Lock()
			if l.ln == raw {
				l.ln = nil
				if !l.closed {
					l.state, l.errText, l.hint = listenPending, "the tailnet listener closed", "it binds again when the tailnet comes back"
				}
			}
			l.mu.Unlock()
			return
		}
		l.wg.Add(1)
		go func() {
			defer l.wg.Done()
			l.handle(c)
		}()
	}
}

func (l *listener) certHint(err error) string {
	switch l.p.ErrKind(err) {
	case "no-tailnet":
		return "run: op setup"
	case "no-magicdns":
		return "turn on MagicDNS on the DNS page of the tailnet console"
	case "no-https":
		return "turn on HTTPS Certificates on the DNS page of the tailnet console; the node and tailnet names go into a public log"
	}
	return "see the node log, op: mcp"
}

func (l *listener) status() ListenerStatus {
	l.mu.Lock()
	st := ListenerStatus{State: l.state, Name: l.name, Port: ListenPort, Conns: len(l.conns), Error: l.errText, Hint: l.hint}
	armed := l.armed
	l.mu.Unlock()
	if !armed {
		return ListenerStatus{State: listenOff, Hint: "this node serves no MCP; the listener starts when one is added: op mcp add"}
	}
	if st.State == listenListening {
		return st
	}
	// Not listening: the tailnet may be down, joining, or without a certificate name. Ask it, so the line
	// does not read "pending" for a node that never joined.
	name, _, err := l.nodeName()
	kind := ""
	if err != nil {
		kind = l.p.ErrKind(err)
	}
	switch {
	case err == nil:
		if st.Error != "" {
			st.State = listenRefused
		}
	case kind == "joining":
		st.State, st.Error, st.Hint = listenPending, "", ""
	case kind == "no-tailnet":
		st.State, st.Name, st.Port, st.Error, st.Hint = listenOff, "", 0, "", "run: op setup"
	default:
		st.State, st.Error, st.Hint = listenRefused, err.Error(), l.certHint(err)
	}
	if name != "" {
		st.Name = name
	}
	return st
}

// peerConn is one authenticated connection. It holds the credential only to hand it to Service.Tools and
// Service.Call; the project comes from the credential at the first frame.
type peerConn struct {
	l       *listener
	c       net.Conn
	project string
	cred    string
	ctx     context.Context
	cancel  context.CancelFunc

	wmu     sync.Mutex
	bye     sync.Once
	byeDone bool
}

var errFrameLong = errors.New("frame too long")

// readFrame reads one newline-ended frame of at most max bytes.
func readFrame(br *bufio.Reader, max int) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > max+2 {
			return nil, errFrameLong
		}
		if err == nil {
			return bytes.TrimRight(buf, "\r\n"), nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

func (l *listener) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(firstFrameWait))
	br := bufio.NewReaderSize(c, 4096)
	line, err := readFrame(br, firstFrameMax)
	cred, project, ok := "", "", false
	if err == nil {
		cred, project, ok = l.authenticate(line)
	}
	if !ok {
		l.reject(c)
		return
	}
	pc := &peerConn{l: l, c: c, project: project, cred: cred}
	pc.ctx, pc.cancel = context.WithCancel(l.ctx)
	defer pc.cancel()
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.conns[pc] = struct{}{}
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.conns, pc)
		l.mu.Unlock()
	}()
	// A revoke or rotate between the lookup and the registration above found no connection to close.
	if _, ok := Resolve(l.s.stateDir, cred); !ok {
		pc.goodbye()
		return
	}
	_ = c.SetDeadline(time.Time{})
	pc.serve(br)
}

// authenticate reads the credential of the first frame. Nothing is recorded: a stranger writes nothing to the record.
func (l *listener) authenticate(line []byte) (cred, project string, ok bool) {
	var f struct {
		Credential string `json:"credential"`
	}
	if json.Unmarshal(line, &f) != nil || f.Credential == "" {
		return "", "", false
	}
	project, ok = Resolve(l.s.stateDir, f.Credential)
	return f.Credential, project, ok
}

// reject answers a bad first frame with one error line and closes. It reads no request: the bytes the client
// already sent are discarded unread, so the close does not reset the line away from the client.
func (l *listener) reject(c net.Conn) {
	l.s.logLine("warn", "refused a connection with no valid credential", nil)
	_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, _ = c.Write(errorLine(nil, wireErr{Code: wireUnauthorized, Message: "unauthorized: the credential is not known", Hint: "the project's credential is shown once; rotate it: op project rotate <project>"}))
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	_ = c.SetReadDeadline(time.Now().Add(time.Second))
	_, _ = io.Copy(io.Discard, io.LimitReader(c, 64<<10))
}

func errorLine(id json.RawMessage, e wireErr) []byte {
	b, _ := json.Marshal(e)
	out := []byte(`{`)
	if len(id) > 0 {
		out = append(out, `"id":`...)
		out = append(out, id...)
		out = append(out, ',')
	}
	out = append(out, `"error":`...)
	out = append(out, b...)
	return append(out, "}\n"...)
}

func resultLine(id, result json.RawMessage) []byte {
	if bytes.ContainsAny(result, "\r\n") {
		var buf bytes.Buffer
		if json.Compact(&buf, result) == nil {
			result = buf.Bytes()
		}
	}
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	out := append([]byte(`{"id":`), id...)
	out = append(out, `,"result":`...)
	out = append(out, result...)
	return append(out, "}\n"...)
}

func (pc *peerConn) write(b []byte) error {
	pc.wmu.Lock()
	defer pc.wmu.Unlock()
	if pc.byeDone || pc.ctx.Err() != nil {
		return net.ErrClosed
	}
	_ = pc.c.SetWriteDeadline(time.Now().Add(writeWait))
	_, err := pc.c.Write(b)
	return err
}

// goodbye ends the connection with a closed frame. It cuts a write in progress first, so a slow reader cannot hold it.
func (pc *peerConn) goodbye() {
	pc.bye.Do(func() {
		pc.cancel()
		_ = pc.c.SetWriteDeadline(time.Now().Add(goodbyeWait))
		pc.wmu.Lock()
		pc.byeDone = true
		_ = pc.c.SetWriteDeadline(time.Now().Add(goodbyeWait))
		_, _ = pc.c.Write(errorLine(nil, wireErr{Code: wireClosed, Message: "closed: the project's access changed", Hint: "relaunch the project, or run: op project grant ls <project>"}))
		pc.wmu.Unlock()
		_ = pc.c.Close()
	})
}

// closeProject closes every connection of the project. One narrowing ends them all,
// and the agent's next connection is judged by the rules as they stand. It returns once each goodbye is written or timed out.
func (l *listener) closeProject(project string) {
	l.mu.Lock()
	var hit []*peerConn
	for pc := range l.conns {
		if pc.project == project {
			hit = append(hit, pc)
		}
	}
	l.mu.Unlock()
	var wg sync.WaitGroup
	for _, pc := range hit {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pc.goodbye()
		}()
	}
	wg.Wait()
}

var opName = regexp.MustCompile(`^[a-z._]{1,32}$`)

func (pc *peerConn) serve(br *bufio.Reader) {
	for {
		line, err := readFrame(br, requestMax)
		if err != nil {
			if errors.Is(err, errFrameLong) {
				pc.refuseFrame("frame too long")
				_ = pc.write(errorLine(nil, wireErr{Code: wireRefused, Message: "refused: the frame is longer than 1 MiB"}))
			}
			return
		}
		var rq frameReq
		if json.Unmarshal(line, &rq) != nil {
			pc.refuseFrame("frame not served: malformed")
			if pc.write(errorLine(nil, wireErr{Code: wireRefused, Message: "refused: the frame is not a JSON object with an op"})) != nil {
				return
			}
			continue
		}
		var out []byte
		switch rq.Op {
		case "list":
			out = pc.list(rq)
		case "call":
			out = pc.call(rq)
		default:
			name := "(none)"
			if opName.MatchString(rq.Op) {
				name = rq.Op
			} else if rq.Op != "" {
				name = "(invalid)"
			}
			pc.refuseFrame("frame not served: " + name)
			out = errorLine(rq.ID, wireErr{Code: wireRefused, Message: "refused: this listener serves list and call only", Hint: "an agent lists and calls; grants change on the node that holds the MCP"})
		}
		if pc.write(out) != nil {
			return
		}
	}
}

func (pc *peerConn) refuseFrame(reason string) {
	e := RecordEntry{Kind: KindFrame, Project: pc.project, Outcome: OutcomeDenied, Reason: reason}
	if err := Record(pc.l.s.stateDir, e); err != nil {
		pc.l.s.logLine("error", "record frame", err)
	}
}

func (pc *peerConn) list(rq frameReq) []byte {
	res, err := pc.l.s.Tools(pc.ctx, ToolsParams{Credential: pc.cred, MCP: rq.MCP})
	if err != nil {
		return errorLine(rq.ID, toWire(err))
	}
	b, err := json.Marshal(res)
	if err != nil {
		return errorLine(rq.ID, wireErr{Code: wireFailed, Message: err.Error()})
	}
	return resultLine(rq.ID, b)
}

func (pc *peerConn) call(rq frameReq) []byte {
	res, err := pc.l.s.Call(pc.ctx, CallParams{Credential: pc.cred, MCP: rq.MCP, Tool: rq.Tool, Arguments: rq.Arguments})
	if err != nil {
		return errorLine(rq.ID, toWire(err))
	}
	return resultLine(rq.ID, res)
}

func toWire(err error) wireErr {
	var pe *protocol.Error
	if !errors.As(err, &pe) {
		return wireErr{Code: wireFailed, Message: err.Error()}
	}
	w := wireErr{Code: wireFailed, Message: pe.Message, Hint: pe.Hint}
	switch {
	case bytes.HasPrefix([]byte(pe.Message), []byte("unauthorized")):
		w.Code = wireUnauthorized
	case bytes.HasPrefix([]byte(pe.Message), []byte("denied")):
		w.Code = wireDenied
	case pe.Code == protocol.CodeNotFound:
		w.Code = wireNotFound
	}
	return w
}

// endpoint answers where a container node reaches this node's listener. It needs the listener to accept.
func (s *Service) endpoint(_ context.Context, req serve.Request) (any, error) {
	if s.lis == nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node has no tailnet support", Hint: "run: op setup"}
	}
	st := s.lis.status()
	if st.State != listenListening {
		msg := "the MCP listener is " + st.State
		if st.Error != "" {
			msg += ": " + st.Error
		}
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: msg, Hint: st.Hint}
	}
	addr, err := s.lis.p.SelfAddr()
	if err != nil || !addr.IsValid() {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node has no tailnet address yet", Hint: "run: op node show"}
	}
	return EndpointResult{Name: st.Name, Addr: addr.String(), Port: ListenPort}, nil
}
