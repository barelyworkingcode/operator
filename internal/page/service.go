// Package page serves the workspace page: an HTTP server on loopback, signed in with a key, that
// relays one browser WebSocket to the nodes as an operator.
package page

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/transport"
)

//go:embed static
var embedded embed.FS

const (
	startHint = "run: op node up --page"
	fixHint   = "fix ~/.op/page.json"
	dirEnv    = "OP_PAGE_DIR"
)

// pageCSP is the page's Content-Security-Policy. style-src carries 'unsafe-inline' for one reason: xterm.js, which
// draws the Terminal view, builds <style> elements at run time (theme colours, cell size, scrollbar), and under
// style-src 'self' the browser blocks them, so the terminal draws with no colours and wrong cell sizes.
// It widens only styles. script-src stays 'self', so no inline or outside script runs, and no directive for
// images, connections or defaults changed. Agent text reaches the page as sanitised Markdown (markdown.js), and
// script-src 'self' stays the last wall if that sanitiser fails. img, connect and font stay 'self', so CSS cannot
// send data out. base-uri and form-action do not fall back to default-src, so they are set to 'none'; frame-src
// would fall back to 'self', which allows the page in a frame; object-src is explicit. frame-src is the one path
// where a mockup, a file pane or a theme pack backdrop lives, on the request's own host, so the page can frame those and nothing else.
func pageCSP(r *http.Request) string {
	return "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; media-src 'self' blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; frame-src " + mockupFrameSrc(r) + "; object-src 'none'"
}

var cspHostRe = regexp.MustCompile(`^[A-Za-z0-9.:\[\]-]+$`)

func mockupFrameSrc(r *http.Request) string {
	if !cspHostRe.MatchString(r.Host) {
		return "'none'"
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host + MockupRoute + " " + scheme + "://" + r.Host + FileRoute + " " + scheme + "://" + r.Host + themeRoute
}

type Options struct {
	StateDir string
	Store    secret.Store
	Logger   telemetry.Logger
	DialNode transport.DialNode // the default source dials the node with it
	Source   Source             // default: this node's socket
	SignIn   SignIn             // default: the store's page key, and a passkey when Passkeys is set
	Passkeys PasskeyVerifier
	// Credential is the page credential the node minted; the default source presents it in its hello.
	Credential string
	Listen     []string // addresses the node binds at start besides page.json's; saved after they bind
	// TLS supplies the tailnet name, certificate and listener when page.json sets "tls":"tailnet".
	TLS TLSProvider
	// Clock is the time every mockup token is minted and checked against; default the system clock.
	Clock func() time.Time
}

// StartParams: Listen are addresses to bind besides page.json's; each that binds is saved to it.
type StartParams struct {
	Listen []string `json:"listen,omitempty"`
}

type LinkParams struct {
	Base string `json:"base"`
	New  bool   `json:"new"`
}

type LinkResult struct {
	URL string `json:"url"`
	// Note is set when the URL holds no key because the base is HTTPS and a passkey is enrolled.
	Note string `json:"note,omitempty"`
}

type StartResult struct {
	Addr string    `json:"addr"`
	Base string    `json:"base"`
	URLs []string  `json:"urls,omitempty"` // one per address served, the loopback one first
	TLS  TLSStatus `json:"tls"`

	TailnetSignIn *TailnetSignInStatus `json:"tailnet_signin,omitempty"` // omitted when the mode is off
}

// Service is the node's page server while page.json exists.
type Service struct {
	opts    Options
	source  Source
	signIn  SignIn
	pk      *passkeySignIn // nil when the node offers no passkey sign-in
	askCh   challenges     // the challenges that may answer an ask, each bound to one ask
	mockups *mockupStore   // the mockup panes and their tokens
	files   *fileStore     // the file panes and their tokens

	chiefIssuesOnce sync.Once
	chiefIssues     string

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	running bool
	reopen  bool // CloseFor ended a running page; Reopen serves it again
	cfg     Config
	addr    string
	http    *http.Server
	sockets map[*wsConn]string // the paired app's device id per socket, "" for a browser
	lns     map[string]bool    // the listen addresses already bound
	tls     tlsHosts
	tlsRun  tlsRun
	tlsUp   atomic.Bool // the HTTPS listener is bound; read per request, so not under mu
}

func NewService(opts Options) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	s := &Service{opts: opts, ctx: ctx, cancel: cancel, sockets: map[*wsConn]string{}, mockups: newMockupStore(), files: newFileStore()}
	s.source = opts.Source
	if s.source == nil {
		src := NewLocalSource(opts.StateDir, opts.DialNode)
		src.SetCredential(opts.Credential)
		s.source = src
	}
	s.signIn = opts.SignIn
	if s.signIn == nil {
		s.signIn = keySignIn{opts.Store, s.keyRetired}
		if opts.Passkeys != nil {
			s.pk = &passkeySignIn{store: opts.Store, verifier: opts.Passkeys}
			s.signIn = eitherSignIn{s.pk, s.signIn}
		}
	}
	if fh, ok := opts.Passkeys.(flowHost); ok {
		fh.SetFlowBase(s.flowBase)
	}
	return s
}

