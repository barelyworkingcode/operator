package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/topic"
)

// An open topic is only closed by an explicit close: op topic done, the page's Mark done or the PM's own
// close. A worker that ends, a release notice, a restart or a failed resume never closes it. While it is
// open its members can be stopped or killed without closing it.
//
// Record states: open and done. open -> done is closeTopic: it sets ClosedAt, clears ReopenedAt and sets
// PendingReap only when the close left nodes whose containers it could not remove; it never clears the list.
// retryPendingReaps removes an entry, for done records only, on success, not_found or reapTTL after ClosedAt.
// done -> open is topicReopen (clears ClosedAt, sets ReopenedAt, resumes the PM) or bind (clears ClosedAt, sets
// no ReopenedAt, resumes no PM); neither touches PendingReap.

// TopicStopParams are the params of topic.stop: a coordinator asks the serving node to stop one worker it bound.
type TopicStopParams struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TopicBindParams are the params of topic.bind: a coordinator binds a worker it started here to its topic.
type TopicBindParams struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// TopicBindResult is the answer of topic.bind.
type TopicBindResult struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Bound bool   `json:"bound"`
}

// topicStopper is the node boundary of the explicit close for a worker on another node; mesh.Service implements it.
type topicStopper interface {
	StopTopicParticipant(context.Context, string, TopicStopParams) (StopResult, error)
	ReapTopicParticipant(context.Context, string, TopicReapParams) (TopicReapResult, error)
}

// closingTopics holds the topics whose close is running, keyed by state folder and id.
var closingTopics sync.Map

func closingKey(m *Manager, id string) string { return m.stateDir() + "\x00" + id }

func (m *Manager) registerTopicLifecycle(srv *serve.Server) {
	srv.Handle("topic.bind", m.rememberBinding(m.topicBind))
	srv.Handle("topic.stop", m.auditedRemoteStop(m.topicStop))
	srv.Handle("topic.reap", m.topicReap)
}

func topicClosingError(id string) error {
	return &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("topic %s is closing; retry after it finishes", id)}
}

// ownerStopAllowed identifies the proved local owner for the audit fallback. On the page it
// needs the relay's owner_stop, which the relay sets only for the passkey-signed owner.
func ownerStopAllowed(c protocol.Caller, ownerStop bool) bool {
	if !c.Human || c.Carrier == protocol.CarrierTailnet {
		return false
	}
	return c.Channel != protocol.ChannelPage || ownerStop
}

// TopicDoneResult reports the closed record and the members whose stop failed.
type TopicDoneResult struct {
	topic.Record
	Warnings []string `json:"warnings,omitempty"`
	// Containers are the hosts whose containers the close destroyed.
	Containers []string `json:"containers,omitempty"`
}

// closeTopic checks and reaps the topic's containers first; if any container is kept, the topic stays open
// and an error naming each container and reason is returned. Otherwise it stops remaining members and closes.
func (m *Manager) closeTopic(ctx context.Context, id, reason string, force bool) (TopicDoneResult, error) {
	s, on := m.topics()
	if !on {
		return TopicDoneResult{}, noTopicStore(m.stateDir())
	}
	cur, err := s.Get(id)
	if err != nil {
		return TopicDoneResult{}, err
	}
	if cur.Status == topic.StatusDone {
		return TopicDoneResult{Record: cur}, nil
	}
	if _, busy := closingTopics.LoadOrStore(closingKey(m, id), true); busy {
		return TopicDoneResult{}, topicClosingError(id)
	}
	defer closingTopics.Delete(closingKey(m, id))

	parts := make([]string, 0, len(cur.Participants))
	for _, part := range cur.Participants {
		parts = append(parts, part.Session)
	}
	var containers, pending, handled, warnings []string
	var kept []KeptContainer
	if m.topicReaper != nil {
		reaped, rerr := m.topicReaper.ReapTopicContainers(ctx, id, force)
		handled = reaped.Handled
		containers = reaped.Removed
		kept = append(kept, reaped.Kept...)
		warnings = append(warnings, reaped.Warnings...)
		if rerr != nil {
			return TopicDoneResult{}, &protocol.Error{
				Code:    protocol.CodeFailed,
				Message: "could not check containers of topic " + id + ": " + rerr.Error(),
			}
		}
	}
	remote, remoteWarnings, remotePending, remoteKept := m.reapRemoteContainers(ctx, id, parts, handled, force)
	containers = append(containers, remote...)
	warnings = append(warnings, remoteWarnings...)
	pending = append(pending, remotePending...)
	kept = append(kept, remoteKept...)
	if len(kept) > 0 {
		reasons := make([]string, len(kept))
		for i, k := range kept {
			reasons[i] = k.Host + ": " + k.Reason
		}
		return TopicDoneResult{}, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: strings.Join(reasons, "; "),
			Hint:    "run: op topic done " + id + " --force",
		}
	}

	left := m.stopTopicMembers(ctx, cur, remotePending)
	for _, target := range left {
		warning := "could not stop " + target
		warnings = append(warnings, warning)
		m.log("", "topic.done", "warn", warning, "", nil)
	}
	rec, err := s.Update(id, func(r *topic.Record) {
		r.WaitingOnOwner = false
		if r.Status != topic.StatusDone {
			r.Status, r.ClosedAt, r.ReopenedAt = topic.StatusDone, time.Now().UTC(), time.Time{}
			if reason == "operator" { // topic.done; a failed create closes with another reason and stays unbumped
				r.BumpedAt = r.ClosedAt
			}
		}
		if len(pending) > 0 {
			r.PendingReap = pending
		}
	})
	if err != nil {
		return TopicDoneResult{}, err
	}
	m.unbindAll(id)
	m.log("", "topic.done", "info", fmt.Sprintf("topic %s done (%s)", id, reason), "", nil)
	return TopicDoneResult{Record: rec, Warnings: warnings, Containers: containers}, nil
}

