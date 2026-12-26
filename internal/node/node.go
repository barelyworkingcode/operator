// Package node runs the one long-lived op of a host and finds it.
package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/proc"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

const (
	SocketFile = "op.sock"

	// ReadyFDEnv names the descriptor on which a starting node writes its ready line.
	ReadyFDEnv = "OP_NODE_READY_FD"

	// ReadySockEnv names the Unix socket on which a starting node writes its ready line where no
	// descriptor can be passed (Windows).
	ReadySockEnv = "OP_NODE_READY_SOCK"

	// ReadyEnvEnv is "1" when the starter sends its environment on the ready socket before it reads the ready line.
	ReadyEnvEnv = "OP_NODE_READY_ENV"

	dirName      = "node"
	infoFile     = "node.json"
	nodeLockFile = "node.lock"
	startLock    = "start.lock"
	errLogFile   = "err.log"
	dirMode      = 0o700
)

var (
	ErrSocketTooLong = errors.New("the node socket path is too long")
	ErrNotRunning    = errors.New("no node is running")
	ErrRunning       = errors.New("a node is already running")
)

// ErrServiceRestart ends Run after an upgrade or restart wrote the new build: the service manager starts it.
var ErrServiceRestart = errors.New("the node ended so its service starts the new build")

// StartError is a failure the starting node reported on its ready line.
type StartError struct{ Message, Hint string }

func (e *StartError) Error() string { return e.Message }

type Info struct {
	PID       int       `json:"pid"`
	Socket    string    `json:"socket"`
	StartedAt time.Time `json:"started_at"`
	OpVersion string    `json:"op_version"`
	Commit    string    `json:"commit"`
	Exe       string    `json:"exe,omitempty"`
}

type DownResult struct {
	PID             int `json:"pid"`
	SessionsStopped int `json:"sessions_stopped"`
}

type Service interface {
	Register(srv *serve.Server)
	Close(ctx context.Context) error
}

// SessionCounter is an optional Service method: how many sessions Close ended.
type SessionCounter interface{ SessionsStopped() int }

type Options struct {
	StateDir string
	Logger   telemetry.Logger
	Authz    *authz.Manager // nil keeps the manager serve.New makes; set with Owner
	Owner    *owner.Store
	Services []Service
	Slots    SlotSource
	// Self is the staged build of a node that pulls from a chief; nil when the node has none.
	Self *SelfUpgrade
	// Jobs takes the node's own repeating work, the watchdog. Nil runs no watchdog.
	Jobs Jobs

	// Service is set when a service manager runs this node and restarts it after Run returns ErrServiceRestart.
	Service bool

	// EndWithSession, when above zero, ends the node as node.down does once a session has run and none
	// has been live for that long. EndLaunchWindow (default two minutes) is how long it waits for a first.
	EndWithSession  time.Duration
	EndLaunchWindow time.Duration
}

func dirPath(stateDir string) string { return filepath.Join(stateDir, dirName) }

// SocketPath errors wrap ErrSocketTooLong and name the path, its length and the limit.
func SocketPath(stateDir string) (string, error) {
	p := filepath.Join(dirPath(stateDir), SocketFile)
	if len(p) > MaxSocketPath {
		return "", fmt.Errorf("%w: %s is %d bytes and the limit is %d", ErrSocketTooLong, p, len(p), MaxSocketPath)
	}
	return p, nil
}

func ReadInfo(stateDir string) (Info, error) {
	var info Info
	err := readRecord(stateDir, infoFile, "node", &info)
	return info, err
}

// LeftOver reads the node.json a node left behind and its mtime, which the watchdog moves every probeEvery while the node lives.
func LeftOver(stateDir string) (Info, time.Time, error) {
	info, err := ReadInfo(stateDir)
	if err != nil {
		return info, time.Time{}, err
	}
	fi, err := os.Stat(filepath.Join(dirPath(stateDir), infoFile))
	if err != nil {
		return info, time.Time{}, err
	}
	return info, fi.ModTime(), nil
}