// flowHost is the login-flow side of the node's passkey check: it takes the page's HTTPS address and serves its ceremonies.
type flowHost interface {
	SetFlowBase(base func() (rpID, origin string, ok bool))
	ServeFlow(w http.ResponseWriter, r *http.Request) bool
}

var _ flowHost = (*owner.Store)(nil)

// flowBase is the tailnet name and https address once the HTTPS listener is up; until then a login ceremony runs on localhost.
func (s *Service) flowBase() (rpID, origin string, ok bool) {
	pol := s.hostPolicy()
	if pol.tls.name == "" {
		return "", "", false
	}
	return strings.ToLower(pol.tls.name), pol.address(true), true
}

// serveLogin answers the ceremony routes of a login flow over HTTPS. The flow's code is the credential.
func (s *Service) serveLogin(w http.ResponseWriter, r *http.Request) bool {
	fh, _ := s.opts.Passkeys.(flowHost)
	if fh == nil || r.TLS == nil || !strings.HasPrefix(r.URL.Path, "/login/") {
		return false
	}
	return fh.ServeFlow(w, r)
}

func (s *Service) Register(srv *serve.Server) {
	srv.Handle("page.link", s.linkHandler)
	srv.Handle("page.start", s.startHandler)
	srv.Handle("passkey.add", s.deviceHandler)
	srv.Handle("page.apps", s.appsHandler)
	srv.Handle("page.apps.rm", s.appsRmHandler)
	srv.Handle("mockup.list", s.mockupListHandler)
	srv.Handle("mockup.open", s.mockupOpenHandler)
	srv.Handle("page.focus", s.focusHandler)
	srv.Handle("page.open", s.fileOpenHandler)
	srv.AddNodeRoles(s.roles)
	if s.opts.TLS != nil {
		s.opts.TLS.OnReady(s.tlsReady)
	}
	cfg, ok, err := LoadConfig(s.opts.StateDir)
	if err != nil {
		s.log("error", "page.up", err)
		return
	}
	if !ok {
		return
	}
	if cfg.Port == 0 {
		if cfg, err = EnsurePort(s.opts.StateDir); err != nil {
			s.log("error", "page.up", err)
			return
		}
	}
	if _, err := s.start(cfg, s.opts.Listen); err != nil {
		s.log("error", "page.up", err)
	}
}

// snapshotSocketsLocked copies the open WebSocket connections. Caller holds s.mu.
func (s *Service) snapshotSocketsLocked() []*wsConn {
	socks := make([]*wsConn, 0, len(s.sockets))
	for w := range s.sockets {
		socks = append(socks, w)
	}
	return socks
}

func closeTransport(hs *http.Server, socks []*wsConn) {
	if hs != nil {
		_ = hs.Close()
	}
	for _, w := range socks {
		w.close(closeNormal)
	}
}

func (s *Service) Close(context.Context) error {
	s.cancel()
	s.mu.Lock()
	hs, socks := s.http, s.snapshotSocketsLocked()
	s.mu.Unlock()
	closeTransport(hs, socks)
	s.wg.Wait()
	return nil
}

func (s *Service) roles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return nil
	}
	return []string{RolePage}
}

