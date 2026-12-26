package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

type entry struct {
	rec *Record
	run Running // nil for a folder a previous node left, or one that was first seen after start

	secrets       []Secret // held in memory only, for the life of the session; nothing writes them
	configSecrets []Secret // separate from resume fallback secrets; retained across terminal switches

	switching Terminal // the terminal toHeadless is moving back to headless; m.mu is released for part of it
	killing   bool     // kill has the session: every other request for the name answers not_found

	termCursor int    // the last step of the tool's own log when the terminal started; see copyTerminalLog
	termConv   string // the conversation termCursor was read from
}

// Manager holds the sessions of one node, by name.
type Manager struct {
	workerStarter     WorkerStarter
	ready             func() error // nil: always ready; a pinned node that has no copy of its chief's config is not
	topicReaper       TopicContainerReaper
	peerWorkerCleaner func(host string)

	root   string
	runner Runner
	logger telemetry.Logger

	namesMu sync.Mutex
	names   NameSource
	chiefs  ChiefFinder // guarded by namesMu

	seq     *Sequencer
	feed    *changeFeed
	seqLoad sync.Mutex // one load of the counter at a time

	logPath string
	tap     *telemetry.Tap

	mu      sync.Mutex
	entries map[string]*entry
	records []*Record // every record this node run has loaded or made, in order; none leaves
	closing bool
	stopped int

	reapTTL time.Duration // how long a pending_reap entry lives after the close; OP_TOPIC_REAP_TTL

	noLiveStop chan struct{}     // closed by Close, which ends the OnNoLiveSessions watcher
	wake       func(name string) // asks the node's scheduler to run a job now; guarded by mu

	startedLive atomic.Bool // a session started that the no-live watcher has not yet counted

	notices    noticeState // the notice scheduler's memory
	asyncWaits asyncWaits  // the armed op wait --async watches
	goalsMu    sync.Mutex  // guards <stateDir>/goals.json; never nested inside m.mu

	holdMu      sync.Mutex                                                      // guards held; taken alone, so it nests inside m.mu and nothing nests inside it
	pairs       *authz.Manager                                                  // set by Register; the sweep after a kill uses it
	onRateLimit func(adapterName string, rls []adapter.RateLimit, at time.Time) // set once before Register
	store       secret.Store                                                    // the node's own secret store; set once before Register, for project.start
	held        []Secret                                                        // the node's held set (D2): in memory only, replaced by a delivery from a caller off the tailnet
	status      statusListener
	summary     summarizer
}

// NewManager's root is <stateDir>/sessions.
func NewManager(root string, r Runner, logger telemetry.Logger) *Manager {
	return &Manager{root: root, runner: r, logger: logger, seq: newSequencer(), feed: newChangeFeed(), entries: map[string]*entry{}, reapTTL: reapTTLFromEnv()}
}

// Logs gives the manager the node's log file and the tap that wakes a follower of it. It is
// called once, before Register.
func (m *Manager) Logs(path string, tap *telemetry.Tap) { m.logPath, m.tap = path, tap }

// SetSecretStore gives project.start the node's own store. It is called once, before Register.
func (m *Manager) SetSecretStore(s secret.Store) { m.store = s }

// rateLimitHook is what a record calls with the rate-limit windows one line of harness output reports.
type rateLimitHook struct {
	fn func(adapterName string, rls []adapter.RateLimit, at time.Time)
}

// coldClearHook is what a record's harness calls when its cold clear is due and it clears by restart.
type coldClearHook struct{ fn func(rec *Record) }

// OnRateLimit sets what takes the rate-limit windows the harnesses report. It is called once, before Register.
func (m *Manager) OnRateLimit(f func(adapterName string, rls []adapter.RateLimit, at time.Time)) {
	m.onRateLimit = f
}

// add makes rec the entry for its name. The caller holds m.mu.
func (m *Manager) add(rec *Record, run Running) *entry {
	rec.setFeed(m.feed)
	if m.onRateLimit != nil {
		rec.rateLimit.Store(&rateLimitHook{m.onRateLimit})
	}
	rec.coldClear.Store(&coldClearHook{func(r *Record) {
		_, _ = m.clearByRestart(context.Background(), r.Name(), telemetry.NewTrace(), true)
	}})
	if run != nil {
		m.startedLive.Store(true)
	}
	m.feed.publish(rec.Name(), changeStatus)
	e := &entry{rec: rec, run: run}
	m.entries[rec.Name()] = e
	m.records = append(m.records, rec)
	return e
}

func notFound(name string) *protocol.Error {
	return &protocol.Error{
		Code: protocol.CodeNotFound, Message: fmt.Sprintf("no session %q", name), Hint: "run: op ps",
	}
}

// Lookup's error is a *protocol.Error not_found. Running is nil once the session has ended.
func (m *Manager) Lookup(name string) (*Record, Running, error) {
	if ValidName(name) != nil {
		return nil, nil, notFound(name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.entry(name)
	if err != nil {
		return nil, nil, err
	}
	if e.run != nil {
		select {
		case <-e.run.Done():
			return e.rec, nil, nil
		default:
		}
	}
	return e.rec, e.run, nil
}

// entry loads a folder from disk when this node run has not seen it, with the recovery that
// Recover gives each folder at start. The caller holds m.mu.
func (m *Manager) entry(name string) (*entry, error) {
	if e, ok := m.entries[name]; ok {
		if e.killing {
			return nil, notFound(name)
		}
		return e, nil
	}
	rec, err := m.recoverFolder(context.Background(), name, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, notFound(name)
		}
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "fix the folder " + filepath.Join(m.root, name)}
	}
	if rec.Name() != name {
		// A copied folder keeps its source's name in meta; it must not displace the live entry.
		rec.setFeed(m.feed)
		m.feed.publish(name, changeStatus)
		e := &entry{rec: rec}
		m.entries[name] = e
		m.records = append(m.records, rec)
		return e, nil
	}
	return m.add(rec, nil), nil
}

