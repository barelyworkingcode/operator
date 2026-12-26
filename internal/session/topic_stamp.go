package session

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/topic"
)

// stampMu serializes message stamping and explicit moves.
var stampMu sync.Mutex

// Topic bindings determine reach between workers (authz.TopicView, TopicOf). Nothing
// here takes a topic from a caller as proof: the checks below read the caller the node proved, and the
// node's own binding, never a flag or a body.

// topics is the store, false when the store cannot be opened.
func (m *Manager) topics() (*topic.Store, bool) {
	dir := m.stateDir()
	s, err := topic.Open(dir)
	if err != nil {
		m.log("", "topic.open", "error", "cannot open the topic store", "", err)
		return nil, false
	}
	return s, true
}

// localOperatorOrChief is true for a caller that may move a worker into a topic: the operator or a
// chief of this node. A peer on the tailnet never is.
func localOperatorOrChief(c protocol.Caller) bool {
	if c.Carrier == protocol.CarrierTailnet {
		return false
	}
	return c.Privileged()
}

func isChiefRecord(rec *Record) bool { return rec.Meta().Role == SessionRoleChief }

// moveRequest checks a topic named by a flag: who may name one, and that it exists. It returns the id.
func (m *Manager) moveRequest(c protocol.Caller, id string) (string, error) {
	if !localOperatorOrChief(c) {
		return "", &protocol.Error{
			Code:    protocol.CodeForbidden,
			Message: "only the operator or a chief on this node may move a session to a topic",
			Hint:    "ask your operator: op ask \"…\"",
		}
	}
	s, err := m.topicStore()
	if err != nil {
		return "", err
	}
	if _, closing := closingTopics.Load(closingKey(m, id)); closing {
		return "", topicClosingError(id)
	}
	if _, err := s.Get(id); err != nil {
		if errors.Is(err, topic.ErrNotFound) {
			return "", noTopic(id)
		}
		return "", topicFailed(err)
	}
	return id, nil
}

// startTopic is the check of op start --topic, made before the session is launched.
func (m *Manager) startTopic(c protocol.Caller, p StartParams) (string, error) {
	if p.Topic == "" {
		return "", nil
	}
	return m.moveRequest(c, p.Topic)
}

// openStartTopic inherits only the calling PM's topic; unbound starts stay in main/general.
func (m *Manager) openStartTopic(c protocol.Caller, role string) string {
	if !localOperatorOrChief(c) || role == SessionRoleChief {
		return ""
	}
	return m.leadTopicOf(c)
}

// stampTopic returns the topic the node writes on a message to rec. Only the node writes it: p.Topic is
// read for who asked to move a worker, and the body is never read.
func (m *Manager) stampTopic(rec *Record, c protocol.Caller, p *SendParams) (string, error) {
	stampMu.Lock()
	defer stampMu.Unlock()
	if p.Topic != "" {
		return m.stampMove(rec, c, p.Topic)
	}
	s, on := m.topics()
	if !on {
		return "", nil
	}
	if id := rec.Meta().LeadOf; id != "" {
		m.touchTopic(s, id, nil)
		return id, nil
	}
	if c.Carrier == protocol.CarrierTailnet {
		return m.peerWorkerTopic(s, c)
	}
	if c.Session != "" {
		if sender, _, err := m.Lookup(c.Session); err == nil && sender.Meta().LeadOf != "" {
			m.touchTopic(s, sender.Meta().LeadOf, nil)
			return sender.Meta().LeadOf, nil
		}
	}
	target := isChiefRecord(rec)
	switch {
	case c.Role == protocol.RoleWorker && c.Session != "" && c.Node != protocol.NodeUnknown:
		sender, _, err := m.Lookup(c.Session)
		if err != nil {
			return "", nil
		}
		id := sender.Meta().Topic
		if id != "" {
			if _, err := s.Get(id); err != nil {
				id = ""
			}
		}
		if id == "" {
			return "", nil
		}
		m.touchTopic(s, id, sender)
		return id, nil
	case c.Privileged() && !target:
		id := rec.Meta().Topic
		if id == "" {
			return "", nil
		}
		m.touchTopic(s, id, rec)
		return id, nil
	}
	return "", nil
}

