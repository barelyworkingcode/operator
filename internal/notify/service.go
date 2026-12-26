package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/schedule"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/transport"
)

const (
	scanEvery    = 30 * time.Second
	aliveEvery   = 2 * time.Minute
	probeTimeout = 5 * time.Second
	sendTimeout  = 30 * time.Second
	startHint    = "run: op node up --notify"
	fixHint      = "fix ~/.op/notify.json"
)

type Options struct {
	StateDir string
	Store    secret.Store
	Logger   telemetry.Logger
	Sources  []Source
	// DialNode and NodeName build the local source; PageBase is the page address for a push, or "".
	DialNode transport.DialNode
	NodeName func(stateDir string) (string, bool)
	PageBase func() string
	// Pushes lists the iPhones registered for APNs; nil reaches no one.
	Pushes func() ([]owner.AppPush, error)
	// Prune removes a registration APNs reports retired, with Apple's reason; nil removes nothing.
	Prune func(owner.AppPush, string)
	// Add takes the notifier's scan job; the node's scheduler. Nil runs no scan.
	Add func(schedule.Job) error
}

type StartResult struct {
	Kind          string   `json:"kind"`
	QuietMS       int64    `json:"quiet_ms"`
	Nodes         []string `json:"nodes"`
	AlsoNotifying []string `json:"also_notifying"`
}

type TestResult struct {
	Kind    string `json:"kind"`
	Outcome string `json:"outcome"`
	// APNsDevices is the registrations Apple accepted; set only when the notifier is +apns and the outcome is sent.
	APNsDevices *int `json:"apns_devices,omitempty"`
}

// MaxMessage is the longest text, in bytes, that notify.send accepts.
const MaxMessage = 500

// SendParams is the notify.send request. Class is "", message or epic; "" means message.
type SendParams struct {
	Text  string `json:"text"`
	Class string `json:"class,omitempty"`
}

type quietKey struct{ node, session, state string }

// Service is the node's notifier while notify.json exists.
type Service struct {
	opts    Options
	journal *journal

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	scanMu sync.Mutex

	mu        sync.Mutex
	notifier  Notifier
	quiet     time.Duration
	cursors   map[string]int
	active    map[string]*client.Conn
	lastAlive map[string]time.Time
	names     map[string]string
	sources   map[string]Source
	warned    map[string]bool
	downSent  map[string]bool
	classes   []string
	lastSent  map[quietKey]time.Time
	conns     map[*client.Conn]struct{}
	looping   bool
}

func NewService(opts Options) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		opts:      opts,
		journal:   newJournal(opts.StateDir),
		ctx:       ctx,
		cancel:    cancel,
		cursors:   map[string]int{},
		active:    map[string]*client.Conn{},
		lastAlive: map[string]time.Time{},
		names:     map[string]string{},
		sources:   map[string]Source{},
		warned:    map[string]bool{},
		downSent:  map[string]bool{},
		lastSent:  map[quietKey]time.Time{},
		conns:     map[*client.Conn]struct{}{},
	}
}

func (s *Service) Register(srv *serve.Server) {
	srv.Handle("notify.start", s.startHandler)
	srv.Handle("notify.test", s.testHandler)
	srv.Handle("notify.send", s.sendHandler)
	srv.HandleStream("notify.log", s.journal.stream)
	srv.AddNodeRoles(s.roles)
	if _, err := s.configure(); err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) && perr.Hint == startHint {
			return
		}
		s.log("error", "notify.up", err)
		return
	}
	s.ensureLoop()
}

