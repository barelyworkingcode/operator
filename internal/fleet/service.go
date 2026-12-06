package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/template"
	"barelyworkingcode/operator/internal/zero"
)

const (
	// PollEvery is how often a node looks for its chief and pulls; a nudge makes it pull sooner.
	PollEvery   = 10 * time.Minute
	pullTimeout = 20 * time.Second

	StateWaiting = "waiting"
	StateSynced  = "synced"
)

// Dialer opens an operator connection to a named peer; *mesh.Service satisfies it.
type Dialer interface {
	DialPeer(ctx context.Context, name string) (*client.Conn, error)
}

type Options struct {
	StateDir string
	Store    secret.Store
	Dial     Dialer
	Logger   telemetry.Logger
	Now      func() time.Time
	// Find names the chief to pull from; held is the node the held copy came from, "" when none. It errors
	// when no peer or more than one answers as chief.
	Find func(ctx context.Context, held string) (string, error)
	// Facts is what this node reports about itself in each pull; nil sends none.
	Facts func(ctx context.Context) protocol.NodeFacts
	// Rebuild rebuilds the images of the templates whose recipe changed that this node uses; it keeps fleet free of
	// the container runtime. Its failures are its own to log: a pull that changed the copy has succeeded.
	Rebuild func(ctx context.Context, changed []template.Template)
	// Wake asks the scheduler for a sync round now; config.sync calls it.
	Wake func()
	// Peers names the online peers a nudge goes to.
	Peers func(ctx context.Context) ([]string, error)
	// Known reports that a peer of that name is on the network, online or not.
	Known func(ctx context.Context, name string) bool
	// Upgrade stages the chief's build for this node; nil leaves the node on its op.
	Upgrade Upgrader
	// WakeUpgrade asks the scheduler to look for a node free to swap now; a staged build calls it.
	WakeUpgrade func()
	// Zero reaches the chief through Protocol Zero, by its tailnet tag only. It errors when no single chief is found; the node keeps its op.
	Zero func(ctx context.Context) (*zero.Client, error)
}

// Service serves config.pull on the chief or a standalone node, and on a joined follower finds the chief and pulls its configuration
// into memory and serves it to this machine's own processes (config.get, secret.get).
type Service struct {
	o Options

	srv      *serve.Server
	syncMu   sync.Mutex
	mu       sync.Mutex
	conn     *client.Conn
	copyFor  string           // the chief the held copy came from; "" when none
	pulled   *chiefpin.Bundle // last full bundle with chief's unresolved Tools, so each sync can re-resolve them
	lastErr  string
	syncedAt time.Time
	facts    map[string]protocol.NodeFacts // what pulling nodes reported, by node name

	// The first release check since start: a node that finds a build to install takes no work until the swap starts.
	startVer string // the version the first check found; empty when none
	checked  bool   // the first check has ended
	rebuilt  bool   // post-start template rebuild check has been triggered
}

func New(o Options) *Service {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Service{o: o}
}

func (s *Service) Register(srv *serve.Server) {
	s.mu.Lock()
	s.srv = srv
	s.mu.Unlock()
	// An empty copy first: a pinned node that has not synced reads nothing, never its old files.
	chiefpin.Set(&chiefpin.Bundle{})
	if !chiefpin.IsContainerNode() {
		if cfg, joined, _ := mesh.LoadConfig(s.o.StateDir); joined && len(cfg.Tags) > 0 && !slices.Contains(cfg.Tags, protocol.TagChief) && !slices.Contains(cfg.Tags, protocol.TagWorker) {
			chiefpin.SetStatus(chiefpin.Status{State: StateWaiting})
		}
	}
	srv.Handle("config.pull", s.pull)
	srv.Handle("config.sync", s.syncNow)
	srv.Handle("config.nudge", s.nudge)
	srv.Handle("config.get", s.get)
	srv.Handle("config.facts", s.factsList)
	srv.Handle("secret.get", s.secretGet)
}

func (s *Service) Close(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeConnLocked()
	return nil
}

// Ready is the gate: nil unless this node waits for a chief's configuration or a startup upgrade.
func (s *Service) Ready() error {
	if err := chiefpin.Waiting(s.o.StateDir); err != nil {
		return err
	}
	if v := s.installing(); v != "" {
		return chiefpin.WaitError("installing op " + v)
	}
	return nil
}

