package session

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/schedule"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/topic"
)

const defaultReapTTL = 7 * 24 * time.Hour

func reapTTLFromEnv() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("OP_TOPIC_REAP_TTL")); err == nil && d > 0 {
		return d
	}
	return defaultReapTTL
}

// TopicReapParams are the params of topic.reap: a coordinator asks the node that serves its topic's containers to destroy them.
type TopicReapParams struct {
	ID    string `json:"id"`
	Force bool   `json:"force,omitempty"`
}

// TopicReapResult is the answer of topic.reap: the hosts destroyed, any kept, and what the close must tell its caller.
type TopicReapResult struct {
	ID       string          `json:"id"`
	Removed  []string        `json:"removed"`
	Warnings []string        `json:"warnings"`
	Kept     []KeptContainer `json:"kept,omitempty"`
}

// topicReap destroys this node's containers for a topic. Only the node that coordinates the topic may ask.
func (m *Manager) topicReap(ctx context.Context, req serve.Request) (any, error) {
	var p TopicReapParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" {
		return nil, badParams(`topic.reap params are {"id"}`)
	}
	if _, err := coordinatorOf(req.Caller); err != nil {
		return nil, err
	}
	if req.Caller.HostNode() {
		if err := m.reapBoundTo(req.Caller, p.ID); err != nil {
			return nil, err
		}
	}
	res := TopicReapResult{ID: p.ID, Removed: []string{}, Warnings: []string{}}
	if m.topicReaper == nil {
		return res, nil
	}
	reaped, err := m.topicReaper.ReapTopicContainers(ctx, p.ID, p.Force)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
	}
	if reaped.Removed != nil {
		res.Removed = reaped.Removed
	}
	if reaped.Warnings != nil {
		res.Warnings = reaped.Warnings
	}
	if len(reaped.Kept) > 0 {
		res.Kept = reaped.Kept
	}
	return res, nil
}

// reapRemoteContainers asks each other node that holds a worker of the topic to destroy its containers for it.
func (m *Manager) reapRemoteContainers(ctx context.Context, id string, participants, skip []string, force bool) (removed, warnings, pending []string, kept []KeptContainer) {
	m.notices.mu.Lock()
	reaper, has := m.notices.peers.(topicStopper)
	m.notices.mu.Unlock()
	seen := map[string]bool{m.nodeName(): true}
	for _, h := range skip {
		seen[h] = true
	}
	for _, target := range participants {
		host, _, ok := strings.Cut(target, "/")
		if !ok || seen[host] {
			continue
		}
		seen[host] = true
		if !has {
			pending = append(pending, host)
			continue
		}
		res, err := reaper.ReapTopicParticipant(ctx, host, TopicReapParams{ID: id, Force: force})
		if perr, isProto := err.(*protocol.Error); isProto && perr.Code == protocol.CodeNotFound {
			continue
		}
		if err != nil {
			m.log("", "topic.reap", "warn", "could not reach "+host+" to remove containers of topic "+id+"; retrying", "", err)
			if peerUnreachable(err) {
				pending = append(pending, host)
			} else {
				warnings = append(warnings, "could not remove containers of topic "+id+" on "+host+": "+err.Error())
			}
			continue
		}
		for _, h := range res.Removed {
			m.cleanPeerWorker(h)
			removed = append(removed, host+"/"+h)
		}
		for _, k := range res.Kept {
			kept = append(kept, KeptContainer{Host: host + "/" + k.Host, Reason: k.Reason})
		}
		warnings = append(warnings, res.Warnings...)
	}
	return removed, warnings, pending, kept
}

// peerUnreachable is true for an error that means the peer was not reached: dialPeer's "does not answer" or a broken transport. An answer from the peer, even a refusal, is not.
func peerUnreachable(err error) bool {
	var perr *protocol.Error
	if !errors.As(err, &perr) {
		return true
	}
	return perr.Code == protocol.CodeFailed && strings.Contains(perr.Message, "does not answer")
}

// jobCtx is the context of one run of a session job: it ends when the manager closes. ok is false once it has.
func (m *Manager) jobCtx(parent context.Context) (ctx context.Context, cancel context.CancelFunc, ok bool) {
	stop := m.stopSignal()
	select {
	case <-stop:
		return nil, nil, false
	default:
	}
	ctx, cancel = m.cancelOnStop(parent, stop)
	return ctx, cancel, true
}

// stopSignal is the channel Close ends; it exists from first use.
func (m *Manager) stopSignal() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.noLiveStop == nil {
		m.noLiveStop = make(chan struct{})
	}
	return m.noLiveStop
}

