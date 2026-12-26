package serve

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

type Request struct {
	ID, Method, Trace string
	Params            json.RawMessage
	Caller            protocol.Caller
}

// A *protocol.Error goes on the wire as is; any other error as code "failed".
type Handler func(ctx context.Context, req Request) (any, error)

const (
	maxEchoEvents = 100
	inboxFrames   = 256
)

type Server struct {
	logger     telemetry.Logger
	caller     protocol.Caller
	handlers   map[string]Handler
	streams    map[string]StreamHandler
	bytes      map[string]BytesHandler
	authz      *authz.Manager
	owner      *owner.Store
	roles      RoleFunc
	tokens     TokenFunc
	container  bool   // a worker container or VM node: a caller with no valid token is never the operator
	hostKeySum string // hex SHA-256 of the host key a container node accepts; "" accepts none
	name       func() string
	ownerSet   func() *bool
	containers func() ([]string, map[string]string)
	nodeRole   []func() []string
	chief      func(name string, allowEnded bool) string

	statsMu           sync.Mutex
	conns             map[*connCount]struct{}
	totalIn, totalOut atomic.Int64
}

// ConnStat is one open connection: who the carrier and hello say it is, when it opened, and the bytes it has read and written.
type ConnStat struct {
	Caller            protocol.Caller
	Since             time.Time
	BytesIn, BytesOut int64
}

type connCount struct {
	srv               *Server
	caller            protocol.Caller // guarded by srv.statsMu
	since             time.Time
	bytesIn, bytesOut atomic.Int64
}

type countedReader struct {
	c *connCount
	r io.Reader
}

func (r countedReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	r.c.bytesIn.Add(int64(n))
	r.c.srv.totalIn.Add(int64(n))
	return n, err
}

type countedWriter struct {
	c *connCount
	w io.Writer
}

func (w countedWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	w.c.bytesOut.Add(int64(n))
	w.c.srv.totalOut.Add(int64(n))
	return n, err
}

func (s *Server) track(caller protocol.Caller) *connCount {
	c := &connCount{srv: s, caller: caller, since: time.Now()}
	s.statsMu.Lock()
	s.conns[c] = struct{}{}
	s.statsMu.Unlock()
	return c
}

func (s *Server) untrack(c *connCount) {
	s.statsMu.Lock()
	delete(s.conns, c)
	s.statsMu.Unlock()
}

func (s *Server) setCaller(c *connCount, caller protocol.Caller) {
	s.statsMu.Lock()
	c.caller = caller
	s.statsMu.Unlock()
}

// Stats lists the open connections, oldest first, and the bytes read and written on every
// connection since the server was made, closed ones included.
func (s *Server) Stats() (open []ConnStat, bytesIn, bytesOut int64) {
	s.statsMu.Lock()
	for c := range s.conns {
		open = append(open, ConnStat{Caller: c.caller, Since: c.since, BytesIn: c.bytesIn.Load(), BytesOut: c.bytesOut.Load()})
	}
	s.statsMu.Unlock()
	slices.SortFunc(open, func(a, b ConnStat) int { return a.Since.Compare(b.Since) })
	return open, s.totalIn.Load(), s.totalOut.Load()
}

// NodeName is the name SetName reports; "" when none.
func (s *Server) NodeName() string {
	if s.name == nil {
		return ""
	}
	return s.name()
}

// RoleFunc gives the role of a session the caller names in hello, and whether this node holds it.
type RoleFunc func(session string) (role string, held bool)

// SetAuthz replaces the manager and the owner store New made, which log to the server's own logger. The
// manager must have been built with the store.
func (s *Server) SetAuthz(m *authz.Manager, o *owner.Store) { s.authz, s.owner = m, o }

// Authz is the manager that rates this server's requests.
func (s *Server) Authz() *authz.Manager { return s.authz }

// Owner is the owner's identity store: passkeys, logins, device links and the asks.
func (s *Server) Owner() *owner.Store { return s.owner }

// rated panics for a method with no row in the verb table, so the node never starts with an unrated method.
func rated(method string) {
	if !authz.Known(method) {
		panic(fmt.Sprintf("serve: method %q has no row in the authz verb table (internal/authz/verbs.go)", method))
	}
}

