package usage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/schedule"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/state"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/tools"
)

const pollEnv = "OP_USAGE_POLL"

const snapshotWait = 12 * time.Second

// Service is the node's `usage` method. It builds the one Reader of the node, and keeps the windows the node's own
// sessions report, per adapter.
type Service struct {
	r      *Reader
	off    bool
	byAdpt map[string][]string // adapter name -> the tools that read through it

	relay atomic.Pointer[func(string, []adapter.RateLimit)]

	mu   sync.Mutex
	obs  map[string]*adapter.Observed // per adapter name, saved to path so a restart keeps it
	path string
}

// NewService reads every known tool whose adapter offers a rate-limit reader. With OP_USAGE_POLL=off no source runs:
// every tool answers with no windows and nothing is logged.
func NewService(logger telemetry.Logger) *Service {
	s := &Service{obs: map[string]*adapter.Observed{}, byAdpt: map[string][]string{}, off: os.Getenv(pollEnv) == "off"}
	if dir, err := state.Dir(); err == nil {
		s.path = filepath.Join(dir, "usage-observed.json")
		if b, err := os.ReadFile(s.path); err == nil && (json.Unmarshal(b, &s.obs) != nil || s.obs == nil) {
			s.obs = map[string]*adapter.Observed{}
		}
	}
	var sources []Source
	for _, t := range tools.Known() {
		a, ok := adapter.Lookup(t.Adapter)
		if !ok {
			continue
		}
		rr, ok := a.(adapter.RateLimitReader)
		if !ok {
			continue
		}
		s.byAdpt[t.Adapter] = append(s.byAdpt[t.Adapter], t.Name)
		src := Source{Tool: t.Name, Label: rr.LimitsLabel()}
		if opt, ok := rr.(adapter.OptionalRateLimitReader); ok {
			src.OmitWhenEmpty = opt.OmitWhenEmpty()
		}
		if s.off {
			src.Read = func(context.Context) ([]Window, int64, error) { return nil, 0, adapter.ErrNoLimits }
		} else {
			adapterName := t.Adapter
			src.Read = func(ctx context.Context) ([]Window, int64, error) {
				obs := s.observed(adapterName)
				obs.Passive = ctx.Value(passiveKey{}) != nil
				wins, at, err := rr.ReadLimits(ctx, obs)
				return windows(wins), at, err
			}
		}
		sources = append(sources, src)
	}
	s.r = NewReader(sources, Every(), func(tool string, err error) {
		telemetry.LogOp(logger, "warn", "usage."+tool, err)
	})
	return s
}

func windows(in []adapter.LimitWindow) []Window {
	in = slices.Clone(in)
	pool := map[string]int{}
	for _, w := range in {
		if _, ok := pool[w.Pool]; !ok {
			pool[w.Pool] = len(pool)
		}
	}
	slices.SortStableFunc(in, func(a, b adapter.LimitWindow) int {
		switch {
		case a.Pool != b.Pool:
			return pool[a.Pool] - pool[b.Pool]
		case a.Mins == b.Mins:
			return 0
		case a.Mins == 0:
			return 1
		case b.Mins == 0:
			return -1
		}
		return a.Mins - b.Mins
	})
	var out []Window
	for _, w := range in {
		out = append(out, Window{Name: w.Name, Label: w.Label, Used: w.Used, ResetsAt: w.ResetsAt})
	}
	return out
}

// Observe takes the rate-limit windows one event of an adapter's session reported, at the time it arrived, and shows
// them at once. A window replaces only the one of its name. A relay set with SetRelay gets the same windows.
func (s *Service) Observe(adapterName string, rls []adapter.RateLimit, at time.Time) {
	if !s.store(adapterName, rls, at) {
		return
	}
	if f := s.relay.Load(); f != nil {
		go (*f)(adapterName, rls)
	}
}