// start binds the listener and serves. It returns once the listener is bound; a second call changes nothing.
func (s *Service) start(cfg Config, extra []string) (StartResult, error) {
	name, nameErr := s.lookupName(cfg.TLS == TLSTailnet)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		s.cfg.TLS, s.cfg.TLSPort, s.cfg.TLSTailnetPort, s.cfg.TLSListen = cfg.TLS, cfg.TLSPort, cfg.TLSTailnetPort, cfg.TLSListen
		s.cfg.TailnetSignIn, s.cfg.TailnetSignInDevices = cfg.TailnetSignIn, cfg.TailnetSignInDevices
		s.bindTLS(name, nameErr)
		return s.withTailnetStatus(s.bindListen(cfg, extra))
	}
	if s.ctx.Err() != nil {
		return StartResult{}, errors.New("the node is stopping")
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.port()))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return StartResult{}, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("listen on %s: %v", addr, err),
			Hint: "free the port, or set another in ~/.op/page.json"}
	}
	s.http = &http.Server{
		Handler:           http.HandlerFunc(s.serveHTTP),
		ConnContext:       tailnetConnContext,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	s.cfg, s.addr, s.running = cfg, addr, true
	hs := s.http
	s.serve(hs, ln)
	s.log("info", "page.up", nil)
	s.lns = map[string]bool{}
	s.bindTLS(name, nameErr)
	return s.withTailnetStatus(s.bindListen(cfg, extra))
}

// withTailnetStatus adds the tailnet sign-in status to a start result. Caller holds s.mu.
func (s *Service) withTailnetStatus(res StartResult, err error) (StartResult, error) {
	res.TailnetSignIn = s.tailnetStatus()
	return res, err
}

func (s *Service) startHandler(_ context.Context, req serve.Request) (any, error) {
	if err := s.refuseCaller(req); err != nil {
		return nil, err
	}
	cfg, ok, err := LoadConfig(s.opts.StateDir)
	if cerr := telemetry.ConfigError(err, ok, "this node does not serve the page: ~/.op/page.json does not exist", fixHint, startHint); cerr != nil {
		return nil, cerr
	}
	if cfg.Port == 0 {
		if cfg, err = EnsurePort(s.opts.StateDir); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "check the permissions of ~/.op"}
		}
	}
	var p StartParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "page.start params are listen", Hint: "see docs/PROTOCOL.md"}
		}
	}
	for _, a := range p.Listen {
		if err := ValidListenFor(a, cfg); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("listen %q %s", a, errText(err))}
		}
	}
	return s.start(cfg, p.Listen)
}

func (s *Service) linkHandler(_ context.Context, req serve.Request) (any, error) {
	if err := s.refuseCaller(req); err != nil {
		return nil, err
	}
	var p LinkParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "page.link params are base and new", Hint: "see docs/PROTOCOL.md"}
		}
	}
	if p.Base != "" {
		if err := ValidBase(p.Base); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("base %q is %v", p.Base, err)}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node does not serve the page", Hint: startHint}
	}
	effective := s.cfg.BaseURL()
	if p.Base != "" {
		effective = strings.TrimRight(p.Base, "/")
	}
	retired := s.keyRetired() || strings.HasPrefix(effective, "https://") && s.keyRetiredOnHTTPS()
	if retired && p.New {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "the page key is retired: --new has nothing to renew",
			Hint: retiredHint}
	}
	if p.Base != "" {
		next := s.cfg
		next.Base = strings.TrimRight(p.Base, "/")
		if err := SaveConfig(s.opts.StateDir, next); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "check the permissions of ~/.op"}
		}
		s.cfg = next
	}
	if retired {
		s.log("info", "page.link", nil)
		note := httpsRetiredNote
		if !strings.HasPrefix(effective, "https://") {
			note = plainRetiredNote
		}
		return LinkResult{URL: s.cfg.BaseURL() + "/", Note: note}, nil
	}
	key, err := mintKey(s.opts.Store, p.New)
	if err != nil {
		var se *secret.Error
		if errors.As(err, &se) {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: se.Message, Hint: se.Hint}
		}
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "store the page key: " + err.Error()}
	}
	s.log("info", "page.link", nil)
	return LinkResult{URL: s.cfg.BaseURL() + "/?" + keyParam + "=" + url.QueryEscape(key)}, nil
}

const (
	httpsRetiredNote = "the page key is retired on HTTPS: open the link and tap the passkey; on a device with none, run: op owner passkey"
	plainRetiredNote = "the page key is retired on this node, which serves HTTPS and holds a passkey: this plain-HTTP address has no sign-in " +
		"(a passkey works on localhost and HTTPS only); open the HTTPS address and tap the passkey, or run: op owner passkey"
	retiredHint = "open the HTTPS address, or http://localhost, and tap the passkey; a LAN plain-HTTP page has no sign-in on this node"
)