func (s *Service) pull(_ context.Context, req serve.Request) (any, error) {
	if chief, ok, _ := chiefpin.Pinned(s.o.StateDir); ok {
		return nil, forbidden(fmt.Sprintf("this node takes its configuration from %s; pull from the chief", chief))
	}
	if req.Caller.Carrier != protocol.CarrierTailnet {
		return nil, forbidden("config.pull is served to nodes over the tailnet")
	}
	var p pullParams
	if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `config.pull params are {"rev","facts"}`}
	}
	if p.Facts != nil {
		s.recordFacts(req.Caller.Device, *p.Facts)
	}
	b, err := build(s.o.StateDir, s.o.Store, callerNode(req.Caller.Device))
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "build the configuration: " + err.Error()}
	}
	s.log("info", "config.pull", "ok", fmt.Sprintf("config.pull served to %s: %d secrets", req.Caller.Device, len(b.Secrets)))
	if p.Rev == b.Rev {
		return map[string]any{"rev": b.Rev, "unchanged": true}, nil
	}
	b.Chief = s.srv.NodeName()
	return b, nil
}

func forbidden(msg string) error {
	return &protocol.Error{Code: protocol.CodeForbidden, Message: msg}
}

func (s *Service) pinnedPipe(req serve.Request) error {
	if req.Caller.Carrier != "pipe" {
		return forbidden("this is served to the processes of this machine")
	}
	return nil
}

// get is the copy without secret values: the names stay, so op secret ls can show them.
func (s *Service) get(_ context.Context, req serve.Request) (any, error) {
	if err := s.pinnedPipe(req); err != nil {
		return nil, err
	}
	b := chiefpin.Held()
	out := *b
	if why, ok := chiefpin.Looking(s.o.StateDir); ok {
		out.Waiting = why
	}
	out.Secrets = make([]chiefpin.Secret, len(b.Secrets))
	for i, sec := range b.Secrets {
		out.Secrets[i] = chiefpin.Secret{Name: sec.Name}
	}
	return out, nil
}

type secretNames struct {
	Names []string `json:"names"`
}

func (s *Service) secretGet(_ context.Context, req serve.Request) (any, error) {
	if err := s.pinnedPipe(req); err != nil {
		return nil, err
	}
	var p secretNames
	if err := json.Unmarshal(req.Params, &p); err != nil || len(p.Names) == 0 {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `secret.get params are {"names":[…]}`}
	}
	vals, err := FromCopy(s.o.StateDir, p.Names)
	if err != nil {
		return nil, err
	}
	return map[string]any{"secrets": vals}, nil
}

// FromCopy reads values from the copy this process holds. A name the copy lacks is a not_found error.
func FromCopy(stateDir string, names []string) ([]chiefpin.Secret, error) {
	b, err := chiefpin.Current(stateDir)
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node is not pinned to a chief node"}
	}
	out := make([]chiefpin.Secret, 0, len(names))
	for _, n := range names {
		i := slices.IndexFunc(b.Secrets, func(x chiefpin.Secret) bool { return x.Name == n })
		if i < 0 {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("the chief node does not hold a secret named %s", n), Hint: "run on the chief: op secret add " + n}
		}
		out = append(out, b.Secrets[i])
	}
	return out, nil
}

// Sync is one round of keeping a joined follower node on the chief's configuration: it finds the chief and pulls.
func (s *Service) Sync(ctx context.Context) error {
	_, err := s.syncOnce(ctx)
	return err
}