func (s *Service) Close(context.Context) error {
	s.cancel()
	s.mu.Lock()
	for c := range s.conns {
		_ = c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}

func (s *Service) activeNotifier() Notifier {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notifier
}

func (s *Service) roles() []string {
	if s.activeNotifier() == nil {
		return nil
	}
	return []string{RoleNotify}
}

// configure loads notify.json and builds the notifier it names. The error is a *protocol.Error.
func (s *Service) configure() (Config, error) {
	cfg, ok, err := LoadConfig(s.opts.StateDir)
	if cerr := telemetry.ConfigError(err, ok, "this node is not the notifier: ~/.op/notify.json does not exist", fixHint, startHint); cerr != nil {
		return cfg, cerr
	}
	n, err := New(cfg, s.opts.Store, s.opts.PageBase, s.opts.Pushes, s.opts.Prune)
	if err != nil {
		var be *BuildError
		if errors.As(err, &be) {
			return cfg, &protocol.Error{Code: protocol.CodeFailed, Message: be.Message, Hint: be.Hint}
		}
		return cfg, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: fixHint}
	}
	s.mu.Lock()
	s.notifier, s.quiet, s.classes = n, cfg.QuietPeriod(), cfg.Classes
	s.mu.Unlock()
	return cfg, nil
}

func (s *Service) startHandler(ctx context.Context, _ serve.Request) (any, error) {
	cfg, err := s.configure()
	if err != nil {
		return nil, err
	}
	s.ensureLoop()
	nodes, also := s.scan(ctx, true)
	s.log("info", "notify.start", nil)
	return StartResult{Kind: s.activeNotifier().Kind(), QuietMS: cfg.QuietPeriod().Milliseconds(), Nodes: nodes, AlsoNotifying: also}, nil
}

func (s *Service) deliverRPC(ctx context.Context, note Notification, errPrefix string) (any, error) {
	n := s.activeNotifier()
	if n == nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node is not the notifier", Hint: startHint}
	}
	note.Time = time.Now().UTC()
	note.Node = s.localName()
	if note.State == StateTest {
		note.Text = "test from " + note.Node
	}
	outcome, devices, err := s.deliver(ctx, n, note, false)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("%s: %v", errPrefix, err), Hint: "run: op notify log"}
	}
	return TestResult{Kind: n.Kind(), Outcome: outcome, APNsDevices: devices}, nil
}

func (s *Service) testHandler(ctx context.Context, _ serve.Request) (any, error) {
	return s.deliverRPC(ctx, Notification{State: StateTest}, "send the test notification")
}

func (s *Service) sendHandler(ctx context.Context, req serve.Request) (any, error) {
	var p SendParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("decode the notify.send params: %v", err), Hint: "run: op notify send \"<text>\""}
	}
	text := strings.TrimSpace(p.Text)
	class := p.Class
	if class == "" {
		class = ClassMessage
	}
	switch {
	case class != ClassMessage && class != ClassEpic:
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("the class %q is not message or epic", p.Class), Hint: "run: op notify send --class epic \"<text>\""}
	case text == "":
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "the message is empty", Hint: "run: op notify send \"<text>\""}
	case len(text) > MaxMessage:
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("the message is %d bytes; the limit is %d", len(text), MaxMessage), Hint: "shorten the text"}
	}
	return s.deliverRPC(ctx, Notification{State: StateMessage, Class: class, Text: text}, "send the notification")
}

// AskOwner sends one notification for a new ask, when this node is the notifier. The text holds the
// method's fixed words and the id, never the params. A failure logs at warn and the ask stays pending.
func (s *Service) AskOwner(a owner.Ask) {
	n := s.activeNotifier()
	if n == nil {
		return
	}
	name := s.localName()
	text := fmt.Sprintf("%s/%s asks to run %s. Answer on the page or: op owner approve %s",
		name, a.Session, a.Command, a.ID)
	if i := strings.Index(a.Command, " --base"); i >= 0 {
		text = strings.Replace(text, a.Command, a.Command[:i], 1)
	}
	note := Notification{Time: time.Now().UTC(), Node: name, Session: a.Session, State: StateMessage, Class: ClassQuestion, Text: text}
	go func() {
		if _, _, err := s.deliver(s.ctx, n, note, false); err != nil {
			s.log("warn", "notify.ask", err)
		}
	}()
}