// readRecord reads one JSON file of the node's folder into v; what names it in the error.
func readRecord(stateDir, file, what string, v any) error {
	b, err := os.ReadFile(filepath.Join(dirPath(stateDir), file))
	if err != nil {
		return fmt.Errorf("read the %s record: %w", what, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("decode the %s record: %w", what, err)
	}
	return nil
}

// Dial errors wrap ErrNotRunning when no node answers.
func Dial(ctx context.Context, stateDir string) (*net.UnixConn, error) {
	if err := platformCheck(); err != nil {
		return nil, err
	}
	sock, err := SocketPath(stateDir)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", sock)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, wsaeconnrefused) {
			return nil, fmt.Errorf("%w: nothing listens on %s", ErrNotRunning, sock)
		}
		return nil, fmt.Errorf("dial the node socket %s: %w", sock, err)
	}
	return c.(*net.UnixConn), nil
}

// wsaeconnrefused is what Windows answers for a socket file no node listens on.
const wsaeconnrefused = syscall.Errno(10061)

type readyLine struct {
	Started bool   `json:"started"`
	PID     int    `json:"pid"`
	Error   string `json:"error"`
	Hint    string `json:"hint"`
}

// Ensure returns a running node's Info, starting a detached node when none answers.
// Starters queue on start.lock, so two calls at once start one node.
func Ensure(ctx context.Context, stateDir, self string) (info Info, started bool, err error) {
	if err := platformCheck(); err != nil {
		return Info{}, false, err
	}
	if _, err := SocketPath(stateDir); err != nil {
		return Info{}, false, err
	}
	if self == "" {
		return Info{}, false, errors.New("cannot find the running op to start the node")
	}
	dir := dirPath(stateDir)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return Info{}, false, fmt.Errorf("create %s: %w", dir, err)
	}
	if info, ok := running(ctx, stateDir); ok {
		return info, false, nil
	}

	lock, err := lockFile(ctx, filepath.Join(dir, startLock), true)
	if err != nil {
		return Info{}, false, fmt.Errorf("wait for other node starters: %w", err)
	}
	defer lock.Close()
	if info, ok := running(ctx, stateDir); ok {
		return info, false, nil
	}

	if info, handled, err := startByService(ctx, stateDir); handled {
		return info, err == nil, err
	}

	line, _, err := startDetached(ctx, stateDir, self)
	if err == nil && line.Error == "" && !line.Started {
		// A node that is shutting down has removed its record but holds node.lock until its
		// sessions have ended. Wait for it, then start the new node.
		if info, ok := running(ctx, stateDir); ok {
			return info, false, nil
		}
		if _, rerr := ReadInfo(stateDir); rerr != nil {
			lockPath := filepath.Join(dir, nodeLockFile)
			held, werr := lockFile(ctx, lockPath, true)
			if werr != nil {
				return Info{}, false, fmt.Errorf("wait for the old node to exit: %w", werr)
			}
			held.Close()
			line, _, err = startDetached(ctx, stateDir, self)
		}
	}
	if err != nil {
		return Info{}, false, err
	}
	if line.Error != "" {
		return Info{}, false, &StartError{Message: line.Error, Hint: line.Hint}
	}
	info, err = ReadInfo(stateDir)
	if err != nil {
		return Info{}, false, err
	}
	return info, line.Started, nil
}

// running dials the node and reads its record. A node still writing its record counts as not yet running.
func running(ctx context.Context, stateDir string) (Info, bool) {
	c, err := Dial(ctx, stateDir)
	if err != nil {
		return Info{}, false
	}
	c.Close()
	info, err := ReadInfo(stateDir)
	return info, err == nil
}

// Suspender is a service that holds an identity another node must take over: the mesh service,
// which releases its tailnet identity and retakes it.
type Suspender interface {
	Suspend(ctx context.Context) error
	Resume(ctx context.Context) error
}

