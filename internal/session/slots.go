package session

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/testllm"
)

// Credentials gives the values of the named slot secrets; a name nobody stores is left out.
type Credentials func(ctx context.Context, names []string) ([]chiefpin.Secret, error)

// PutCredential sends a refreshed credential to the node that holds the store.
type PutCredential func(ctx context.Context, name, value string) error

// WithCredentials wraps r so a session on a container node, or a host node that takes its configuration
// from a chief, gets the credentials its adapter declares as slots.
func WithCredentials(r Runner, creds Credentials, put PutCredential, fromChief func() bool, logger telemetry.Logger) Runner {
	return &slotRunner{runner: r, creds: creds, put: put, fromChief: fromChief, logger: logger, files: map[string]*heldFile{}}
}

type slotRunner struct {
	runner    Runner
	creds     Credentials
	put       PutCredential
	fromChief func() bool
	logger    telemetry.Logger

	mu    sync.Mutex
	files map[string]*heldFile // delivered file paths
}

func (r *slotRunner) Start(ctx context.Context, rec *Record, a adapter.Adapter, resume bool, secrets []Secret) (Running, error) {
	secrets, paths, err := r.deliver(ctx, rec, a, secrets)
	if err != nil {
		return nil, err
	}
	run, err := r.runner.Start(ctx, rec, a, resume, secrets)
	if err != nil {
		r.release(paths)
		return nil, err
	}
	end := r.cleanup(paths)
	go func() { <-run.Done(); end() }()
	return wrapRunning(run, end), nil
}

func (r *slotRunner) StartTerminal(ctx context.Context, rec *Record, a adapter.Adapter, spec TerminalSpec, secrets []Secret) (Terminal, error) {
	secrets, paths, err := r.deliver(ctx, rec, a, secrets)
	if err != nil {
		return nil, err
	}
	t, err := r.runner.StartTerminal(ctx, rec, a, spec, secrets)
	if err != nil {
		r.release(paths)
		return nil, err
	}
	end := r.cleanup(paths)
	go func() { <-t.Done(); end() }()
	return &slotTerminal{Terminal: t, end: end}, nil
}

// The wrappers are used by pointer: callers compare a Running with ==.
// slotRunning removes the session's files once Stop has ended the harness, before the caller sees Stop return.
type slotRunning struct {
	Running
	end func()
}

func (s slotRunning) Stop(ctx context.Context, reason string) error {
	err := s.Running.Stop(ctx, reason)
	s.end()
	return err
}

func (s slotRunning) Release(ctx context.Context) error {
	err := s.Running.Release(ctx)
	s.end()
	return err
}

type slotTerminal struct {
	Terminal
	end func()
}

func (s slotTerminal) Stop(ctx context.Context, reason string) error {
	err := s.Terminal.Stop(ctx, reason)
	s.end()
	return err
}

func (s slotTerminal) Release(ctx context.Context) error {
	err := s.Terminal.Release(ctx)
	s.end()
	return err
}

func (s slotTerminal) Finish(ctx context.Context, reason string) error {
	err := s.Terminal.Finish(ctx, reason)
	s.end()
	return err
}

// deliver adds the env slots to secrets and writes the file slots. It returns the paths it holds.
func (r *slotRunner) deliver(ctx context.Context, rec *Record, a adapter.Adapter, secrets []Secret) ([]Secret, []string, error) {
	cred, ok := a.(adapter.Credentialed)
	if !ok || r.creds == nil {
		return secrets, nil, nil
	}
	container := os.Getenv("OP_CONTAINER") == "1"
	if !container && (r.fromChief == nil || !r.fromChief()) {
		return secrets, nil, nil
	}
	env := os.Environ()
	meta := rec.Meta()
	// A session on the local model holds no secret, as launchOf has it.
	if !isTerminalSession(rec) && testllm.FromEnv(env) != nil && adapter.UsesLocalModel(meta.Adapter) {
		return secrets, nil, nil
	}
	var want []adapter.Slot
	for _, s := range cred.Slots() {
		if !container && (s.Form != adapter.SlotFile || !s.Refreshable) {
			continue
		}
		if !boundSlot(s, secrets) {
			want = append(want, s)
		}
	}
	if len(want) == 0 {
		return secrets, nil, nil
	}
	names := make([]string, len(want))
	for i, s := range want {
		names[i] = s.Name
	}
	got, err := r.creds(ctx, names)
	if err != nil {
		r.log(rec, "session.start", "warn", fmt.Sprintf("credentials for %s are not fetched: %v", meta.Name, err))
	}
	out := slices.Clone(secrets)
	var paths []string
	for _, s := range want {
		i := slices.IndexFunc(got, func(g chiefpin.Secret) bool { return g.Name == s.Name })
		if i < 0 {
			if err == nil {
				r.log(rec, "session.start", "info", fmt.Sprintf("the chief stores no %s, so %s starts without it", s.Name, meta.Name))
			}
			continue
		}
		switch s.Form {
		case adapter.SlotEnv:
			out = append(out, Secret{Name: s.Name, Deliver: DeliverEnv, Env: s.Env, Value: got[i].Value})
			r.log(rec, "session.secret", "info", fmt.Sprintf("gave %s to %s in %s", s.Name, meta.Name, s.Env))
		case adapter.SlotFile:
			path, werr := r.writeFile(cred.Home(env), s, got[i].Value)
			if werr != nil {
				r.release(paths)
				return nil, nil, werr
			}
			paths = append(paths, path)
			r.log(rec, "session.secret", "info", fmt.Sprintf("gave %s to %s in %s", s.Name, meta.Name, s.Path))
		}
	}
	return out, paths, nil
}