// ReleaseAutoApproved sends one notification synchronously when a standing release grant
// auto-approves op release add. Returns an error if the notifier is unconfigured, the message
// class is held, or delivery fails so the caller falls back to the normal owner Allow.
func (s *Service) ReleaseAutoApproved(u owner.ReleaseGrantUse) error {
	n := s.activeNotifier()
	if n == nil {
		return errors.New("notifier not configured")
	}
	short := u.Commit
	if len(short) > 12 {
		short = short[:12]
	}
	name := s.localName()
	text := fmt.Sprintf("%s: auto-approved %s (%s, %d/%d of %s)", name, u.Command, short, u.Used, u.MaxReleases, u.GrantID)
	note := Notification{Time: time.Now().UTC(), Node: name, State: StateMessage, Class: ClassMessage, Text: text}
	outcome, _, err := s.deliver(s.ctx, n, note, false)
	if err != nil {
		s.log("warn", "notify.release_grant", err)
		return err
	}
	if outcome != OutcomeSent {
		return fmt.Errorf("notification %s", outcome)
	}
	return nil
}

// ensureLoop adds the job "notify" once: a scan of the sources every scanEvery, and one at once. A run joins the
// service's group and ends with its context, so Close waits for a scan in flight.
func (s *Service) ensureLoop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.looping || s.ctx.Err() != nil || s.opts.Add == nil {
		return
	}
	s.looping = true
	err := s.opts.Add(schedule.Job{Name: "notify", Every: scanEvery, Run: func(ctx context.Context) error {
		s.mu.Lock()
		if s.ctx.Err() != nil {
			s.mu.Unlock()
			return nil
		}
		s.wg.Add(1)
		s.mu.Unlock()
		defer s.wg.Done()
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(s.ctx, cancel)()
		s.scan(ctx, false)
		return nil
	}})
	if err != nil {
		s.looping = false
		s.log("error", "notify.up", err)
	}
}

// followedIDs returns a snapshot of the currently-followed node IDs.
func (s *Service) followedIDs() map[string]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make(map[string]bool, len(s.active))
	for k := range s.active {
		ids[k] = true
	}
	return ids
}

// scan follows each node a source names that is not followed yet. A node is keyed by its ID, so a
// rename changes the name its notifications carry and does not start a second follower. When
// probeAll is false, already-followed peers are passed in skip so sources avoid re-probing them.
func (s *Service) scan(ctx context.Context, probeAll bool) (followed, also []string) {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	followed, also = []string{}, []string{}
	for key := range s.followedIDs() {
		if !s.alive(ctx, key) {
			s.drop(key)
			s.nodeDown(key)
		}
	}
	var skip map[string]bool
	if !probeAll {
		skip = s.followedIDs()
	}
	for _, src := range s.opts.Sources {
		nodes, err := src.Nodes(ctx, skip)
		if err != nil {
			s.warnOnce("nodes", fmt.Errorf("list the nodes to follow: %w", err))
			continue
		}
		for _, n := range nodes {
			if slices.Contains(n.Roles, RoleNotify) && !slices.Contains(also, n.Name) {
				also = append(also, n.Name)
			}
			key := n.ID
			if key == "" {
				key = n.Name
			}
			if !s.isFollowing(key, n.Name) {
				if err := s.follow(ctx, src, key, n.Name); err != nil {
					s.warnOnce(key, fmt.Errorf("follow node %s: %w", n.Name, err))
					continue
				}
			}
			followed = append(followed, n.Name)
		}
	}
	return followed, also
}

// isFollowing reports whether key has a follower, and records name as the name it reports under.
func (s *Service) isFollowing(key, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[key] != nil {
		s.names[key] = name
		return true
	}
	return false
}

// alive checks a follower's open stream with ping at most once every aliveEvery. A peer that
// crashed or restarted leaves a stream that never ends on this side, so a scan checks it before
// trusting it.
func (s *Service) alive(ctx context.Context, key string) bool {
	s.mu.Lock()
	conn := s.active[key]
	last := s.lastAlive[key]
	s.mu.Unlock()
	if conn == nil {
		return false
	}
	if !last.IsZero() && time.Since(last) < aliveEvery {
		return true
	}
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	if err := conn.Call(pctx, "ping", nil, nil); err != nil {
		return false
	}
	s.mu.Lock()
	if s.active[key] == conn {
		s.lastAlive[key] = time.Now()
	}
	s.mu.Unlock()
	return true
}

