package session

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/topic"
)

// chiefFor resolves only the chief alias, using the node's binding.
func (m *Manager) chiefFor(c protocol.Caller, explicit string) (*Record, error) {
	s, on := m.topics()
	if !on {
		if c.Role == protocol.RoleWorker || explicit != "" {
			return nil, noTopicStore(m.stateDir())
		}
		return nil, nil
	}
	if explicit != "" && !localOwner(c) {
		// Only the owner wakes a PM: any other caller naming a topic whose PM is not live is refused here, before
		// the alias falls back to root; a worker may not name a topic at all.
		if c.Role == protocol.RoleWorker {
			_, err := m.moveRequest(c, explicit)
			return nil, err
		}
		if t, err := s.Get(explicit); err == nil && m.liveLead(t) == nil {
			return nil, pmUnavailable(explicit)
		}
	}
	id, err := m.callerTopic(c, explicit)
	if err != nil || id == "" {
		return nil, err
	}
	t, err := s.Get(id)
	if err != nil {
		return nil, m.missingTopic(c, id)
	}
	if t.Lead == "" && explicit == "" {
		return nil, nil
	}
	if lead := m.liveLead(t); lead != nil {
		return lead, nil
	}
	if explicit != "" && localOwner(c) && t.Status == topic.StatusOpen {
		if lead, err := m.wakeLead(c, s, id); lead != nil || err != nil {
			return lead, err
		}
	}
	return nil, pmUnavailable(id)
}

// liveLead is the topic's PM while its session runs, else nil.
func (m *Manager) liveLead(t topic.Record) *Record {
	if t.Lead == "" {
		return nil
	}
	lead, _, err := m.Lookup(t.Lead)
	if err != nil || lead.Status().State.Ended() {
		return nil
	}
	return lead
}

func pmUnavailable(id string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeSessionExited,
		Message: "topic " + id + "'s PM is unavailable, so the message was not delivered",
		Hint:    "run: op topic show " + id}
}

// missingTopic is the error for a topic this node does not hold. A worker that the topic's PM
// started from another node carries that node's name, so the error names it.
func (m *Manager) missingTopic(c protocol.Caller, id string) error {
	if c.Carrier != protocol.CarrierTailnet && c.Session != "" {
		if rec, _, err := m.Lookup(c.Session); err == nil {
			if meta := rec.Meta(); meta.TopicReplyNode != "" {
				node, lead := meta.TopicReplyNode, meta.Lead
				if lead == "" {
					lead = leadName(id)
				}
				return &protocol.Error{Code: protocol.CodeTopicElsewhere, Node: node,
					Message: "topic " + id + "'s PM is on " + node,
					Hint:    "run: op send " + node + "/" + lead + ` "…"`}
			}
		}
	}
	return noTopic(id)
}

func (m *Manager) callerTopic(c protocol.Caller, explicit string) (string, error) {
	if c.Carrier == protocol.CarrierTailnet {
		if c.Role != protocol.RoleWorker || c.Session == "" {
			return "", nil
		}
		if c.Topic != "" {
			return c.Topic, nil
		}
		s, on := m.topics()
		if !on {
			return "", nil
		}
		return m.peerTopic(s, tailnetSender(c))
	}
	if (c.Human || c.Internal) && c.Session == "" {
		return explicit, nil
	}
	if c.Role == protocol.RoleWorker {
		if c.Node == protocol.NodeUnknown || c.Session == "" {
			return "", unverifiedWorkerTopicError()
		}
		sender, _, err := m.Lookup(c.Session)
		if err != nil {
			return "", unverifiedWorkerTopicError()
		}
		meta := sender.Meta()
		if meta.Topic != "" {
			return meta.Topic, nil
		}
		if meta.LastTopic != "" {
			return "", unresolvedTopicError(sender.Name(), meta)
		}
	}
	return "", nil
}

func unverifiedWorkerTopicError() *protocol.Error {
	return &protocol.Error{
		Code:    protocol.CodeFailed,
		Message: "cannot resolve topic for this worker, so the message was not delivered to chief",
		Hint:    `run from a live op session, or address your PM directly: op send <node>/<pm> "…"`,
	}
}

// unresolvedTopicError is for a worker the node unbound from its topic. A remote start stamps
// TopicReplyNode and Lead on every worker, topic or not, so only LastTopic marks a topic worker.
func unresolvedTopicError(name string, meta Meta) *protocol.Error {
	target := meta.Lead
	if target == "" {
		target = leadName(meta.LastTopic)
	}
	if meta.TopicReplyNode != "" {
		target = meta.TopicReplyNode + "/" + target
	}
	return &protocol.Error{Code: protocol.CodeFailed,
		Message: "worker " + name + " is no longer bound to topic " + meta.LastTopic + ", so the message was not delivered to chief",
		Hint:    "run: op send " + target + ` "…"`}
}

