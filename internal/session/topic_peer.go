package session

import (
	"errors"

	"barelyworkingcode/operator/internal/topic"
)

// BoundTopic is authz.TopicView: the topic the node recorded for the named session, ended or not.
func (m *Manager) BoundTopic(name string) string {
	rec, _, err := m.Lookup(name)
	if err != nil {
		return ""
	}
	return rec.Meta().Topic
}

// TopicOf is authz.TopicView: the open topic the node bound to the live session with this guid. It reads
// the node's own record, so a caller's name, flag or body never reaches it.
func (m *Manager) TopicOf(guid string) string {
	s, on := m.topics()
	if !on || guid == "" {
		return ""
	}
	recs, err := m.List()
	if err != nil {
		return ""
	}
	for _, rec := range recs {
		meta := rec.Meta()
		if meta.GUID != guid {
			continue
		}
		if meta.Topic == "" || rec.Status().State.Ended() {
			return ""
		}
		t, err := s.Get(meta.Topic)
		if errors.Is(err, topic.ErrNotFound) && meta.TopicReplyNode != "" {
			// The coordinator owns the record and binds this node's worker to it; the close unbinds it.
			return meta.Topic
		}
		if err != nil || t.Status != topic.StatusOpen {
			return ""
		}
		return meta.Topic
	}
	return ""
}
