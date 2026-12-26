package fleet

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const (
	nudgeWithin     = 10 * time.Second
	nudgeWaitWithin = 30 * time.Second

	NudgeSent    = "sent"
	NudgeOffline = "offline"
	NudgeFailed  = "failed"
)

// NudgeResult is the outcome of one config.sync sent to a peer.
type NudgeResult struct {
	Node   string `json:"node"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
	Error  string `json:"error,omitempty"`
}

// syncNow is the peer's side of a nudge: without wait it wakes the sync job and answers {};
// with wait it runs a sync round and answers {"detail": ...} or an error.
func (s *Service) syncNow(ctx context.Context, req serve.Request) (any, error) {
	var p struct {
		Wait bool `json:"wait"`
	}
	if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `config.sync params are {"wait"}`}
	}
	if !p.Wait {
		if s.o.Wake != nil {
			s.o.Wake()
		}
		return struct{}{}, nil
	}
	detail, err := s.syncOnce(ctx)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
	}
	return map[string]string{"detail": detail}, nil
}

// nudge is the local call of op node sync.
func (s *Service) nudge(ctx context.Context, req serve.Request) (any, error) {
	if err := s.pinnedPipe(req); err != nil {
		return nil, err
	}
	var p struct {
		Node string `json:"node"`
		Wait bool   `json:"wait"`
	}
	if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `config.nudge params are {"node","wait"}`}
	}
	res, err := s.nudgePeers(ctx, p.Node, p.Wait)
	if err != nil {
		return nil, err
	}
	return map[string]any{"nodes": res}, nil
}

// Nudge sends config.sync to the named online peer, or to every online peer when node is empty.
func (s *Service) Nudge(ctx context.Context, node string) ([]NudgeResult, error) {
	return s.nudgePeers(ctx, node, false)
}

// NudgeIfChief sends config.sync to every online peer when this node holds the chief role.
func (s *Service) NudgeIfChief(ctx context.Context) {
	s.mu.Lock()
	srv := s.srv
	s.mu.Unlock()
	if srv == nil || !slices.Contains(srv.NodeRoles(), protocol.NodeRoleChief) {
		return
	}
	_, _ = s.Nudge(ctx, "")
}

// ResumeAfterHandover nudges online peers once handover has resumed the chief session.
func (s *Service) ResumeAfterHandover(context.Context) error {
	go s.NudgeIfChief(context.Background())
	return nil
}

func (s *Service) nudgePeers(ctx context.Context, node string, wait bool) ([]NudgeResult, error) {
	if s.o.Peers == nil {
		return []NudgeResult{}, nil
	}
	online, err := s.o.Peers(ctx)
	if err != nil {
		online = nil
	}
	targets := online
	if node != "" {
		if !slices.Contains(online, node) {
			if s.o.Known != nil && s.o.Known(ctx, node) {
				return []NudgeResult{{Node: node, State: NudgeOffline}}, nil
			}
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "no peer named " + node, Hint: "run: op node ls"}
		}
		targets = []string{node}
	}
	out := make([]NudgeResult, len(targets))
	var wg sync.WaitGroup
	for i, name := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = s.nudgeOne(ctx, name, wait)
		}()
	}
	wg.Wait()
	return out, nil
}

func (s *Service) nudgeOne(ctx context.Context, name string, wait bool) NudgeResult {
	limit, params := nudgeWithin, any(struct{}{})
	if wait {
		limit, params = nudgeWaitWithin, map[string]bool{"wait": true}
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	conn, err := s.o.Dial.DialPeer(ctx, name)
	if err != nil {
		return NudgeResult{Node: name, State: NudgeOffline}
	}
	defer conn.Close()
	var rep struct {
		Detail string `json:"detail"`
	}
	if err := conn.Call(ctx, "config.sync", params, &rep); err != nil {
		return NudgeResult{Node: name, State: NudgeFailed, Error: err.Error()}
	}
	if wait && rep.Detail == "" {
		rep.Detail = "older peer (no report)"
	}
	return NudgeResult{Node: name, State: NudgeSent, Detail: rep.Detail}
}