// Quiescer is a service that holds a call open for the length of some work, such as a scheduled run. Quiesce ends that
// work while the node still answers, so shutdown and handover need not wait on the call.
type Quiescer interface {
	Quiesce(ctx context.Context)
}

// quiesceWait is how long the services have to quiesce.
const quiesceWait = 10 * time.Second

func quiesce(ctx context.Context, services []Service) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), quiesceWait)
	defer cancel()
	for _, s := range services {
		if q, ok := s.(Quiescer); ok {
			q.Quiesce(ctx)
		}
	}
}

// ReasonCloser is a service that ends its sessions with a reason of the caller's choice.
type ReasonCloser interface {
	CloseFor(ctx context.Context, reason string) error
}

// Reopener is a ReasonCloser that can accept work again, for a node that keeps serving after a failed upgrade.
type Reopener interface{ Reopen() }

// Run serves the listener until ctx ends, SIGTERM, SIGINT or node.down. A swap hands the
// node to a new binary: Run releases the listener and the services' identity, and either returns
// when the new node answers or, when it does not, takes everything back and keeps serving.
func Run(ctx context.Context, ln net.Listener, opts Options) error {
	ctx, stopSignals := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
	defer stopSignals()

	limitMemory()

	r := &nodeRun{
		opts:           opts,
		srv:            serve.New(opts.Logger, protocol.Caller{Carrier: "pipe", Role: "operator"}),
		downRequested:  make(chan struct{}),
		servicesClosed: make(chan struct{}),
		conns:          map[net.Conn]struct{}{},
	}
	if opts.Authz != nil && opts.Owner != nil {
		r.srv.SetAuthz(opts.Authz, opts.Owner)
	}
	if os.Getenv("OP_CONTAINER") == "1" {
		r.srv.SetContainer(os.Getenv("OP_HOST_KEY_SHA256"))
	}
	r.up = newUpgrader(opts)
	if opts.Self != nil {
		opts.Self.bind(r.up)
	}
	r.registerHandlers()

	serveCtx, cancelServe := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelServe()
	r.serveCtx = serveCtx
	r.watchEnd()
	if opts.Jobs != nil {
		go startWatchdog(serveCtx, r.srv, opts.StateDir, opts.Logger, opts.Jobs)
	}
	go resumeAfterHandover(serveCtx, opts)
	startWatchers(serveCtx, opts)

	r.stopAccept = r.accept(ln)
	ln, handedOver, closeErr := r.serveUntilReleased(ctx, ln)
	if handedOver {
		return closeErr
	}
	return r.shutDown(ctx, ln, closeErr)
}

// nodeRun is the state one Run shares among the handlers, the accept loops and the shutdown.
type nodeRun struct {
	opts           Options
	srv            *serve.Server
	up             *upgrader
	serveCtx       context.Context
	downRequested  chan struct{}
	servicesClosed chan struct{}
	downOnce       sync.Once
	stopped        int
	stopAccept     func() // ends the accept loop of the listener now served

	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	closing bool
	wg      sync.WaitGroup
}

func (r *nodeRun) registerHandlers() {
	srv, opts, up := r.srv, r.opts, r.up
	srv.Handle("probe", serve.Probe)
	srv.Handle("ping", func(context.Context, serve.Request) (any, error) { return struct{}{}, nil })
	srv.Handle("node.down", func(hctx context.Context, _ serve.Request) (any, error) {
		r.downOnce.Do(func() { close(r.downRequested) })
		select {
		case <-r.servicesClosed:
		case <-hctx.Done():
		}
		return DownResult{PID: os.Getpid(), SessionsStopped: r.stopped}, nil
	})
	srv.Handle("node.set", nodeSetHandler(opts.StateDir))
	srv.HandleBytes("node.restart", up.restart)
	srv.HandleBytes("shell", shellHandler(opts.Logger, srv.Container))
	srv.HandleBytes("file.read", fileReadHandler(opts.Logger))
	srv.HandleBytes("file.write", fileWriteHandler(opts.Logger))
	wg := workerGit{container: srv.Container, work: workerWork}
	srv.Handle("worker.clone", wg.clone)
	srv.Handle("worker.status", wg.status)
	srv.HandleStream("worker.archive", wg.archive)
	srv.Handle("node.upgrade_status", up.status)
	for _, s := range opts.Services {
		s.Register(srv)
	}
	srv.Handle("node.stats", statsHandler(srv, time.Now(), opts.StateDir, opts.Self, opts.Slots, opts.Logger))
	r.registerAuthzHandlers()
}