// drop ends the follower of key. The kept cursor lets the next follow resume where this one stopped.
func (s *Service) drop(key string) {
	s.mu.Lock()
	conn := s.active[key]
	delete(s.active, key)
	delete(s.lastAlive, key)
	delete(s.conns, conn)
	s.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// nameOf returns the name a node reports under now. A source that names a single node of its own
// answers for it, so a join shows at the next event, not at the next scan.
func (s *Service) nameOf(key string) string {
	s.mu.Lock()
	src, name := s.sources[key], s.names[key]
	s.mu.Unlock()
	if n, ok := src.(interface{ Name() string }); ok {
		if cur := n.Name(); cur != "" {
			return cur
		}
	}
	return name
}

// follow connects to a node, sets its cursor on a first follow, and reads its events in the background.
func (s *Service) follow(ctx context.Context, src Source, key, name string) error {
	conn, err := src.Dial(ctx, name)
	if err != nil {
		return err
	}
	s.mu.Lock()
	cursor, have := s.cursors[key]
	s.mu.Unlock()
	if !have {
		end := math.MaxInt32
		var res protocol.EventsResult
		if err := conn.Call(ctx, "events", protocol.EventsParams{Since: &end}, &res); err != nil {
			_ = conn.Close()
			return err
		}
		cursor = res.LastSeq
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		_ = conn.Close()
		return s.ctx.Err()
	}
	s.cursors[key] = cursor
	s.active[key] = conn
	s.lastAlive[key] = time.Now()
	s.names[key] = name
	s.sources[key] = src
	delete(s.warned, key)
	delete(s.downSent, key)
	s.conns[conn] = struct{}{}
	s.wg.Add(1)
	s.mu.Unlock()
	go s.read(conn, key, cursor)
	return nil
}

type stateEvent struct {
	protocol.Event
	Session string `json:"session"`
}

func (s *Service) read(conn *client.Conn, key string, cursor int) {
	defer s.wg.Done()
	onEvent := func(raw json.RawMessage) error {
		var ev stateEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return fmt.Errorf("decode an event: %w", err)
		}
		s.handle(s.nameOf(key), ev)
		s.mu.Lock()
		s.cursors[key] = max(s.cursors[key], ev.Seq)
		s.mu.Unlock()
		return nil
	}
	err := conn.Stream(s.ctx, "events", protocol.EventsParams{Since: &cursor, Follow: true}, onEvent, nil)
	_ = conn.Close()
	s.mu.Lock()
	delete(s.conns, conn)
	superseded := s.active[key] != conn
	if !superseded {
		delete(s.active, key)
		delete(s.lastAlive, key)
	}
	s.mu.Unlock()
	if s.ctx.Err() == nil && !superseded {
		s.warnOnce(key, fmt.Errorf("the event stream of node %s ended: %w", s.nameOf(key), err))
		s.nodeDown(key)
	}
}

// nodeDown pushes one broken notification for a followed node that stopped answering. It fires once
// per key until follow sets the key again.
func (s *Service) nodeDown(key string) {
	if cfg, ok, err := LoadConfig(s.opts.StateDir); err == nil && ok && cfg.NodeDown != nil && !*cfg.NodeDown {
		return
	}
	s.mu.Lock()
	n, seen := s.notifier, s.downSent[key]
	if n == nil || seen || s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.downSent[key] = true
	s.mu.Unlock()
	name := s.nameOf(key)
	note := Notification{Time: time.Now().UTC(), Node: name, State: StateDown, Class: ClassBroken, Text: name + " is down"}
	_, _, _ = s.deliver(s.ctx, n, note, true)
}

