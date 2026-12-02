package usage

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/schedule"
	"barelyworkingcode/operator/internal/serve"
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

	mu  sync.Mutex
	obs map[string]*adapter.Observed // per adapter name, in memory only
}

// NewService reads every known tool whose adapter offers a rate-limit reader. With OP_USAGE_POLL=off no source runs:
// every tool answers with no windows and nothing is logged.
func NewService(logger telemetry.Logger) *Service {
	s := &Service{obs: map[string]*adapter.Observed{}, byAdpt: map[string][]string{}, off: os.Getenv(pollEnv) == "off"}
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
				wins, at, err := rr.ReadLimits(ctx, s.observed(adapterName))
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
	var out []Window
	for _, w := range in {
		out = append(out, Window{Name: w.Name, Label: w.Label, Used: w.Used, ResetsAt: w.ResetsAt})
	}
	return out
}

// Observe takes the rate-limit windows one event of an adapter's session reported, at the time it arrived, and shows
// them at once. A window replaces only the one of its name.
func (s *Service) Observe(adapterName string, rls []adapter.RateLimit, at time.Time) {
	if s.off || len(rls) == 0 || len(s.byAdpt[adapterName]) == 0 {
		return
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
	s.mu.Unlock()
	for _, tool := range s.byAdpt[adapterName] {
		s.r.Refresh(tool)
	}
}

// observed returns a copy of what the adapter's sessions reported so far.
func (s *Service) observed(adapterName string) adapter.Observed {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.obs[adapterName]
	if o == nil {
		return adapter.Observed{}
	}
	return adapter.Observed{Windows: append([]adapter.RateLimit(nil), o.Windows...), At: o.At}
}

func (s *Service) Register(srv *serve.Server) { srv.HandleStream("usage", s.handle) }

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