func (s *Service) syncOnce(ctx context.Context) (string, error) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if chiefpin.IsContainerNode() {
		s.forget()
		return "skipped (container node)", nil
	}
	cfg, joined, _ := mesh.LoadConfig(s.o.StateDir)
	if (s.srv != nil && slices.Contains(s.srv.NodeRoles(), protocol.NodeRoleChief)) || slices.Contains(cfg.Tags, protocol.TagChief) {
		s.forget()
		return "skipped (chief node)", nil
	}
	if slices.Contains(cfg.Tags, protocol.TagWorker) {
		s.forget()
		return "skipped (worker node)", nil
	}
	if s.o.Find == nil || !joined {
		s.forget()
		return "skipped (not joined)", nil
	}
	zc := s.zero(ctx)
	znote, zerr := s.stageZero(ctx, zc)
	s.mu.Lock()
	held := s.copyFor
	s.mu.Unlock()
	chief, err := s.o.Find(ctx, held)
	if err != nil {
		if held == "" && len(cfg.Tags) == 0 {
			s.forget()
			return "skipped (" + err.Error() + ")", zerr
		}
		s.findFailed(err)
		return "", errors.Join(zerr, fmt.Errorf("find the chief: %w", err))
	}
	updated, err := s.pullOnce(ctx, chief)
	if err != nil {
		s.fail(chief, err)
		return "", errors.Join(zerr, fmt.Errorf("pull from %s: %w", chief, err))
	}
	migrated, merr := migrateLocalConfig(s.o.StateDir, s.o.Now(), s.log)
	if merr != nil {
		s.log("warn", "config.migrate", "error", merr.Error())
	}
	if err := s.checkRelease(ctx, zc); err != nil {
		return "", errors.Join(zerr, err)
	}
	s.maybeRebuild(updated, true)
	detail := map[bool]string{true: "updated", false: "unchanged"}[updated]
	if len(migrated) > 0 {
		detail += " (migrated: " + strings.Join(migrated, ", ") + ")"
	}
	if strings.HasPrefix(znote, "staged ") || strings.HasPrefix(znote, "release ") || strings.HasPrefix(znote, "skipped ") || znote == "swap in progress" {
		detail += "; " + znote
	}
	return detail, zerr
}

func (s *Service) maybeRebuild(changed, fromBundle bool) {
	if s.o.Rebuild == nil || (s.o.Upgrade != nil && s.o.Upgrade.Waiting() != "") {
		return
	}
	s.mu.Lock()
	first := !s.rebuilt
	s.rebuilt = true
	s.mu.Unlock()
	if !first && !changed {
		return
	}
	var ts []template.Template
	if fromBundle {
		ts = templatesOf(chiefpin.Held())
	} else {
		names, _ := template.List(s.o.StateDir)
		for _, n := range names {
			if t, err := template.Load(s.o.StateDir, n); err == nil {
				ts = append(ts, t)
			}
		}
	}
	go s.o.Rebuild(context.Background(), ts)
}

func (s *Service) callChief(ctx context.Context, chief string, params pullParams, out any) (int, error) {
	pctx, cancel := context.WithTimeout(ctx, pullTimeout)
	defer cancel()
	for i := range 2 {
		s.mu.Lock()
		reused := s.conn != nil
		s.mu.Unlock()
		conn, err := s.connect(pctx, chief)
		if err != nil {
			return 0, err
		}
		if err = conn.Call(pctx, "config.pull", params, out); err == nil || !reused || i == 1 {
			return conn.Hello.Proto, err
		}
		s.dropConn(conn)
	}
	return 0, nil
}

// findFailed records that no chief was found. A held copy stays.
func (s *Service) findFailed(err error) {
	s.mu.Lock()
	s.lastErr = err.Error()
	st := chiefpin.Status{Node: s.copyFor, State: StateWaiting, Error: s.lastErr}
	if s.copyFor != "" {
		st.Rev, st.SyncedAt = chiefpin.Held().Rev, s.syncedAt
	}
	s.mu.Unlock()
	chiefpin.SetStatus(st)
}

func (s *Service) forget() {
	chiefpin.ClearOverlays()
	s.mu.Lock()
	had := s.copyFor != "" || s.lastErr != ""
	s.copyFor, s.lastErr, s.syncedAt = "", "", time.Time{}
	s.pulled = nil
	s.closeConnLocked()
	s.mu.Unlock()
	if had || chiefpin.CurrentStatus().State != "" {
		chiefpin.Set(&chiefpin.Bundle{})
		chiefpin.SetStatus(chiefpin.Status{})
	}
}

func (s *Service) fail(chief string, err error) {
	s.mu.Lock()
	s.lastErr = err.Error()
	s.closeConnLocked()
	state, rev, at := s.stateLocked(chief)
	msg := s.lastErr
	s.mu.Unlock()
	chiefpin.SetStatus(chiefpin.Status{Node: chief, State: state, Rev: rev, SyncedAt: at, Error: msg})
}

