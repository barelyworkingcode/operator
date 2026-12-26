package mesh

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/outbox"
	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// Service is the node's tailnet. A node with no mesh.json builds no Tailnet and opens no socket.
type Service struct {
	stateDir   string
	newTailnet func(kind, loopDir string) (peernet.Network, error)
	logger     telemetry.Logger

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// Tailnet lifecycle, by the fields below:
	//   not joined: hasCfg false, att nil
	//   joining:    att set, att.done open
	//   up:         att.done closed, att.err nil, tailnet set
	//   failed:     att.err set
	//   suspended or closed: att and tailnet cleared
	// startLocked starts an attempt, run finishes it, leave clears it, Suspend and Close stop it, Resume starts it again.
	mu        sync.Mutex
	ephemeral bool // joined with an ephemeral key: Close logs the node out, so the tailnet drops the device
	cfg       Config
	hasCfg    bool
	att       *attempt
	tailnet   peernet.Network
	self      peernet.Identity // this node's identity on the running tailnet
	srv       *serve.Server
	topicOf   func(guid string) string     // the open topic this node bound a worker to, "" for none
	pinned    func() bool                  // true when this node takes its configuration from another node's chief: it runs no chief of its own
	leadTopic func(protocol.Caller) string // the topic a caller leads on this node, "" for any other caller
	onReady   []func()                     // called each time the tailnet comes up

	outbox *outbox.Store
	wake   func() // asks the scheduler for an outbox round; nil until SetWake, guarded by mu
	joined func() // called after a successful mesh.join; nil until SetJoined, guarded by mu
}

// keyJoin is what a join with a key adds to an attempt. It stays in memory and is cleared once Up returns.
type keyJoin struct {
	key       string
	tags      []string
	ephemeral bool
}

// attempt is one run of Tailnet.Up. It outlives the join request that started it.
type attempt struct {
	cfg   Config
	keyed bool
	fresh bool // no mesh.json when it started; it writes the file when the node is up
	join  keyJoin

	ctx     context.Context
	cancel  context.CancelCauseFunc // ends this attempt only
	waiters int                     // join requests waiting on it; guarded by Service.mu

	done     chan struct{}
	err      error
	upFailed bool // err came from Tailnet.Up, not from saving mesh.json
	identity peernet.Identity

	authURL string        // guarded by Service.mu
	changed chan struct{} // closed, then replaced, when authURL changes
}

const logoutWait = 10 * time.Second

func NewService(stateDir string, newTailnet func(kind, loopDir string) (peernet.Network, error), logger telemetry.Logger) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{stateDir: stateDir, newTailnet: newTailnet, logger: logger, ctx: ctx, cancel: cancel,
		outbox: outbox.Open(filepath.Join(stateDir, "outbox"), nil)}
	s.outbox.OnQuarantine = s.logUnreadable
	return s
}

// SetLeadTopic gives the forward stamp the node's own proof that a caller is a topic's PM.
func (s *Service) SetLeadTopic(f func(protocol.Caller) string) {
	s.mu.Lock()
	s.leadTopic = f
	s.mu.Unlock()
}

// SetPinned tells the forward stamp whether this node is pinned to another node's chief. Only the chief node
// stamps `chief`; a pinned node stamps its sessions `worker`.
func (s *Service) SetPinned(f func() bool) {
	s.mu.Lock()
	s.pinned = f
	s.mu.Unlock()
}

// SetTopicOf gives the forward stamp the open topic this node bound a worker to, by its guid.
func (s *Service) SetTopicOf(f func(guid string) string) {
	s.mu.Lock()
	s.topicOf = f
	s.mu.Unlock()
}

