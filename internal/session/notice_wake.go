package session

import (
	"fmt"
	"time"
)

// runSeen is the idle stretch in which op saw a new process run under a session's harness.
type runSeen struct {
	since time.Time
	woke  bool
}

// wakeTick wakes an idle session whose background run has ended with no turn since: a harness that wakes
// itself on it starts a turn, which ends the stretch, so only a run nothing reported gets the wake. A
// declared wait does not hold it.
func (m *Manager) wakeTick(now time.Time) {
	recs, err := m.List()
	if err != nil {
		return
	}
	var table map[int]int
	tableRead, tableOK := false, false
	live := map[string]bool{}
	for _, rec := range recs {
		st := rec.Status()
		if isRootChief(rec.Meta()) || isTerminalSession(rec) || st.State != Idle || st.PID <= 1 {
			continue
		}
		if !tableRead {
			table, tableOK = processTable()
			tableRead = true
		}
		if !tableOK {
			return
		}
		name := rec.Name()
		live[name] = true
		m.notices.mu.Lock()
		seen, ok := m.notices.runs[name]
		m.notices.mu.Unlock()
		if ok && !seen.since.Equal(st.Since) {
			m.notices.mu.Lock()
			delete(m.notices.runs, name)
			m.notices.mu.Unlock()
			seen, ok = runSeen{}, false
		}
		switch {
		case m.newChildRuns(name, st.PID, table):
			if !ok {
				seen = runSeen{since: st.Since}
				m.log(name, "session.run", "info", "a background run started under "+name, "", nil)
			}
		case ok && !seen.woke:
			body := fmt.Sprintf("local/%s: a process that ran under this session after its turn has ended, and no turn followed. If you were waiting on it, look at its result now.", name)
			if _, _, err := m.noticeTarget(name, NoticeWake, body); err != nil {
				m.log(name, "session.notice", "error", "cannot send the wake notice to "+name, "", err)
				continue
			}
			seen.woke = true
		case !ok:
			continue
		}
		m.notices.mu.Lock()
		if m.notices.runs == nil {
			m.notices.runs = map[string]runSeen{}
		}
		m.notices.runs[name] = seen
		m.notices.mu.Unlock()
	}
	m.notices.mu.Lock()
	for name := range m.notices.runs {
		if !live[name] {
			delete(m.notices.runs, name)
		}
	}
	m.notices.mu.Unlock()
}

// wakeDue is true, and marks the tick, when every has passed since the last wake tick.
func (m *Manager) wakeDue(now time.Time, every time.Duration) bool {
	m.notices.mu.Lock()
	defer m.notices.mu.Unlock()
	if now.Sub(m.notices.wokeAt) < every {
		return false
	}
	m.notices.wokeAt = now
	return true
}