// keyRetiredOnHTTPS is true once the node holds a passkey: from then on an HTTPS listener signs in by passkey
// only. Any enrolled passkey counts, so a passkey made for another host name never leaves the key open on HTTPS.
func (s *Service) keyRetiredOnHTTPS() bool {
	h, ok := s.opts.Passkeys.(interface{ HoldsPasskey() bool })
	return ok && h.HoldsPasskey()
}

// keyRetired is true for every listener of a node that serves HTTPS and holds a passkey: plain HTTP on the
// loopback or the LAN included, so a chief on the socket cannot read a key that opens the page. A LAN plain-HTTP
// page then has no sign-in: a passkey works on localhost and HTTPS only.
func (s *Service) keyRetired() bool { return s.tlsUp.Load() && s.keyRetiredOnHTTPS() }

// refuseCaller keeps the key on this node's own socket: a worker is refused by the server already, and
// a tailnet caller is refused here.
func (s *Service) refuseCaller(req serve.Request) error {
	if req.Caller.Role == protocol.RoleWorker || req.Caller.Carrier == protocol.CarrierTailnet {
		return &protocol.Error{Code: protocol.CodeForbidden, Message: fmt.Sprintf("%q is for an operator on this node's own socket", req.Method),
			Hint: "run it on the machine that serves the page"}
	}
	return nil
}

func (s *Service) serveHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", pageCSP(r))
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	if strings.HasPrefix(r.URL.Path, FileRoute) {
		setFileHeaders(w, "") // every answer on a file URL, an early refusal included, carries the file policy
	}
	if r.TLS != nil {
		if pol := s.hostPolicy(); !pol.allows(r.Host, true) {
			refuseHost(w, pol, r)
			return
		}
	}
	mode, devices := s.tailnetGate(r)
	if mode == authz.TailnetRequire && !s.tailnetRequire(w, r, devices) {
		return
	}
	if strings.HasPrefix(r.URL.Path, MockupRoute) {
		s.serveMockup(w, r)
		return
	}
	if s.serveDevice(w, r) || s.serveLogin(w, r) || s.serveSignIn(w, r) || s.serveAppPair(w, r) || s.serveAppAsk(w, r) || s.serveAppPush(w, r) {
		return
	}
	if dev, handled := s.deviceSignIn(w, r); handled {
		if dev != "" {
			s.logRoute(r, "")
			s.serveWS(w, r, dev, "")
		}
		return
	}
	ok, set := s.signIn.Allow(r)
	human := ""
	if !ok {
		if l, admitted := s.tailnetHuman(r); admitted {
			human, ok = l, true
		}
	}
	if strings.HasPrefix(r.URL.Path, FileRoute) && (!ok || set != nil) {
		// a file URL never gets the sign-in page or a cookie, only the file policy
		s.logRoute(r, "refused")
		http.Error(w, "sign in to the page first", http.StatusUnauthorized)
		return
	}
	if !ok {
		s.logRoute(r, "refused")
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusUnauthorized)
		if a, found := loadAsset("signin.html"); found {
			_, _ = w.Write(a.body)
		}
		return
	}
	if set != nil {
		markSecure(set, r)
		http.SetCookie(w, set)
		q := r.URL.Query()
		q.Del(keyParam)
		target := r.URL.Path
		if !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") || strings.Contains(target, `\`) {
			target = "/"
		}
		if enc := q.Encode(); enc != "" {
			target += "?" + enc
		}
		s.logRoute(r, "signed in")
		h.Set("Cache-Control", "no-store")
		http.Redirect(w, r, target, http.StatusFound)
		return
	}
	s.logRoute(r, "")
	switch {
	case r.URL.Path == "/ws":
		s.serveWS(w, r, "", human)
	case strings.HasPrefix(r.URL.Path, FileRoute):
		s.serveFilePane(w, r)
	case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/asks/"):
		s.serveAsk(w, r)
	case strings.HasPrefix(r.URL.Path, themeRoute):
		s.serveThemes(w, r)
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	case r.URL.Path == "/":
		serveFile(w, r, "index.html")
	case r.URL.Path == "/static/manifest.webmanifest":
		s.serveManifest(w, r)
	case strings.HasPrefix(r.URL.Path, "/static/"):
		serveFile(w, r, strings.TrimPrefix(r.URL.Path, "/static/"))
	default:
		http.NotFound(w, r)
	}
}