func (s *Service) Register(srv *serve.Server) {
	srv.HandleStream("mesh.join", s.join)
	srv.Handle("mesh.leave", s.leave)
	srv.HandleBytes("forward", s.forward)
	srv.SetName(s.name)
	srv.SetOwnerLoginSet(s.OwnerLoginSet)
	srv.SetContainers(s.containerNames)
	s.mu.Lock()
	s.srv = srv
	s.mu.Unlock()
	srv.Handle("mesh.peers", s.peers)
	srv.Handle("mesh.chiefs", s.chiefs)
	srv.Handle("mesh.find", s.find)
	srv.Handle("outbox.put", s.outboxPut)
	srv.Handle("mesh.check", s.check)
	cfg, ok, err := LoadConfig(s.stateDir)
	if err != nil {
		s.log("error", "mesh.up", "", err)
		return
	}
	if !ok {
		return
	}
	s.mu.Lock()
	s.cfg, s.hasCfg = cfg, true
	att := s.startLocked(cfg, false, keyJoin{})
	s.mu.Unlock()
	if att == nil {
		return
	}
	go func() {
		<-att.done
		if att.err != nil && att.ctx.Err() == nil {
			s.log("error", "mesh.up", "", att.err)
		}
	}()
}

func (s *Service) Close(ctx context.Context) error {
	tn, _, _, _, ephemeral := s.stopTailnet(false)
	if tn == nil {
		return nil
	}
	if lv, ok := tn.(peernet.Leaver); ok && ephemeral {
		lctx, cancel := context.WithTimeout(ctx, logoutWait)
		if err := lv.Logout(lctx); err != nil {
			s.log("error", "mesh.logout", "", fmt.Errorf("log out the ephemeral node: %w", err))
		}
		cancel()
	}
	err := tn.Close()
	if ephemeral {
		if rerr := removeState(s.stateDir); rerr != nil {
			s.log("error", "mesh.logout", "", rerr)
		}
		s.mu.Lock()
		s.cfg, s.hasCfg, s.ephemeral = Config{}, false, false
		s.mu.Unlock()
	}
	return err
}

// Suspend closes the tailnet without logging the node out, so the identity stays for the next
// node. Resume brings it back from mesh.json; Close after a Suspend has nothing left to close.
func (s *Service) Suspend(context.Context) error {
	tn, _, _, _, _ := s.stopTailnet(false)
	if tn == nil {
		return nil
	}
	return tn.Close()
}

func (s *Service) stopTailnet(clear bool) (tn peernet.Network, att *attempt, cfg Config, had, ephemeral bool) {
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	s.wg.Wait()
	s.mu.Lock()
	tn, att, cfg, had, ephemeral = s.tailnet, s.att, s.cfg, s.hasCfg, s.ephemeral
	s.tailnet = nil
	if clear {
		s.att, s.ephemeral = nil, false
		s.cfg, s.hasCfg = Config{}, false
	}
	s.mu.Unlock()
	return tn, att, cfg, had, ephemeral
}