// TokenFunc gives the session a hello's token belongs to, and whether it is the live token of a launch.
type TokenFunc func(token string) (session string, ok bool)

// SetTokens sets how hello resolves a session's token; with none, no token is valid.
func (s *Server) SetTokens(f TokenFunc) { s.tokens = f }

// Container reports whether SetContainer made this a worker container node.
func (s *Server) Container() bool { return s.container }

// SetContainer makes this a worker container node: a local caller with no valid session token is a worker of
// unknown node, never the operator. hostKeySum is the hex SHA-256 of the one key that is the operator here;
// an empty or malformed sum accepts no key.
func (s *Server) SetContainer(hostKeySum string) {
	s.container = true
	s.hostKeySum = ""
	if b, err := hex.DecodeString(hostKeySum); err == nil && len(b) == sha256.Size {
		s.hostKeySum = hex.EncodeToString(b)
	}
}

// SetRoles sets how hello resolves a named session; with none, every named session is a worker.
func (s *Server) SetRoles(f RoleFunc) { s.roles = f }

// SetChiefResolver sets how a session-targeting request's "name" of "chief" becomes a session name, before
// authorization and dispatch, so both see the real session. allowEnded is true only for resume.
func (s *Server) SetChiefResolver(fn func(name string, allowEnded bool) string) { s.chief = fn }

// chiefTargeted is the methods whose "name" param names a session that the chief alias may stand for.
var chiefTargeted = map[string]bool{
	"peek": true, "watch": true, "stop": true, "resume": true, "kill": true, "cancel": true, "stats": true, "attach": true,
	"slash": true, "logs": true, "assets": true, "asset": true, "questions": true, "answer": true, "transcript": true, "image": true,
}

// resolveChiefFrame rewrites the "name" param of a session-targeting request that names the chief alias to
// the session the resolver gives; any other frame comes back unchanged.
func (s *Server) resolveChiefFrame(f protocol.Frame) protocol.Frame {
	if s.chief == nil || !chiefTargeted[f.Method] {
		return f
	}
	var p map[string]json.RawMessage
	if json.Unmarshal(f.Params, &p) != nil {
		return f
	}
	var name string
	if json.Unmarshal(p["name"], &name) != nil {
		return f
	}
	resolved := s.chief(name, f.Method == "resume")
	if resolved == name {
		return f
	}
	for k := range p {
		if strings.EqualFold(k, "name") {
			delete(p, k)
		}
	}
	p["name"], _ = json.Marshal(resolved)
	params, err := json.Marshal(p)
	if err != nil {
		return f
	}
	f.Params = params
	return f
}

// AddNodeRoles adds a source of the services this node runs; hello reports the union of every
// source, sorted, and no roles when none gives any.
func (s *Server) AddNodeRoles(f func() []string) { s.nodeRole = append(s.nodeRole, f) }

// NodeRoles is the node's roles as its hello reports them.
func (s *Server) NodeRoles() []string {
	var roles []string
	for _, f := range s.nodeRole {
		for _, r := range f() {
			if !slices.Contains(roles, r) {
				roles = append(roles, r)
			}
		}
	}
	slices.Sort(roles)
	return roles
}

// SetOwnerLoginSet sets how hello reports whether this node has an owner_login; a nil answer reports none.
func (s *Server) SetOwnerLoginSet(f func() *bool) { s.ownerSet = f }

// SetName sets how hello reports this node's tailnet name; "" reports none.
func (s *Server) SetName(f func() string) { s.name = f }

// SetContainers sets how hello reports the tailnet names of this node's container hosts and their kinds.
func (s *Server) SetContainers(f func() ([]string, map[string]string)) { s.containers = f }

func New(logger telemetry.Logger, caller protocol.Caller) *Server {
	ow := owner.New(owner.Options{Logger: logger})
	s := &Server{logger: logger, caller: caller, owner: ow, authz: authz.New(authz.Options{Logger: logger, Owner: ow}), handlers: map[string]Handler{}, streams: map[string]StreamHandler{}, bytes: map[string]BytesHandler{}, conns: map[*connCount]struct{}{}}
	return s
}

func (s *Server) Handle(method string, h Handler) { rated(method); s.handlers[method] = h }