// cancelOnStop is a child of parent that also ends when stop closes.
func (m *Manager) cancelOnStop(parent context.Context, stop <-chan struct{}) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// SetWake gives the manager the call that asks the node's scheduler to run a job now.
func (m *Manager) SetWake(f func(name string)) {
	m.mu.Lock()
	m.wake = f
	m.mu.Unlock()
}

func (m *Manager) wakeJob(name string) {
	m.mu.Lock()
	f := m.wake
	m.mu.Unlock()
	if f != nil {
		f(name)
	}
}

// Jobs are the manager's repeating work: the retry of removals a close left pending, the retry of
// topic replies, and the chief watch. Each run ends when the manager closes.
func (m *Manager) Jobs() []schedule.Job {
	run := func(fn func(ctx context.Context)) func(context.Context) error {
		return func(ctx context.Context) error {
			ctx, cancel, ok := m.jobCtx(ctx)
			if !ok {
				return nil
			}
			defer cancel()
			fn(ctx)
			return nil
		}
	}
	last := time.Now()
	return []schedule.Job{
		{Name: "reap", Every: 2 * time.Minute, Run: run(m.retryPendingReaps)},
		{Name: "replies", Every: 2 * time.Minute, Run: run(m.retryReplies)},
		{Name: "watch", Every: minWatchTime, Run: run(func(ctx context.Context) { m.watchPass(ctx, &last) })},
	}
}

// retryPendingReaps drops entries older than reapTTL, then retries the rest. An entry goes on success or not_found and stays on failure.
func (m *Manager) retryPendingReaps(ctx context.Context) {
	s, on := m.topics()
	if !on {
		return
	}
	recs, err := s.List()
	if err != nil {
		return
	}
	for _, rec := range recs {
		if rec.Status != topic.StatusDone || len(rec.PendingReap) == 0 {
			continue
		}
		if _, closing := closingTopics.Load(closingKey(m, rec.ID)); closing {
			continue
		}
		var finished []string
		for _, node := range rec.PendingReap {
			if ctx.Err() != nil {
				return
			}
			if time.Since(rec.ClosedAt) > m.reapTTL {
				m.log("", "topic.reap", "warn", "gave up removing containers of topic "+rec.ID+" on "+node+": host never returned", "", nil)
				finished = append(finished, node)
			} else if m.reapPending(ctx, rec.ID, node) {
				finished = append(finished, node)
			}
		}
		if len(finished) == 0 {
			continue
		}
		if _, err := s.Update(rec.ID, func(r *topic.Record) {
			r.PendingReap = slices.DeleteFunc(r.PendingReap, func(n string) bool { return slices.Contains(finished, n) })
			if len(r.PendingReap) == 0 {
				r.PendingReap = nil
			}
		}); err != nil {
			m.log("", "topic.reap", "error", "cannot update pending removal of topic "+rec.ID, "", err)
		}
	}
}

// reapPending tries one removal and reports whether the entry is finished.
func (m *Manager) reapPending(ctx context.Context, id, node string) bool {
	if m.topicReaper == nil {
		if node == m.nodeName() {
			return true
		}
	} else {
		res, err := m.topicReaper.ReapTopicContainers(ctx, id, false)
		if node == m.nodeName() {
			return err == nil && len(res.Kept) == 0
		}
		if slices.Contains(res.Handled, node) {
			return err == nil && !slices.ContainsFunc(res.Kept, func(k KeptContainer) bool { return k.Host == node })
		}
	}
	m.notices.mu.Lock()
	reaper, has := m.notices.peers.(topicStopper)
	m.notices.mu.Unlock()
	if !has {
		return false
	}
	res, err := reaper.ReapTopicParticipant(ctx, node, TopicReapParams{ID: id, Force: false})
	if err == nil {
		for _, h := range res.Removed {
			m.cleanPeerWorker(h)
		}
		return len(res.Kept) == 0
	}
	var perr *protocol.Error
	return errors.As(err, &perr) && perr.Code == protocol.CodeNotFound
}

// reapBoundTo refuses a host node's reap unless a record on this node names the topic and every such record was
// bound by that host node: it may reap only the topics it coordinates here.
func (m *Manager) reapBoundTo(c protocol.Caller, id string) error {
	node, err := coordinatorOf(c)
	if err != nil {
		return err
	}
	recs, err := m.List()
	if err != nil {
		return topicFailed(err)
	}
	found := false
	for _, r := range recs {
		meta := r.Meta()
		if meta.Topic != id && meta.LastTopic != id {
			continue
		}
		if meta.TopicReplyNode != node {
			found = false
			break
		}
		found = true
	}
	if !found {
		return &protocol.Error{Code: protocol.CodeForbidden, Message: "only the node that coordinates this topic may do this"}
	}
	return nil
}