func staticFS() fs.FS {
	if dir := os.Getenv(dirEnv); dir != "" {
		return os.DirFS(dir)
	}
	sub, err := fs.Sub(embedded, "static")
	if err != nil {
		return embedded
	}
	return sub
}

// serveManifest carries the key in start_url: the home-screen icon opens the link, which signs in, so an
// icon added from a cookie-signed page still works. Only a signed-in request reaches it; it is never cached.
func (s *Service) serveManifest(w http.ResponseWriter, r *http.Request) {
	b, err := fs.ReadFile(staticFS(), "manifest.webmanifest")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		http.Error(w, "manifest is not valid JSON", http.StatusInternalServerError)
		return
	}
	// Retired: the icon opens the sign-in screen, not a key link.
	if key, err := s.opts.Store.Get(KeySecret); err == nil && key != "" && !(r.TLS != nil && s.keyRetiredOnHTTPS()) && !s.keyRetired() {
		m["start_url"] = "/?" + keyParam + "=" + url.QueryEscape(key)
	}
	out, err := json.Marshal(m)
	if err != nil {
		http.Error(w, "manifest failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(out)
}

// human is the label of a device tailnetHuman admitted, or "".
func (s *Service) serveWS(w http.ResponseWriter, r *http.Request, device, human string) {
	if !sameOrigin(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	ownerVerified := device != "" || human != ""
	if s.pk != nil && !ownerVerified {
		ownerVerified, _ = s.pk.Allow(r)
	}
	ws, err := upgrade(w, r)
	if err != nil {
		return
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		ws.close(closeNormal)
		return
	}
	s.sockets[ws] = device
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()

	ctx, cancel := context.WithCancel(s.ctx)
	rel := newRelay(s, ws, ctx, ownerVerified, device, human)
	done := make(chan struct{})
	go ws.keepAlive(done)
	for {
		msg, err := ws.readText()
		if err != nil {
			break
		}
		rel.handle(msg)
	}
	close(done)
	cancel()
	ws.close(closeNormal)
	rel.closeAll()
	s.mu.Lock()
	delete(s.sockets, ws)
	s.mu.Unlock()
}

// sameOrigin is true when the request has an Origin whose host is the request's own.
func sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return false
	}
	u, err := url.Parse(o)
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

// logRoute names the route, never the query string, where the key travels, and never a file token.
func (s *Service) logRoute(r *http.Request, note string) {
	path := r.URL.Path
	if strings.HasPrefix(path, FileRoute) {
		path = FileRoute + "<redacted>" // the path holds a file token
	}
	e := telemetry.Entry{Time: time.Now(), Level: "info", Msg: "page " + r.Method + " " + path, Op: "page.http", Status: "ok", Trace: telemetry.NewTrace()}
	if note == "refused" {
		e.Level, e.Status, e.Error = "warn", "error", "not signed in"
	}
	_ = s.opts.Logger.Log(e)
}

func (s *Service) log(level, op string, err error) {
	telemetry.LogOp(s.opts.Logger, level, op, err)
}

// logMsg logs a line that carries text, such as the interfaces the page listens on.
func (s *Service) logMsg(level, op, msg string) {
	_ = s.opts.Logger.Log(telemetry.Entry{Time: time.Now(), Level: level, Msg: msg, Op: op, Status: "ok", Trace: telemetry.NewTrace()})
}

// logAction logs a page action under the trace the request carries to the node.
func (s *Service) logAction(method, node, trace string, err error) {
	op := "page." + method
	switch method {
	case "topic.new", "topic.done", "topic.reopen", "send", "slash", "answer", "stop", "cancel", "resume", "terminal", "attach", "clear",
		"services", "service.list", "service.submit", "service.put", "service.result", "service.cancel":
	case "start":
		op = "page.session.start"
	default:
		return
	}
	e := telemetry.Entry{Time: time.Now(), Level: "info", Msg: "page " + method + " " + node, Op: op, Status: "ok", Trace: trace}
	if err != nil {
		e.Level, e.Status, e.Error = "warn", "error", err.Error()
	}
	_ = s.opts.Logger.Log(e)
}

// logTerminalKey logs a take or release on a terminal stream under the stream's trace.
func (s *Service) logTerminalKey(kind, node, trace string) {
	_ = s.opts.Logger.Log(telemetry.Entry{Time: time.Now(), Level: "info", Msg: "page terminal " + kind + " " + node,
		Op: "page.terminal." + kind, Status: "ok", Trace: trace})
}