// boundSlot is true when an env binding already delivers an env slot: the same secret name or variable.
// File slots are never satisfied by an env binding.
func boundSlot(s adapter.Slot, secrets []Secret) bool {
	if s.Form != adapter.SlotEnv {
		return false
	}
	return slices.ContainsFunc(secrets, func(b Secret) bool {
		return b.Name == s.Name || b.Env == s.Env
	})
}

// watchEvery is how often a refreshable file is checked while a session holds it.
const watchEvery = 5 * time.Second

// heldFile is a delivered file and the sessions that hold it. A refreshable one is watched.
type heldFile struct {
	slot  adapter.Slot
	n     int
	stop  chan struct{} // closed when the last session lets go
	ended chan struct{} // closed when the watcher has returned

	mu     sync.Mutex
	last   [sha256.Size]byte // the content last sent, or delivered
	failed [sha256.Size]byte // the content whose send failed; it is tried again at exit
	hasBad bool
}

// writeFile writes the slot's file unless a live session already holds it, and counts this session.
func (r *slotRunner) writeFile(home string, s adapter.Slot, value string) (string, error) {
	if !filepath.IsLocal(s.Path) {
		return "", fmt.Errorf("slot %s: path %s is not inside the harness home", s.Name, s.Path)
	}
	path := filepath.Join(home, s.Path)
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.files[path]
	if h == nil {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return "", fmt.Errorf("write credential %s: %w", s.Name, err)
		}
		if err := atomicfile.Write(path, []byte(value), s.Mode); err != nil {
			return "", fmt.Errorf("write credential %s: %w", s.Name, err)
		}
		h = &heldFile{slot: s, stop: make(chan struct{}), ended: make(chan struct{}), last: sha256.Sum256([]byte(value))}
		r.files[path] = h
		if s.Refreshable && r.put != nil {
			go r.watch(path, h)
		} else {
			close(h.ended)
		}
	}
	h.n++
	return path, nil
}

// cleanup is a function that releases paths once, however many ends call it.
func (r *slotRunner) cleanup(paths []string) func() {
	var once sync.Once
	return func() { once.Do(func() { r.release(paths) }) }
}

// release drops one session's hold on each path. The last one stops the watcher, reads the file, sends a
// change the watcher had not yet seen, and then removes the file. The file is gone before release returns.
func (r *slotRunner) release(paths []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range paths {
		h := r.files[p]
		if h == nil {
			continue
		}
		if h.n--; h.n > 0 {
			continue
		}
		close(h.stop)
		<-h.ended
		if h.slot.Refreshable && r.put != nil {
			if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
				r.send(h, data, true)
			}
		}
		_ = os.Remove(p)
		delete(r.files, p)
	}
}

// watch checks the file every watchEvery while a session holds it.
func (r *slotRunner) watch(path string, h *heldFile) {
	defer close(h.ended)
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-t.C:
			if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
				r.send(h, data, false)
			}
		}
	}
}

// send puts data to the store holder when it differs from the last value sent or delivered. A failed send is
// one warn line and is tried again at the next change, or at exit when force is set.
func (r *slotRunner) send(h *heldFile, data []byte, force bool) {
	sum := sha256.Sum256(data)
	h.mu.Lock()
	defer h.mu.Unlock()
	if sum == h.last || (h.hasBad && sum == h.failed && !force) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.put(ctx, h.slot.Name, string(data)); err != nil {
		h.failed, h.hasBad = sum, true
		r.logNode("warn", fmt.Sprintf("the refreshed credential %s is not sent to the chief: %v", h.slot.Name, err))
		return
	}
	h.last, h.hasBad = sum, false
	r.logNode("info", fmt.Sprintf("sent the refreshed credential %s to the chief", h.slot.Name))
}

func (r *slotRunner) logNode(level, msg string) {
	if r.logger != nil {
		_ = r.logger.Log(telemetry.Entry{Time: time.Now(), Level: level, Op: "credential.put", Msg: msg, Trace: telemetry.NewTrace()})
	}
}

func (r *slotRunner) log(rec *Record, op, level, msg string) {
	if r.logger == nil {
		return
	}
	_ = r.logger.Log(telemetry.Entry{Time: time.Now(), Level: level, Op: op, Session: rec.Meta().Name, Msg: msg, Trace: telemetry.NewTrace()})
}

// harnessRunning is the optional interfaces a harness process answers to; a wrapper that hid them would
// make slash commands, the model probe and the cold timer see no harness.
type harnessRunning interface {
	Running
	rester
	commander
	modelProber
	sider
}

// slotProc is slotRunning over a harness process: it passes those interfaces on.
type slotProc struct {
	slotRunning
	h harnessRunning
}

func (s slotProc) Rested()                                             { s.h.Rested() }
func (s slotProc) FirstOutput() <-chan string                          { return s.h.FirstOutput() }
func (s slotProc) side(ctx context.Context, m Message) (string, error) { return s.h.side(ctx, m) }
func (s slotProc) Command(ctx context.Context, text, trace string) (Receipt, error) {
	return s.h.Command(ctx, text, trace)
}

func wrapRunning(run Running, end func()) Running {
	w := slotRunning{Running: run, end: end}
	if h, ok := run.(harnessRunning); ok {
		return &slotProc{slotRunning: w, h: h}
	}
	return &w
}