func (m *Manager) peerWorkerTopic(s *topic.Store, c protocol.Caller) (string, error) {
	if c.Role != protocol.RoleWorker || c.Session == "" {
		return "", nil
	}
	id, err := m.peerTopic(s, tailnetSender(c))
	if err == nil && id != "" {
		m.touchTopic(s, id, nil)
	}
	return id, err
}

// stampMove is rules 3 and 5: the flag names a topic. A chief target gets the operator's label; a worker
// target moves into it.
func (m *Manager) stampMove(rec *Record, c protocol.Caller, id string) (string, error) {
	id, err := m.moveRequest(c, id)
	if err != nil {
		return "", err
	}
	s, _ := m.topics()
	if m.workerLeads(rec, id) {
		m.touchTopic(s, id, nil)
		return id, nil
	}
	if isChiefRecord(rec) {
		if !c.Human {
			return "", badParams("--topic moves a worker; %s is a chief", rec.Name())
		}
		m.touchTopic(s, id, nil)
		return id, nil
	}
	if err := m.bind(rec, id); err != nil {
		return "", &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot move %s to topic %s: %v", rec.Name(), id, err), Hint: "run: op topic show " + id}
	}
	m.touchTopic(s, id, rec)
	return id, nil
}

// touchTopic stamps the time of a message on the topic, and adds the worker (rec) as a participant.
func (m *Manager) touchTopic(s *topic.Store, id string, rec *Record) {
	var p topic.Participant
	if rec != nil && !isChiefRecord(rec) {
		p = m.participantOf(rec)
	}
	if err := s.Touch(id, p, time.Now().UTC()); err != nil && !errors.Is(err, topic.ErrNotFound) {
		m.log("", "topic.touch", "error", "cannot stamp topic "+id, "", err)
	}
}

func (m *Manager) participantOf(rec *Record) topic.Participant {
	ar, _ := agentRecordOf(rec.Dir())
	return topic.Participant{Session: m.nodeName() + "/" + rec.Name(), Harness: rec.Meta().Tool, Agent: ar.Name}
}

// bind makes id the one current topic of the worker rec, adds it as a participant, and reopens a done topic.
// The topic it leaves stays open.
func (m *Manager) bind(rec *Record, id string) error {
	s, on := m.topics()
	if !on {
		return nil
	}
	if _, closing := closingTopics.Load(closingKey(m, id)); closing {
		return topicClosingError(id)
	}
	if _, err := s.Update(id, func(r *topic.Record) {
		if r.Status == topic.StatusDone {
			r.Status, r.ClosedAt = topic.StatusOpen, time.Time{}
		}
	}); err != nil {
		return err
	}
	if err := s.Touch(id, m.participantOf(rec), time.Time{}); err != nil {
		return err
	}
	if mt := rec.Meta(); mt.Topic == id && mt.LastTopic == id {
		return nil
	}
	return rec.updateMeta(func(mt *Meta) { mt.Topic, mt.LastTopic = id, id })
}

// unbindAll takes the topic off every session that holds it.
func (m *Manager) unbindAll(id string) {
	recs, err := m.List()
	if err != nil {
		m.log("", "topic.unbind", "error", "cannot list sessions to unbind topic "+id, "", err)
		return
	}
	for _, rec := range recs {
		if rec.Meta().Topic != id {
			continue
		}
		if err := rec.updateMeta(func(mt *Meta) { mt.Topic = "" }); err != nil {
			m.log(rec.Name(), "topic.unbind", "error", "cannot unbind "+rec.Name()+" from "+id, "", err)
		}
	}
}

// retainOwnerWait reads current questions while the caller holds rec.mu.
func (m *Manager) retainOwnerWait(rec *Record) {
	id := rec.Meta().Topic
	if id == "" || isChiefRecord(rec) || len(rec.pendingLocked()) == 0 {
		return
	}
	s, on := m.topics()
	if !on {
		return
	}
	if _, err := s.Update(id, func(t *topic.Record) {
		if t.Status == topic.StatusOpen {
			t.WaitingOnOwner = true
		}
	}); err != nil {
		m.log(rec.Name(), "topic.wait", "error", "cannot retain owner wait for topic "+id, "", err)
	}
}
