package session

import (
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/topic"
)

// afterDeliver runs once a send has been taken: the message goes in its topic's log, a worker with no topic
// joins the topic an operator or chief message carries, and a chief notes the input for its turn.
func (m *Manager) afterDeliver(rec *Record, msg Message, c protocol.Caller, to string) {
	s, on := m.topics()
	if !on {
		return
	}
	m.logMessage(rec, msg, c, to)
	if c.Role != protocol.RoleWorker { // a worker's message never binds its target into the sender's topic
		m.joinTopic(rec, msg.Topic)
	}
	if isChiefRecord(rec) {
		if msg.Topic != "" && c.Human && c.Carrier != protocol.CarrierTailnet {
			if _, err := s.Update(msg.Topic, func(t *topic.Record) { t.WaitingOnOwner = false }); err != nil {
				m.log(rec.Name(), "topic.wait", "error", "cannot clear owner wait for topic "+msg.Topic, "", err)
			}
		}
		m.noteChiefInput(rec, msg.Topic)
	}
}