func (s *Service) stateLocked(chief string) (state, rev string, at time.Time) {
	if s.copyFor == chief {
		return StateSynced, chiefpin.Held().Rev, s.syncedAt
	}
	return StateWaiting, "", time.Time{}
}

func (s *Service) pullOnce(ctx context.Context, chief string) (bool, error) {
	s.mu.Lock()
	if s.copyFor != "" && s.copyFor != chief {
		// Pinned to another chief: the old copy and the edits made on it are not this chief's.
		s.copyFor = ""
		s.pulled = nil
		chiefpin.ClearOverlays()
		chiefpin.Set(&chiefpin.Bundle{})
		s.closeConnLocked()
	}
	var pulled *chiefpin.Bundle
	have := ""
	if s.copyFor == chief {
		have = chiefpin.Held().Rev
		pulled = s.pulled
	}
	s.mu.Unlock()
	if pulled != nil {
		if tools, _, err := resolveTools(pulled.Tools); err == nil && !bytes.Equal(tools, chiefpin.Held().Tools) {
			next := *pulled
			next.Tools = tools
			chiefpin.Set(&next)
		}
	}
	var facts *protocol.NodeFacts
	if s.o.Facts != nil {
		f := s.o.Facts(ctx)
		facts = &f
	}
	var res struct {
		chiefpin.Bundle
		Unchanged bool `json:"unchanged"`
	}
	if _, err := s.callChief(ctx, chief, pullParams{Rev: have, Facts: facts}, &res); err != nil {
		return false, err
	}
	if res.Unchanged {
		s.synced(chief, have)
		return false, nil
	}
	b := res.Bundle
	raw := b.Tools
	tools, dropped, err := resolveTools(raw)
	if err != nil {
		return false, err
	}
	for _, n := range dropped {
		s.log("warn", "config.apply", "dropped", fmt.Sprintf("tool %s from the chief node is not installed on this node and was dropped", n))
	}
	saved := b
	saved.Tools = raw
	s.mu.Lock()
	s.pulled = &saved
	s.mu.Unlock()
	b.Tools = tools
	chiefpin.Set(&b)
	s.synced(chief, b.Rev)
	// The facts this pull sent came from the copy held before it: push the updated facts now so callers
	// waiting on config.sync see the new tools, engine and disk measurement at once.
	if s.o.Facts != nil {
		f := s.o.Facts(ctx)
		var ack struct {
			Unchanged bool `json:"unchanged"`
		}
		if _, err := s.callChief(ctx, chief, pullParams{Rev: b.Rev, Facts: &f}, &ack); err != nil || !ack.Unchanged {
			if s.o.Wake != nil {
				s.o.Wake()
			}
		}
	}
	return true, nil
}

// dropConn closes conn and forgets it when it is still the kept connection.
func (s *Service) dropConn(conn *client.Conn) {
	s.mu.Lock()
	if s.conn == conn {
		s.conn = nil
	}
	s.mu.Unlock()
	_ = conn.Close()
}

// connect is the connection to the chief, dialled once and kept until a failure closes it.
func (s *Service) connect(ctx context.Context, chief string) (*client.Conn, error) {
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	if conn != nil {
		return conn, nil
	}
	conn, err := s.o.Dial.DialPeer(ctx, chief)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	return conn, nil
}

func (s *Service) synced(chief, rev string) {
	s.mu.Lock()
	s.copyFor, s.lastErr, s.syncedAt = chief, "", s.o.Now()
	at := s.syncedAt
	s.mu.Unlock()
	chiefpin.SetStatus(chiefpin.Status{Node: chief, State: StateSynced, Rev: rev, SyncedAt: at})
}

func (s *Service) log(level, op, status, msg string) {
	if s.o.Logger == nil {
		return
	}
	_ = s.o.Logger.Log(telemetry.Entry{Time: s.o.Now(), Level: level, Op: op, Status: status, Msg: msg, Trace: telemetry.NewTrace()})
}

type pullParams struct {
	Rev   string              `json:"rev"`
	Facts *protocol.NodeFacts `json:"facts,omitempty"`
}

func templatesOf(b *chiefpin.Bundle) []template.Template {
	var all []template.Template
	if len(b.Templates) > 0 && string(b.Templates) != "null" {
		_ = json.Unmarshal(b.Templates, &all)
	}
	return all
}

func (s *Service) closeConnLocked() {
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}