func (m *Manager) peerTopic(s *topic.Store, who string) (string, error) {
	recs, err := s.List()
	if err != nil {
		return "", topicFailed(err)
	}
	id := ""
	for _, t := range recs {
		if t.Status != topic.StatusOpen {
			continue
		}
		for _, p := range t.Participants {
			if p.Session != who {
				continue
			}
			if id != "" && id != t.ID {
				return "", badParams("worker belongs to multiple open topics")
			}
			id = t.ID
		}
	}
	return id, nil
}

// resolveTarget is lookupTarget, except that the alias "chief" follows the caller's topic to its lead.
func (m *Manager) resolveTarget(c protocol.Caller, name, explicit string) (*Record, Running, error) {
	if name == ChiefAlias {
		lead, err := m.chiefFor(c, explicit)
		if err != nil {
			return nil, nil, err
		}
		if lead != nil {
			rec, run, err := m.Lookup(lead.Name())
			if err != nil {
				return nil, nil, pmUnavailable(lead.Meta().LeadOf)
			}
			return rec, run, nil
		}
	}
	return m.lookupTarget(name)
}

// localOwner is the local operator: the CLI or the page relay, never a session or a tailnet peer.
func localOwner(c protocol.Caller) bool {
	return c.Human && c.Carrier != protocol.CarrierTailnet && c.Session == ""
}

// leadWakeMu orders a wake against another wake and against a hibernate, so neither acts on a lead the other is changing.
var leadWakeMu sync.Mutex

// wakeLead makes the PM of open topic id live for the owner's send: a post's first PM starts with the post as its
// first message, from the post's author; an ended PM resumes on its conversation. Nil with no error when there is
// nothing to wake: no post row, or a PM record that is gone.
func (m *Manager) wakeLead(c protocol.Caller, s *topic.Store, id string) (*Record, error) {
	leadWakeMu.Lock()
	defer leadWakeMu.Unlock()
	if _, closing := closingTopics.Load(closingKey(m, id)); closing {
		return nil, topicClosingError(id)
	}
	t, err := s.Get(id)
	if err != nil || t.Status != topic.StatusOpen {
		return nil, nil
	}
	ctx := context.WithValue(context.Background(), askerKey{}, c)
	trace := telemetry.NewTrace()
	if t.Lead == "" {
		if _, ok := m.postRow(id); !ok {
			return nil, nil
		}
		owner := m.auditActor(c)
		out, err := m.attachLead(ctx, s, t, trace, leadOpts{InitiatedBy: &owner})
		if err != nil {
			return nil, err
		}
		lead, _, err := m.Lookup(out.Lead)
		if err != nil {
			return nil, err
		}
		m.log(lead.Name(), "topic.wake", "info", fmt.Sprintf("topic %s: post's lead %s started", id, lead.Name()), trace, nil)
		return lead, nil
	}
	lead, _, err := m.Lookup(t.Lead)
	if err != nil {
		return nil, nil
	}
	if !lead.Status().State.Ended() {
		return lead, nil
	}
	// The node resumes it for the owner: the internal caller is the actor and the owner initiated_by, as for startLead.
	internal := protocol.Caller{Carrier: "pipe", Role: protocol.RoleChief, Internal: true}
	asked := m.auditActor(c)
	ev, err := m.auditBegin(internal, id, "resume", m.nodeName()+"/"+t.Lead, nil, lead, &asked)
	if err != nil {
		return nil, err
	}
	params, _ := json.Marshal(ResumeParams{Name: t.Lead})
	_, rerr := m.resume(ctx, serve.Request{Method: "resume", Params: params, Caller: internal, Trace: trace})
	if aerr := m.auditEnd(ev, rerr); rerr == nil && aerr != nil {
		return nil, aerr
	}
	if rerr != nil {
		return nil, rerr
	}
	// The cache window that ended the lead is gone; the next turn reports a new one.
	if err := lead.Update(Event{}, func(st *Status) { st.Cache = nil }); err != nil {
		m.log(lead.Name(), "topic.wake", "error", "cannot reset the cache clock of "+lead.Name(), trace, err)
	}
	m.log(lead.Name(), "topic.wake", "info", fmt.Sprintf("topic %s: lead %s resumed", id, lead.Name()), trace, nil)
	return lead, nil
}

// postRow is the post/<id> row of a post's topic.
func (m *Manager) postRow(id string) (topic.Line, bool) {
	lines, err := topic.OpenLog(m.stateDir()).Read(id, 0, logMaxPage)
	if err != nil {
		return topic.Line{}, false
	}
	for _, ln := range lines {
		if ln.Kind == "message" && ln.ID == postID(id) {
			return ln, true
		}
	}
	return topic.Line{}, false
}
