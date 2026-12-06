package session

import (
	"barelyworkingcode/operator/internal/protocol"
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
	if t.Lead != "" {
		lead, _, err := m.Lookup(t.Lead)
		if err == nil && !lead.Status().State.Ended() {
			return lead, nil
		}
	}
	return nil, &protocol.Error{Code: protocol.CodeSessionExited,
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
		if meta.LastTopic != "" || meta.TopicReplyNode != "" || meta.Lead != "" {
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

func unresolvedTopicError(name string, meta Meta) *protocol.Error {
	msg := "cannot resolve topic for worker " + name + ", so the message was not delivered to chief"
	if meta.LastTopic != "" {
		msg = "worker " + name + " is no longer bound to topic " + meta.LastTopic + ", so the message was not delivered to chief"
	}
	lead := meta.Lead
	if lead == "" && meta.LastTopic != "" {
		lead = leadName(meta.LastTopic)
	}
	hint := "check your topic binding, or ask your operator to check the topic"
	if lead != "" {
		target := lead
		if meta.TopicReplyNode != "" {
			target = meta.TopicReplyNode + "/" + lead
		}
		hint = "run: op send " + target + ` "…"`
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: msg, Hint: hint}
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
				return nil, nil, &protocol.Error{Code: protocol.CodeSessionExited, Message: "topic " + lead.Meta().LeadOf + "'s PM is unavailable, so the message was not delivered", Hint: "run: op topic show " + lead.Meta().LeadOf}
			}
			return rec, run, nil
		}
	}
	return m.lookupTarget(name)
}