// stopTopicMembers stops the workers bound to rec, those a coordinator listed on other nodes, then its PM. It
// returns the targets it could not stop. A session that already ended, or is gone, counts as stopped.
// Hosts in skipHosts were already unreachable during container reap and are recorded in pending_reap.
func (m *Manager) stopTopicMembers(ctx context.Context, rec topic.Record, skipHosts []string) []string {
	var left []string
	by := askerOf(ctx)
	if recs, err := m.List(); err == nil {
		for _, r := range recs {
			if r.Meta().Topic != rec.ID || r.Meta().LeadOf != "" || r.Name() == rec.Lead {
				continue
			}
			name := r.Name()
			if err := m.stopMemberAudited(ctx, by, rec.ID, name, func() error { _, err := m.stopSession(ctx, name, ""); return err }); err != nil {
				left = append(left, m.nodeName()+"/"+name)
			}
		}
	} else {
		left = append(left, "the sessions of "+m.nodeName())
	}
	node := m.nodeName() + "/"
	for _, part := range rec.Participants {
		if strings.HasPrefix(part.Session, node) {
			continue
		}
		if host, _, ok := strings.Cut(part.Session, "/"); ok && slices.Contains(skipHosts, host) {
			continue
		}
		if !m.stopRemoteMember(ctx, rec.ID, part.Session) {
			left = append(left, part.Session)
		}
	}
	if err := m.stopMemberAudited(ctx, by, rec.ID, rec.Lead, func() error { return m.stopLead(ctx, rec) }); err != nil {
		left = append(left, m.nodeName()+"/"+rec.Lead)
	}
	return left
}

// stopRemoteMember asks the node serving "<host>/<name>" to stop it. A worker its node no longer has is stopped.
func (m *Manager) stopRemoteMember(ctx context.Context, id, target string) bool {
	host, name, ok := strings.Cut(target, "/")
	if !ok {
		return false
	}
	m.notices.mu.Lock()
	stopper, has := m.notices.peers.(topicStopper)
	m.notices.mu.Unlock()
	if !has {
		return false
	}
	_, err := stopper.StopTopicParticipant(ctx, host, TopicStopParams{ID: id, Name: name})
	var perr *protocol.Error
	if errors.As(err, &perr) && perr.Code == protocol.CodeNotFound {
		return true
	}
	if err != nil {
		m.log(name, "topic.stop", "warn", fmt.Sprintf("cannot stop %s for topic %s", target, id), "", err)
	}
	return err == nil || peerUnreachable(err) // an unreachable node is recorded in pending_reap by the reap that follows
}

// coordinatorOf is the node that coordinates a topic: a topic.bind or topic.stop comes from it, read from the proved caller.
func coordinatorOf(c protocol.Caller) (string, error) {
	if c.HostNode() && c.Session == "" && c.Device != "" {
		return strings.TrimPrefix(c.Device, "op-"), nil
	}
	if !c.Remote() || c.Node == "" ||
		!c.Privileged() {
		return "", &protocol.Error{Code: protocol.CodeForbidden, Message: "only the node that coordinates this topic may do this"}
	}
	return c.Node, nil
}

func (m *Manager) topicBind(_ context.Context, req serve.Request) (any, error) {
	var p TopicBindParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" || p.Name == "" {
		return nil, badParams(`topic.bind params are {"id", "name"}`)
	}
	node, err := coordinatorOf(req.Caller)
	if err != nil {
		return nil, err
	}
	rec, _, err := m.Lookup(p.Name)
	meta := Meta{}
	if err == nil {
		meta = rec.Meta()
	}
	if err != nil || isChiefRecord(rec) || rec.Status().State.Ended() || meta.TopicReplyNode != node {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("no running worker %s that %s started on this node", p.Name, node)}
	}
	if meta.Topic != "" && meta.Topic != p.ID {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: fmt.Sprintf("worker %s is bound to another topic", p.Name)}
	}
	if err := rec.updateMeta(func(mt *Meta) { mt.Topic = p.ID }); err != nil {
		return nil, topicFailed(err)
	}
	return TopicBindResult{ID: p.ID, Name: p.Name, Bound: true}, nil
}

// topicStop stops a worker for its coordinator's explicit close and unbinds it, as a local close does: the reply
// route to the coordinator stays, so a resumed worker still reports to the reopened topic. It is no stop bypass: the
// worker must be bound to that topic by the same node that asks.
func (m *Manager) topicStop(ctx context.Context, req serve.Request) (any, error) {
	var p TopicStopParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" || p.Name == "" {
		return nil, badParams(`topic.stop params are {"id", "name"}`)
	}
	node, err := coordinatorOf(req.Caller)
	if err != nil {
		return nil, err
	}
	rec, _, err := m.Lookup(p.Name)
	if err != nil || rec.Meta().Topic == "" {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("worker %s is not bound to a topic on this node", p.Name)}
	}
	if meta := rec.Meta(); meta.Topic != p.ID || meta.TopicReplyNode != node || meta.LeadOf != "" {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: fmt.Sprintf("worker %s is not bound to topic %s by %s", p.Name, p.ID, node)}
	}
	res, err := m.stopSession(ctx, p.Name, req.Trace)
	if err != nil {
		return nil, err
	}
	if err := rec.updateMeta(func(mt *Meta) { mt.Topic = "" }); err != nil {
		return nil, topicFailed(err)
	}
	return res, nil
}