func (s *Service) handle(node string, ev stateEvent) {
	if ev.Kind != protocol.EventState {
		return
	}
	state := string(ev.State)
	var text, class string
	target := node + "/" + ev.Session
	switch ev.State {
	case protocol.NeedsYou:
		text = target + " needs you"
		class = ClassAttention
		if ev.Reason == "ask" {
			class = ClassQuestion
		}
	case protocol.Stalled, protocol.Dead:
		class = ClassBroken
		text = fmt.Sprintf("%s %s", target, state)
		if ev.Reason != "" {
			text += " (" + ev.Reason + ")"
		}
	default:
		return
	}
	n := s.activeNotifier()
	if n == nil {
		return
	}
	note := Notification{Time: time.Now().UTC(), Node: node, Session: ev.Session, State: state, Reason: ev.Reason, Seq: ev.Seq, Class: class, Text: text}
	_, _, _ = s.deliver(s.ctx, n, note, true)
}

// allowed re-reads notify.json for its classes list, so an edit takes effect without a restart. An
// unreadable file keeps the last good list. A note of state test is always allowed.
func (s *Service) allowed(note Notification) bool {
	if note.State == StateTest {
		return true
	}
	cfg, ok, err := LoadConfig(s.opts.StateDir)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil && ok {
		s.classes = cfg.Classes
	}
	return len(s.classes) == 0 || slices.Contains(s.classes, note.Class)
}

// deliver sends one notification and journals the outcome in one line. A notification whose class
// the classes list leaves out is journalled held and not sent. A quiet-checked notification that
// repeats inside the quiet period is journalled and not sent.
func (s *Service) deliver(ctx context.Context, n Notifier, note Notification, checkQuiet bool) (string, *int, error) {
	if !s.allowed(note) {
		s.write(Entry{Notification: note, Kind: n.Kind(), Outcome: OutcomeHeld})
		return OutcomeHeld, nil, nil
	}
	key := quietKey{note.Node, note.Session, note.State}
	if checkQuiet {
		s.mu.Lock()
		last, ok := s.lastSent[key]
		quiet := s.quiet
		s.mu.Unlock()
		if ok && time.Since(last) < quiet {
			s.write(Entry{Notification: note, Kind: n.Kind(), Outcome: OutcomeQuiet})
			return OutcomeQuiet, nil, nil
		}
	}
	sctx, cancel := context.WithTimeout(ctx, sendTimeout)
	var err error
	var devices *int
	if c, ok := n.(interface {
		SendCount(context.Context, Notification) (int, error)
	}); ok {
		var count int
		count, err = c.SendCount(sctx, note)
		devices = &count
	} else {
		err = n.Send(sctx, note)
	}
	cancel()
	if err != nil {
		s.log("error", "notify.send", err)
		s.write(Entry{Notification: note, Kind: n.Kind(), Outcome: OutcomeFailed, Error: err.Error()})
		return OutcomeFailed, nil, err
	}
	if checkQuiet {
		s.mu.Lock()
		s.lastSent[key] = time.Now()
		s.mu.Unlock()
	}
	s.write(Entry{Notification: note, Kind: n.Kind(), Outcome: OutcomeSent, APNsDevices: devices})
	return OutcomeSent, devices, nil
}

func (s *Service) write(e Entry) {
	if err := s.journal.append(e); err != nil {
		s.log("error", "notify.journal", err)
	}
}

// warnOnce logs a failure to follow a node the first time it happens, until the node is followed again.
func (s *Service) warnOnce(key string, err error) {
	s.mu.Lock()
	seen := s.warned[key]
	s.warned[key] = true
	s.mu.Unlock()
	if !seen {
		s.log("warn", "notify.follow", err)
	}
}

func (s *Service) log(level, op string, err error) {
	telemetry.LogOp(s.opts.Logger, level, op, err)
}

// localName is this node's name: the tailnet name once joined, else local.
func (s *Service) localName() string {
	return NewLocalSource(s.opts.StateDir, s.opts.DialNode, s.opts.NodeName).Name()
}