// List gives every folder under root, by name. A folder that cannot be read is logged and skipped.
func (m *Manager) List() ([]*Record, error) {
	recs, _, err := m.listChecked()
	return recs, err
}

// listChecked is List that also reports whether every folder loaded.
func (m *Manager) listChecked() (recs []*Record, complete bool, err error) {
	complete = true
	names, err := m.folderNames()
	if err != nil {
		return nil, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, name := range names {
		if e, ok := m.entries[name]; ok && e.killing {
			continue // a kill has it; it leaves the list in a moment
		}
		e, err := m.entry(name)
		if err != nil {
			_ = m.logger.Log(telemetry.Entry{Time: time.Now(), Level: "error", Msg: "cannot read session " + name,
				Op: "session.list", Status: "error", Trace: telemetry.NewTrace(), Error: err.Error(), Session: name})
			complete = false
			continue
		}
		recs = append(recs, e.rec)
	}
	return recs, complete, nil
}

func (m *Manager) folderNames() ([]string, error) {
	entries, err := os.ReadDir(m.root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", m.root, err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && ValidName(e.Name()) == nil {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// SessionsStopped is how many running sessions Close ended.
func (m *Manager) SessionsStopped() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopped
}

// Close ends every running session at once, as op stop does, with the reason node_down (P7).
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	if m.noLiveStop == nil {
		m.noLiveStop = make(chan struct{})
	}
	select {
	case <-m.noLiveStop:
	default:
		close(m.noLiveStop)
	}
	m.mu.Unlock()
	m.closeStatus()
	return m.CloseFor(ctx, "node_down")
}

// CloseFor is Close with another reason, such as upgrade. The manager then starts no session
// until Reopen, which a node that keeps serving after a failed upgrade calls.
func (m *Manager) CloseFor(ctx context.Context, reason string) error {
	m.mu.Lock()
	m.closing = true
	var running []Running
	for _, e := range m.entries {
		if e.run == nil {
			continue
		}
		select {
		case <-e.run.Done():
		default:
			running = append(running, e.run)
		}
	}
	m.mu.Unlock()

	errs := make([]error, len(running))
	var wg sync.WaitGroup
	for i, run := range running {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = run.Stop(ctx, reason)
		}()
	}
	wg.Wait()
	m.mu.Lock()
	m.stopped = len(running)
	m.mu.Unlock()
	return errors.Join(errs...)
}

// Reopen lets the manager start sessions again after CloseFor.
func (m *Manager) Reopen() {
	m.mu.Lock()
	m.closing = false
	m.mu.Unlock()
}

// LiveSessions is how many sessions are not exited or dead.
func (m *Manager) LiveSessions() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, e := range m.entries {
		if !e.killing && !e.rec.Status().State.Ended() {
			n++
		}
	}
	return n
}

// OnNoLiveSessions calls fn each time the live count falls to zero after it was above zero. It waits
// on the change feed, so it costs nothing while no session changes. It ends when the manager closes.
func (m *Manager) OnNoLiveSessions(fn func()) {
	w := m.feed.follow()
	m.mu.Lock()
	stop := m.noLiveStop
	if stop == nil {
		stop = make(chan struct{})
		m.noLiveStop = stop
	}
	m.mu.Unlock()
	go func() {
		defer w.close()
		sawLive := false
		for {
			select {
			case <-w.wake():
			case <-stop:
				return
			}
			w.take()
			switch {
			case m.LiveSessions() > 0:
				sawLive = true
				m.startedLive.Store(false)
			case sawLive || m.startedLive.Swap(false):
				// A session can start and end between two wakes; startedLive still counts it.
				sawLive = false
				fn()
			}
		}
	}()
}

// SetReady sets the check that start, resume and the project launches pass first. nil means always ready.
func (m *Manager) SetReady(f func() error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ready = f
}

// gated refuses h until the node is ready, with the error the check returns.
func (m *Manager) gated(h serve.Handler) serve.Handler {
	return func(ctx context.Context, req serve.Request) (any, error) {
		m.mu.Lock()
		ready := m.ready
		m.mu.Unlock()
		if ready != nil {
			if err := ready(); err != nil {
				return nil, err
			}
		}
		return h(ctx, req)
	}
}

// BusySession is a session that a restart would cut off.
type BusySession = struct{ Name, State string }

// BusySnapshot is the sessions a restart would cut off, and the count of open questions. The
// types are aliases of unnamed structs so that internal/node can ask for them through its own
// interface without importing this package.
type BusySnapshot = struct {
	Sessions  []struct{ Name, State string }
	Questions int
}

// Busy reads the records this node holds: a session in turn ("working") or waiting on the
// owner ("needs-you"), and every pending question. Idle, exited and dead sessions are not busy.
func (m *Manager) Busy() BusySnapshot {
	m.mu.Lock()
	recs := append([]*Record(nil), m.records...)
	m.mu.Unlock()
	snap := BusySnapshot{Sessions: []BusySession{}}
	for _, rec := range recs {
		switch st := rec.Status().State; st {
		case Busy:
			snap.Sessions = append(snap.Sessions, BusySession{Name: rec.Meta().Name, State: "working"})
		case NeedsYou:
			snap.Sessions = append(snap.Sessions, BusySession{Name: rec.Meta().Name, State: string(st)})
		}
		snap.Questions += len(rec.Pending())
	}
	return snap
}