// Serve answers frames from r on w. It returns at EOF, after the open streams
// end and every request it read is answered.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	return s.ServeCaller(ctx, r, w, s.caller)
}

// ServeCaller is Serve for a connection whose carrier has already identified the caller.
func (s *Server) ServeCaller(ctx context.Context, r io.Reader, w io.Writer, caller protocol.Caller) error {
	return s.serve(ctx, r, w, caller)
}

func (s *Server) serve(ctx context.Context, r io.Reader, w io.Writer, caller protocol.Caller) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cc := s.track(caller)
	defer s.untrack(cc)
	sess := &session{srv: s, count: cc, base: caller, caller: caller, ctx: ctx, out: protocol.NewWriter(countedWriter{cc, w}), open: map[string]*call{}}
	in := protocol.NewReader(countedReader{cc, r})

	var readErr error
	for sess.out.Err() == nil {
		f, err := in.Next()
		if err != nil {
			var fe *protocol.FrameError
			if errors.As(err, &fe) {
				sess.frameError(fe)
				continue
			}
			if !errors.Is(err, io.EOF) {
				readErr = fmt.Errorf("read frames: %w", err)
			}
			break
		}
		sess.route(f)
	}
	if sess.out.Err() != nil || readErr != nil {
		cancel()
	}
	sess.endStreams()
	sess.wg.Wait()
	if err := sess.out.Err(); err != nil {
		return fmt.Errorf("write frames: %w", err)
	}
	return readErr
}

type reqInfo struct {
	id, method, trace string
	start             time.Time
}

type call struct {
	reqInfo
	ctx    context.Context
	cancel context.CancelFunc
	inbox  chan protocol.Frame // nil for a unary request
	events bool                // a stream handler's request: the caller's end or cancel ends it with end
	held   bool                // the request waits for the owner's answer; the end of the connection cancels it

	mu   sync.Mutex
	done bool
}

type session struct {
	srv   *Server
	count *connCount
	ctx   context.Context
	out   *protocol.Writer
	wg    sync.WaitGroup
	hello bool // only the read loop touches it

	base   protocol.Caller // what the carrier says of the connection
	caller protocol.Caller // base plus what this connection's hello resolved
	proof  authz.Proof     // what the connection holds beyond its carrier

	mu   sync.Mutex
	open map[string]*call
}

func (s *session) route(f protocol.Frame) {
	switch f.Type {
	case protocol.TypeRequest:
		s.request(f)
	case protocol.TypeData, protocol.TypeControl, protocol.TypeEnd:
		s.stream(f)
	case protocol.TypeCancel:
		s.cancel(f)
	default:
		s.reject(validID(f.ID), &protocol.Error{
			Code:    protocol.CodeBadFrame,
			Message: fmt.Sprintf("a caller does not send frames of type %q", f.Type),
		})
	}
}

func (s *session) frameError(fe *protocol.FrameError) {
	if fe.Err.Code == protocol.CodeCallerForbid && fe.Method != "" && s.lookup(fe.ID) == nil {
		s.refuse(reqInfo{id: validID(fe.ID), method: fe.Method, trace: fe.Trace, start: time.Now()},
			fe.Err.Code, fe.Err.Message, "")
		return
	}
	s.reject(fe.ID, fe.Err)
}

func validID(id string) string {
	if id == "" || len(id) > protocol.MaxIDLength {
		return ""
	}
	return id
}

