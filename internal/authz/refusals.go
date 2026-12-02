package authz

import (
	"strings"
	"time"
)

const refusalRing = 100

// Entry is one refused request, as the page lists it.
type Entry struct {
	At        string `json:"at"`
	Caller    string `json:"caller"`
	Method    string `json:"method"`
	Target    string `json:"target"`
	Outcome   string `json:"outcome"`
	HandledAt string `json:"handled_at,omitempty"` // set when the node later allowed the same method and target
}

func (m *Manager) remember(at time.Time, role, session, method, target, outcome string) {
	caller := strings.TrimSpace(role + " " + session)
	e := Entry{At: at.UTC().Format(time.RFC3339), Caller: caller, Method: method, Target: target, Outcome: outcome}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.refusals) == refusalRing {
		m.refusals = m.refusals[1:]
	}
	m.refusals = append(m.refusals, e)
}

// settle stamps every unhandled refusal of method and target as handled. The ring holds 100 entries,
// so a scan on each allowed request is cheap and needs no state beside the ring.
func (m *Manager) settle(at time.Time, method, target string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stamp := at.UTC().Format(time.RFC3339)
	for i := range m.refusals {
		e := &m.refusals[i]
		if e.HandledAt == "" && e.Method == method && e.Target == target {
			e.HandledAt = stamp
		}
	}
}

// Refusals returns the remembered entries, newest first. They live in memory and end with the node.
func (m *Manager) Refusals() []Entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Entry, len(m.refusals))
	for i, e := range m.refusals {
		out[len(out)-1-i] = e
	}
	return out
}