// Resume joins the tailnet again with the identity mesh.json records, and returns when the node
// is up. A node that never joined stays off the tailnet.
func (s *Service) Resume(ctx context.Context) error {
	s.mu.Lock()
	if !s.hasCfg {
		s.mu.Unlock()
		return nil
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	att := s.startLocked(s.cfg, false, keyJoin{})
	s.mu.Unlock()
	if att == nil {
		return nil
	}
	select {
	case <-att.done:
		return att.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// startLocked begins an attempt, or returns nil when the service is closing. The caller holds s.mu.
func (s *Service) startLocked(cfg Config, fresh bool, join keyJoin) *attempt {
	if s.ctx.Err() != nil {
		return nil
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	att := &attempt{cfg: cfg, fresh: fresh, keyed: join.key != "", join: join, ctx: ctx, cancel: cancel, done: make(chan struct{}), changed: make(chan struct{})}
	s.att = att
	s.wg.Add(1)
	go s.run(ctx, att)
	return att
}

func (s *Service) run(ctx context.Context, att *attempt) {
	defer s.wg.Done()
	defer close(att.done)
	defer att.cancel(nil)
	defer func() {
		if errors.Is(context.Cause(att.ctx), errJoinReplaced) {
			att.err = errJoinReplaced
		}
	}()
	if s.newTailnet == nil {
		att.err = errors.New("this op has no tailnet support")
		return
	}
	tn, err := s.newTailnet(att.cfg.Net, att.cfg.LoopDir)
	if err != nil {
		att.err = err
		return
	}
	_, statErr := os.Stat(TailnetDir(s.stateDir))
	madeDir := att.fresh && errors.Is(statErr, fs.ErrNotExist)
	id, err := tn.Up(ctx, peernet.JoinSpec{
		Dir:        TailnetDir(s.stateDir),
		Hostname:   DevicePrefix + att.cfg.Name,
		ControlURL: att.cfg.ControlURL,
		AuthKey:    att.join.key,
		Ephemeral:  att.join.ephemeral,
		Tags:       advertised(att),
	}, func(u string) { s.setAuthURL(att, u) })
	keyed := att.join.key != ""
	att.join.key = ""
	att.upFailed = err != nil && ctx.Err() == nil
	if err == nil && att.fresh {
		cfg := att.cfg
		if att.join.tags == nil { // a key join carries the owner's login from the Mac
			cfg.OwnerLogin = id.Login
		}
		cfg.Tags = att.join.tags
		if keyed && cfg.Tags == nil { // a restart advertises the tags the key gave, or the control server retags the node
			cfg.Tags = id.Tags
		}
		if err = SaveConfig(s.stateDir, cfg); err == nil {
			s.mu.Lock()
			s.cfg, s.hasCfg = cfg, true
			s.mu.Unlock()
		}
	}
	if err != nil {
		_ = tn.Close()
		if madeDir {
			_ = os.RemoveAll(TailnetDir(s.stateDir))
		}
		att.err = err
		return
	}
	s.mu.Lock()
	srv := s.srv
	s.mu.Unlock()
	if err := s.listen(s.ctx, tn, srv); err != nil {
		_ = tn.Close()
		if madeDir {
			_ = os.RemoveAll(TailnetDir(s.stateDir))
			_ = os.Remove(configPath(s.stateDir))
			s.mu.Lock()
			s.cfg, s.hasCfg = Config{}, false
			s.mu.Unlock()
		}
		att.err = fmt.Errorf("listen on the tailnet: %w", err)
		return
	}
	s.mu.Lock()
	s.tailnet = tn
	s.self = id
	s.ephemeral = att.join.ephemeral
	ready := slices.Clone(s.onReady)
	s.mu.Unlock()
	att.identity = id
	for _, fn := range ready {
		fn()
	}
	s.wakeOutbox()
}

// advertised is the tags the node asks for: the join's, else the ones mesh.json recorded.
func advertised(att *attempt) []string {
	if att.join.tags != nil {
		return att.join.tags
	}
	return att.cfg.Tags
}

func (s *Service) name() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasCfg {
		return ""
	}
	return s.cfg.Name
}

func (s *Service) setAuthURL(att *attempt, u string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	att.authURL = u
	close(att.changed)
	att.changed = make(chan struct{})
}

func (s *Service) log(level, op, trace string, err error) {
	e := telemetry.Entry{Time: time.Now(), Level: level, Msg: op, Op: op, Status: "ok", Trace: trace}
	if err != nil {
		e.Status, e.Error = "error", err.Error()
	}
	_ = s.logger.Log(e)
}

// containerNames is the tailnet name of each container row in this node's hosts.json, and the kind of those it knows, for hello.
func (s *Service) containerNames() ([]string, map[string]string) {
	file, err := hosts.Load(s.stateDir)
	if err != nil {
		return nil, nil
	}
	var names []string
	var kinds map[string]string
	for _, h := range file.Hosts {
		if h.Kind == hosts.KindContainer {
			names = append(names, h.TailnetName())
			if k := file.RuntimeKind(h); k != "" {
				if kinds == nil {
					kinds = map[string]string{}
				}
				kinds[h.TailnetName()] = k
			}
		}
	}
	return names, kinds
}

// SetWake gives the service the call that asks the scheduler for an outbox round now.
func (s *Service) SetWake(f func()) {
	s.mu.Lock()
	s.wake = f
	s.mu.Unlock()
}

// SetJoined gives the service the call that runs after a successful mesh.join.
func (s *Service) SetJoined(f func()) {
	s.mu.Lock()
	s.joined = f
	s.mu.Unlock()
}

func (s *Service) onJoined() {
	s.mu.Lock()
	f := s.joined
	s.mu.Unlock()
	if f != nil {
		f()
	}
}

func (s *Service) wakeOutbox() {
	s.mu.Lock()
	f := s.wake
	s.mu.Unlock()
	if f != nil {
		f()
	}
}