func (s *session) request(f protocol.Frame) {
	info := reqInfo{id: f.ID, method: f.Method, trace: f.Trace, start: time.Now()}
	switch {
	case validID(f.ID) == "":
		s.reject("", &protocol.Error{
			Code:    protocol.CodeBadFrame,
			Message: fmt.Sprintf("a request id is 1 to %d characters", protocol.MaxIDLength),
		})
		return
	case f.Method == "":
		s.refuse(info, protocol.CodeBadFrame, "the request has no method", "")
		return
	case s.lookup(f.ID) != nil:
		s.refuse(info, protocol.CodeDuplicateID, fmt.Sprintf("id %q belongs to an open request", f.ID), "use a new id")
		return
	case f.Method == "hello":
		s.helloRequest(info, f)
		return
	case !s.hello:
		s.refuse(info, protocol.CodeHelloRequired, "send hello before any other request", "send a hello request first")
		return
	}
	f = s.srv.resolveChiefFrame(f)
	refused, asked := s.denied(info, f)
	switch {
	case refused:
		return
	case f.Method == "echo":
		s.startEcho(info, f)
		return
	}
	if asked {
		_, isStream := s.srv.streams[f.Method]
		_, isBytes := s.srv.bytes[f.Method]
		if _, isUnary := s.srv.handlers[f.Method]; !isUnary || isStream || isBytes {
			s.refuse(info, protocol.CodeFailed, fmt.Sprintf("method %q cannot wait for the owner", f.Method), "")
			return
		}
	}
	if sh, ok := s.srv.streams[f.Method]; ok {
		s.startStream(info, f, sh)
		return
	}
	if bh, ok := s.srv.bytes[f.Method]; ok {
		s.startBytes(info, f, bh)
		return
	}
	h, ok := s.srv.handlers[f.Method]
	if !ok {
		s.refuse(info, protocol.CodeUnknownMethod, fmt.Sprintf("no method %q", f.Method), "see docs/PROTOCOL.md for the methods")
		return
	}
	req := s.requestOf(f)
	var held <-chan owner.AskOutcome
	var ask owner.Ask
	if asked {
		if f.Method == "owner.allow" && (s.srv.owner.TryUseReleaseGrant(s.ctx, s.caller, f.Params, f.Trace) || s.srv.owner.TryChiefCleanMain(s.ctx, s.caller, f.Params, f.Trace)) {
			asked = false
		} else {
			var err error
			if ask, held, err = s.srv.owner.BeginAsk(s.caller, f.Method, f.Params, f.Trace); err != nil {
				s.refuse(info, protocol.CodeFailed, err.Error()+"; the owner answers or withdraws one first", "run: op owner approve")
				return
			}
		}
	}
	c := s.begin(info, false)
	c.held = held != nil
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if held != nil {
			if !s.holdForOwner(c, ask, held) {
				return
			}
		}
		result, err := h(c.ctx, req)
		s.finishResult(c, result, err, false)
	}()
}

func (s *session) helloRequest(info reqInfo, f protocol.Frame) {
	var peer protocol.Hello
	var present struct {
		Proto *int `json:"proto"`
	}
	if json.Unmarshal(f.Params, &present) != nil || present.Proto == nil || json.Unmarshal(f.Params, &peer) != nil {
		s.refuse(info, protocol.CodeBadParams, "hello params are proto, min_proto, op_version, commit, session, role, node, channel, credential, token and assertion", "see docs/PROTOCOL.md")
		return
	}
	if peer.Session != "" && !protocol.ValidSessionName(peer.Session) {
		s.refuse(info, protocol.CodeBadParams, fmt.Sprintf("session %q is not a session name", peer.Session), "see docs/PROTOCOL.md")
		return
	}
	host, err := protocol.Current()
	if err != nil {
		s.refuse(info, protocol.CodeFailed, err.Error(), "")
		return
	}
	if !host.Accepts(peer.Version) {
		s.refuse(info, protocol.CodeCallerOutdated,
			fmt.Sprintf("the caller speaks protocol %d; this host needs at least %d", peer.Proto, host.MinProto),
			"update op on the calling machine")
		return
	}
	path, err := executablePath()
	if err != nil {
		s.refuse(info, protocol.CodeFailed, err.Error(), "")
		return
	}
	caller := s.base
	caller.Session = peer.Session
	switch {
	case s.base.Carrier == protocol.CarrierTailnet:
		// A role claim without a valid assertion is a worker, whatever the peer's protocol.
		caller.Role = protocol.RoleWorker
		if protocol.ValidSessionName(peer.Node) {
			caller.Node = peer.Node
		}
	default:
		caller = s.srv.localCaller(caller, peer)
	}
	// A session cannot claim the page: a caller with a session keeps its worker or chief role.
	if peer.Channel == protocol.ChannelPage && s.base.Carrier != protocol.CarrierTailnet && caller.Session == "" {
		caller.Channel = protocol.ChannelPage
	}
	caller, proof := s.srv.authz.Resolve(caller, peer)
	caller = s.srv.authz.ApplyPeerClaim(caller, peer, s.srv.container)
	result := protocol.HelloResult{
		Version:   host,
		OpVersion: buildinfo.Version,
		Commit:    buildinfo.Commit,
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		Path:      path,
		Caller:    caller,
		Boot:      s.srv.authz.Boot(),
		NodeID:    s.srv.authz.NodeID(),
	}
	if s.srv.name != nil {
		result.Name = s.srv.name()
	}
	result.Roles = s.srv.NodeRoles()
	if s.srv.ownerSet != nil {
		result.OwnerLoginSet = s.srv.ownerSet()
	}
	if s.srv.containers != nil {
		result.Containers, result.ContainerKinds = s.srv.containers()
	}
	b, err := json.Marshal(result)
	if err != nil {
		s.refuse(info, protocol.CodeFailed, err.Error(), "")
		return
	}
	s.hello, s.caller, s.proof = true, caller, proof
	s.srv.setCaller(s.count, caller)
	_ = s.out.Write(protocol.Frame{ID: f.ID, Type: protocol.TypeResponse, Result: b})
	s.log(info, nil)
}