func (r *nodeRun) registerAuthzHandlers() {
	srv := r.srv
	srv.Handle("refusals", func(context.Context, serve.Request) (any, error) {
		return struct {
			Refusals []authz.Entry `json:"refusals"`
		}{srv.Authz().Refusals()}, nil
	})
	srv.Handle("asks", func(context.Context, serve.Request) (any, error) {
		return struct {
			Asks         []owner.Ask               `json:"asks"`
			ReleaseGrant *owner.ReleaseGrantStatus `json:"release_grant,omitempty"`
		}{srv.Owner().Asks(), srv.Owner().ReleaseGrantStatus()}, nil
	})
	// owner.allow runs nothing: it is the question a CLI verb asks before it acts, so the ask holds the call.
	srv.Handle("owner.allow", func(_ context.Context, req serve.Request) (any, error) {
		var p struct{ Command string }
		if json.Unmarshal(req.Params, &p) != nil || strings.TrimSpace(p.Command) == "" || len(p.Command) > 200 {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `owner.allow params are {"command": "<the op command line, at most 200 characters>"}`}
		}
		return struct{}{}, nil
	})
	srv.Handle("approve", func(_ context.Context, req serve.Request) (any, error) {
		var p struct{ ID, Kind string }
		if json.Unmarshal(req.Params, &p) != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `approve params are {"id":"a-…","kind":"yes"|"no"} or {"kind":"revoke"}`, Hint: "run: op owner approve"}
		}
		door := "cli"
		if req.Caller.Channel == protocol.ChannelPage {
			door = "page"
		}
		if p.Kind == owner.AskRevoke && p.ID == "" {
			if req.Caller.Remote() {
				return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "a release grant is revoked only at this node's console", Hint: "run: op owner approve --release-grant --no"}
			}
			revoked, err := srv.Owner().RevokeReleaseGrant(door)
			if err != nil {
				return nil, err
			}
			return map[string]any{"id": "", "answer": owner.AskRevoke, "revoked": revoked}, nil
		}
		if p.ID == "" || (p.Kind != owner.AskYes && p.Kind != owner.AskNo) {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `approve params are {"id":"a-…","kind":"yes"|"no"}`, Hint: "run: op owner approve"}
		}
		if err := srv.Owner().AnswerAsk(p.ID, p.Kind == owner.AskYes, door); err != nil {
			return nil, err
		}
		return map[string]string{"id": p.ID, "answer": p.Kind}, nil
	})
}

// accept serves ln's connections until the returned stop is called.
func (r *nodeRun) accept(ln net.Listener) (stop func()) {
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			r.mu.Lock()
			if r.closing {
				r.mu.Unlock()
				c.Close()
				continue
			}
			r.conns[c] = struct{}{}
			r.wg.Add(1)
			r.mu.Unlock()
			go r.serveOne(c)
		}
	}()
	return func() {
		if d, ok := ln.(interface{ SetDeadline(time.Time) error }); ok {
			_ = d.SetDeadline(time.Now())
		}
		<-acceptDone
	}
}

func (r *nodeRun) serveOne(c net.Conn) {
	defer r.wg.Done()
	_ = r.srv.Serve(r.serveCtx, c, c)
	c.Close()
	r.mu.Lock()
	delete(r.conns, c)
	r.mu.Unlock()
}