// SetRelay sets the call that carries each report on to the chief node.
func (s *Service) SetRelay(f func(adapterName string, rls []adapter.RateLimit)) { s.relay.Store(&f) }

// store keeps the windows and wakes the readers; false when this node reads no limits for the adapter.
func (s *Service) store(adapterName string, rls []adapter.RateLimit, at time.Time) bool {
	if s.off || len(rls) == 0 || len(s.byAdpt[adapterName]) == 0 {
		return false
	}
	s.mu.Lock()
	o := s.obs[adapterName]
	if o == nil {
		o = &adapter.Observed{}
		s.obs[adapterName] = o
	}
	for _, rl := range rls {
		replaced := false
		for i := range o.Windows {
			if o.Windows[i].Window == rl.Window {
				o.Windows[i], replaced = rl, true
			}
		}
		if !replaced {
			o.Windows = append(o.Windows, rl)
		}
	}
	if at.After(o.At) {
		o.At = at
	}
	if s.path != "" {
		_ = atomicfile.WriteJSON(s.path, s.obs, 0o600)
	}
	s.mu.Unlock()
	for _, tool := range s.byAdpt[adapterName] {
		s.r.Refresh(tool)
	}
	return true
}

// observed returns a copy of what the adapter's sessions reported so far.
func (s *Service) observed(adapterName string) adapter.Observed {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.obs[adapterName]
	if o == nil {
		return adapter.Observed{}
	}
	return adapter.Observed{Windows: append([]adapter.RateLimit(nil), o.Windows...), At: o.At, Stale: time.Since(o.At) >= s.r.every}
}

func (s *Service) Register(srv *serve.Server) {
	srv.HandleStream("usage", s.handle)
	srv.Handle("usage.observe", s.observeHandler)
}

// observeHandler stores the windows a peer node's session reported, as of now, and does not relay them on.
func (s *Service) observeHandler(_ context.Context, req serve.Request) (any, error) {
	var p struct {
		Adapter string `json:"adapter"`
		Windows []struct {
			Window   string  `json:"window"`
			Used     float64 `json:"used"`
			ResetsAt int64   `json:"resets_at"`
		} `json:"windows"`
	}
	if json.Unmarshal(req.Params, &p) != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `usage.observe params are {"adapter", "windows": [{"window", "used", "resets_at"}]}`}
	}
	var rls []adapter.RateLimit
	for _, w := range p.Windows {
		rls = append(rls, adapter.RateLimit{Window: w.Window, Used: w.Used, ResetsAt: w.ResetsAt})
	}
	s.store(p.Adapter, rls, time.Now())
	return struct{}{}, nil
}

func (s *Service) Close(context.Context) error { return nil }

// SetWake gives the reader the call that asks the scheduler for a round now.
func (s *Service) SetWake(f func()) { s.r.wake = f }

// Job is the usage read: every interval while a usage request watches, and nothing is read otherwise.
func (s *Service) Job() schedule.Job {
	return schedule.Job{Name: "usage", Every: s.r.every, Run: s.r.Run}
}

// Result is the answer of the usage method.
type Result struct {
	Tools []Reading `json:"tools"`
}

func (s *Service) handle(ctx context.Context, req serve.Request, st *serve.Stream) (any, error) {
	var p struct {
		Follow bool `json:"follow"`
	}
	if len(req.Params) > 0 && string(req.Params) != "null" && json.Unmarshal(req.Params, &p) != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `usage params are {"follow": true}`}
	}
	if p.Follow {
		s.r.addFollower(1)
		defer s.r.addFollower(-1)
	}
	for {
		changed := s.r.Watch()
		sctx, cancel := context.WithTimeout(ctx, snapshotWait)
		res := Result{s.r.snapshot(sctx, !p.Follow)}
		cancel()
		if !p.Follow {
			return res, nil
		}
		if err := st.Event(res); err != nil {
			return nil, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-st.Done():
			return nil, nil
		case <-changed:
		}
	}
}
