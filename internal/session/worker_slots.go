package session

import "context"

type SlotGate interface {
	Admit(context.Context) (release func(), err error)
}

func (m *Manager) SetSlotGate(g SlotGate) { m.slotGate = g }

func (m *Manager) LiveHostWorkers() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, e := range m.entries {
		if e.rec.Meta().Role != SessionRoleChief && !e.rec.Status().State.Ended() {
			n++
		}
	}
	return n
}