// endConns ends every open connection after it has answered what it has read.
func (r *nodeRun) endConns() {
	r.mu.Lock()
	r.closing = true
	for c := range r.conns {
		if uc, ok := c.(interface{ CloseRead() error }); ok {
			_ = uc.CloseRead()
		}
	}
	r.mu.Unlock()
	r.wg.Wait()
}

func (r *nodeRun) reopenConns() {
	r.mu.Lock()
	r.closing = false
	r.mu.Unlock()
}

// serveUntilReleased waits for ctx, node.down or a swap. It returns the listener
// still held (nil when a failed handover lost it), and handedOver when the new node owns the
// socket and the identity, in which case the services are already closed.
func (r *nodeRun) serveUntilReleased(ctx context.Context, ln net.Listener) (net.Listener, bool, error) {
	var closeErr error
	for {
		select {
		case <-ctx.Done():
			return ln, false, closeErr
		case <-r.downRequested:
			return ln, false, closeErr
		case sw := <-r.up.swaps:
			r.stopAccept()
			newLn, err := r.up.handover(ctx, sw, ln, r.endConns, r.reopenConns)
			switch {
			case err != nil:
				// The old node cannot serve again and the new one does not run: stop, so the exit shows it.
				return nil, false, errors.Join(closeErr, err)
			case newLn == nil:
				// The new node answers, and owns the socket and the identity now.
				closeErr = errors.Join(closeErr, closeServicesByDeadline(ctx, r.opts.Services, closeServicesLimit, r.opts.Logger, r.up.exit))
				if r.up.service {
					closeErr = errors.Join(closeErr, ErrServiceRestart)
				}
				return nil, true, closeErr
			}
			ln = newLn
			r.stopAccept = r.accept(ln)
		}
	}
}

// shutDown removes the node's files, closes the services, then the connections and the listener.
func (r *nodeRun) shutDown(ctx context.Context, ln net.Listener, closeErr error) error {
	quiesce(ctx, r.opts.Services)
	if ln != nil {
		r.stopAccept()
		if sock, err := SocketPath(r.opts.StateDir); err == nil {
			_ = os.Remove(sock)
		}
		_ = os.Remove(filepath.Join(dirPath(r.opts.StateDir), infoFile))
	}
	closeErr = errors.Join(closeErr, closeServices(ctx, r.opts.Services, &r.stopped))
	close(r.servicesClosed)

	r.endConns()
	if ln != nil {
		if err := ln.Close(); err != nil {
			closeErr = errors.Join(closeErr, err)
		}
	}
	return closeErr
}

// closeServices closes each service in order and adds up the sessions each ended.
func closeServices(ctx context.Context, services []Service, stopped *int) error {
	var err error
	for _, s := range services {
		if cerr := s.Close(context.WithoutCancel(ctx)); cerr != nil {
			err = errors.Join(err, cerr)
		}
		if n, ok := s.(SessionCounter); ok && stopped != nil {
			*stopped += n.SessionsStopped()
		}
	}
	return err
}

// closeServicesByDeadline closes the services one at a time; one still closing after limit is logged by
// type and the process exits, so a hung service cannot leave the old node beside the new one.
func closeServicesByDeadline(ctx context.Context, services []Service, limit time.Duration, logger telemetry.Logger, exit func(int)) error {
	var at atomic.Int32
	done := make(chan error, 1)
	go func() {
		var err error
		for i, s := range services {
			at.Store(int32(i))
			err = errors.Join(err, closeServices(ctx, []Service{s}, nil))
		}
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		logNode(logger, "node.upgrade", "error", fmt.Sprintf("service %T did not close within %s; this node exits", services[at.Load()], limit), nil)
		exit(1)
		return nil
	}
}

