package session

// BusySession is a session that a restart would cut off.
type BusySession = struct{ Name, State string }

// BusySnapshot is the sessions a restart would cut off, and the count of open questions. The
// types are aliases of unnamed structs so that internal/node can ask for them through its own
// interface without importing this package.
type BusySnapshot = struct {
	Sessions  []struct{ Name, State string }
	Questions int
}

// Busy reads the records this node holds: a session in turn ("working") or waiting on the
// owner ("needs-you"), and every pending question. Idle, exited and dead sessions are not busy.
func (m *Manager) Busy() BusySnapshot {
	m.mu.Lock()
	recs := append([]*Record(nil), m.records...)
	m.mu.Unlock()
	snap := BusySnapshot{Sessions: []BusySession{}}
	for _, rec := range recs {
		switch st := rec.Status().State; st {
		case Busy:
			snap.Sessions = append(snap.Sessions, BusySession{Name: rec.Meta().Name, State: "working"})
		case NeedsYou:
			snap.Sessions = append(snap.Sessions, BusySession{Name: rec.Meta().Name, State: string(st)})
		}
		snap.Questions += len(rec.Pending())
	}
	return snap
}