// localCaller rates a unix-socket hello: a live token names the session and gives its role; a name without its
// token is a worker of unknown node; on a container node a hello with neither is a worker too, unless it holds
// the host key. Only then is the caller the terminal caller, the operator.
func (s *Server) localCaller(caller protocol.Caller, peer protocol.Hello) protocol.Caller {
	if s.tokens != nil && peer.Token != "" {
		if name, ok := s.tokens(peer.Token); ok {
			caller.Session = name
			caller.Role, caller.Node = s.roleOf(name)
			return caller
		}
	}
	if peer.Session != "" {
		caller.Role, caller.Node = protocol.RoleWorker, protocol.NodeUnknown
		return caller
	}
	if s.container {
		if !s.isHostKey(peer.Token) {
			caller.Role, caller.Node = protocol.RoleWorker, protocol.NodeUnknown
		}
	}
	return caller
}

func (s *Server) isHostKey(token string) bool {
	if s.hostKeySum == "" || token == "" {
		return false
	}
	sum := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(s.hostKeySum)) == 1
}

func (s *Server) roleOf(session string) (role, node string) {
	if s.roles == nil {
		return protocol.RoleWorker, ""
	}
	role, held := s.roles(session)
	if role != protocol.RoleChief {
		role = protocol.RoleWorker
	}
	if !held {
		return role, protocol.NodeUnknown
	}
	return role, ""
}

func executablePath() (string, error) {
	p, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("find the running op: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved, nil
	}
	return p, nil
}

func targetOf(f protocol.Frame) authz.Target {
	var p struct {
		Name, Role, Kind, To, Command, ID string
		New                               bool `json:"new"`
	}
	_ = json.Unmarshal(f.Params, &p)
	return authz.Target{Name: p.Name, Role: p.Role, Kind: p.Kind, To: p.To, Command: p.Command, ID: p.ID, New: p.New}
}

func errorFrame(id string, perr *protocol.Error) protocol.Frame {
	return protocol.Frame{ID: id, Type: protocol.TypeError, Error: perr}
}

func asProtocolError(err error) *protocol.Error {
	var perr *protocol.Error
	if errors.As(err, &perr) {
		return perr
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
}

// A log failure cannot be reported: stdout carries only frames.
func (s *session) log(info reqInfo, cause error) {
	if cause == nil && info.method == "ping" {
		return // the node's watchdog and a waiting caller ping to learn the node answers
	}
	e := telemetry.Entry{
		Time:       info.start,
		Level:      "info",
		Msg:        "request ok",
		Op:         "rpc." + info.method,
		Status:     "ok",
		DurationMS: time.Since(info.start).Milliseconds(),
		Trace:      info.trace,
	}
	if cause != nil {
		e.Level, e.Msg, e.Status, e.Error = "error", "request failed", "error", cause.Error()
		var perr *protocol.Error
		if errors.As(cause, &perr) && perr.Code == protocol.CodeForbidden {
			e.Level, e.Msg, e.Status = "warn", "request refused", "denied"
		}
	}
	_ = s.srv.logger.Log(e)
}