// Down asks the node to stop and returns after its node.lock is free and
// the node process has exited. ErrNotRunning when none runs.
func Down(ctx context.Context, stateDir, trace, session, token, credential string) (DownResult, error) {
	var res DownResult
	err := withHello(ctx, stateDir, trace, protocol.Hello{Session: session, Token: token, Credential: credential}, func(w *protocol.Writer, r *protocol.Reader, _ json.RawMessage) error {
		raw, err := exchange(w, r, "2", "node.down", trace, struct{}{})
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return fmt.Errorf("decode the node.down result: %w", err)
		}
		return nil
	})
	if err != nil {
		return DownResult{}, err
	}

	lock, err := lockFile(ctx, filepath.Join(dirPath(stateDir), nodeLockFile), true)
	if err != nil {
		return DownResult{}, fmt.Errorf("wait for the node to exit: %w", err)
	}
	lock.Close()
	// The lock is released a moment before the process ends.
	if err := waitProcessGone(ctx, res.PID); err != nil {
		return DownResult{}, err
	}
	return res, nil
}

func withHello(ctx context.Context, stateDir, trace string, hello protocol.Hello, fn func(*protocol.Writer, *protocol.Reader, json.RawMessage) error) error {
	conn, err := Dial(ctx, stateDir)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	ours, err := protocol.Current()
	if err != nil {
		return err
	}
	hello.Version, hello.OpVersion, hello.Commit = ours, buildinfo.Version, buildinfo.Commit
	w, r := protocol.NewWriter(conn), protocol.NewReader(conn)
	raw, err := exchange(w, r, "1", "hello", trace, hello)
	if err != nil {
		return err
	}
	if fn == nil {
		return nil
	}
	return fn(w, r, raw)
}

const processExitWait = 30 * time.Second

// watchExit closes the returned channel once proc.Gone(pid) is true, or stops when ctx ends.
func watchExit(ctx context.Context, pid int, interval time.Duration) <-chan struct{} {
	exited := make(chan struct{})
	if proc.Gone(pid) {
		close(exited)
		return exited
	}
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if proc.Gone(pid) {
					close(exited)
					return
				}
			}
		}
	}()
	return exited
}

// waitProcessGone polls until pid no longer exists, for at most processExitWait.
func waitProcessGone(ctx context.Context, pid int) error {
	if pid <= 0 {
		return nil
	}
	wctx, cancel := context.WithTimeout(ctx, processExitWait)
	defer cancel()
	select {
	case <-watchExit(wctx, pid, 5*time.Millisecond):
		return nil
	case <-wctx.Done():
		if ctx.Err() != nil {
			return fmt.Errorf("wait for node process %d to exit: %w", pid, ctx.Err())
		}
		return fmt.Errorf("node process %d still running %s after it released node.lock", pid, processExitWait)
	}
}

func exchange(w *protocol.Writer, r *protocol.Reader, id, method, trace string, params any) (json.RawMessage, error) {
	b, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("encode %s params: %w", method, err)
	}
	if err := w.Write(protocol.Frame{ID: id, Type: protocol.TypeRequest, Method: method, Trace: trace, Params: b}); err != nil {
		return nil, fmt.Errorf("send %s: %w", method, err)
	}
	for {
		f, err := r.Next()
		var fe *protocol.FrameError
		switch {
		case errors.As(err, &fe):
			continue
		case err != nil:
			return nil, fmt.Errorf("the node connection ended before it answered %s: %w", method, err)
		}
		if f.ID != id {
			continue
		}
		switch f.Type {
		case protocol.TypeResponse:
			return f.Result, nil
		case protocol.TypeError:
			if f.Error == nil {
				return nil, fmt.Errorf("the node answered %s with an error frame that has no error", method)
			}
			return nil, f.Error
		}
	}
}

// NotRunning is the error of a command that needs the node when none answers. It starts nothing.
func NotRunning(stateDir string) *StartError {
	hint := "run: systemctl --user start op-node"
	switch runtime.GOOS {
	case "darwin":
		hint = fmt.Sprintf("run: launchctl kickstart gui/%d/op.node", os.Getuid())
	case "windows":
		hint = "run: Start-ScheduledTask op-node"
	}
	return &StartError{Message: "no node is running for " + stateDir, Hint: hint + ", or op node up for a node with no service"}
}
