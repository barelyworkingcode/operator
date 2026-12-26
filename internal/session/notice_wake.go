package session

import (
	"fmt"
	"strings"
	"time"
)

const runCommandRunes = 120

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
		terminal := isTerminalSession(rec)
		if isRootChief(rec.Meta()) || (st.State != Idle && !(terminal && st.State == StateRunning)) || st.PID <= 1 {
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
		if terminal {
			m.trackRun(rec, st, table, nil, now)
			continue
		}
		live[name] = true
		m.notices.mu.Lock()
		seen, ok := m.notices.runs[name]
		if ok && !seen.since.Equal(st.Since) {
			delete(m.notices.runs, name)
			seen, ok = runSeen{}, false
		}
		m.notices.mu.Unlock()
		childRuns := m.newChildRuns(name, st.PID, table)
		m.trackRun(rec, st, table, m.helperPids(name), now)
		switch {
		case childRuns:
			if ok {
				continue
			}
			seen = runSeen{since: st.Since}
			m.log(name, "session.run", "info", "a background run started under "+name, "", nil)
		case ok && !seen.woke:
			body := fmt.Sprintf("local/%s: a process that ran under this session after its turn has ended, and no turn followed. If you were waiting on it, look at its result now.", name)
			if _, _, err := m.noticeTarget(name, NoticeWake, body); err != nil {
				m.log(name, "session.notice", "error", "cannot send the wake notice to "+name, "", err)
				continue
			}
			seen.woke = true
		default:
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
	m.dropShown(recs)
}

// runShown is the run a ps row carries. pid and since name the harness process and idle stretch it belongs to.
type runShown struct {
	pid     int
	since   time.Time
	proc    int // the process brief is named after
	wrapper bool
	brief   RunBrief
}

func (r runShown) belongs(rec *Record, st Status) bool {
	if r.pid != st.PID {
		return false
	}
	if isTerminalSession(rec) {
		return st.State == StateRunning || st.State == NeedsYou
	}
	return st.State == Idle && r.since.Equal(st.Since)
}

// runOf is the run of rec's ps row, nil when there is none.
func (m *Manager) runOf(rec *Record, st Status) *RunBrief {
	m.notices.mu.Lock()
	defer m.notices.mu.Unlock()
	r, ok := m.notices.shown[rec.Name()]
	if !ok || !r.belongs(rec, st) {
		return nil
	}
	return &r.brief
}

// trackRun brings the run rec's row shows up to date with table. helpers are the harness's own processes.
func (m *Manager) trackRun(rec *Record, st Status, table map[int]int, helpers map[int]bool, now time.Time) {
	name := rec.Name()
	m.notices.mu.Lock()
	old, ok := m.notices.shown[name]
	m.notices.mu.Unlock()
	if ok && !old.belongs(rec, st) {
		old, ok = runShown{}, false
	}
	running := ok && old.brief.EndedAt == nil
	if running && !old.wrapper && descendants(table, st.PID)[old.proc] {
		return
	}
	now = now.UTC()
	p, found := findRun(table, st.PID, helpers)
	switch {
	case found && running && p.pid == old.proc, !found && !running:
		return
	case found:
		old = runShown{pid: st.PID, since: st.Since, proc: p.pid, wrapper: p.wrapper,
			brief: RunBrief{Command: cut(redactLine(strings.Join(p.argv, " ")), runCommandRunes), Since: now}}
	default:
		old.brief.EndedAt = &now
	}
	m.notices.mu.Lock()
	if m.notices.shown == nil {
		m.notices.shown = map[string]runShown{}
	}
	m.notices.shown[name] = old
	m.notices.mu.Unlock()
	rec.announce(changeStatus)
}

// dropShown forgets the runs of sessions that ended, took a turn or are gone.
func (m *Manager) dropShown(recs []*Record) {
	m.notices.mu.Lock()
	defer m.notices.mu.Unlock()
	kept := map[string]runShown{}
	for _, rec := range recs {
		if r, ok := m.notices.shown[rec.Name()]; ok && r.belongs(rec, rec.Status()) {
			kept[rec.Name()] = r
		}
	}
	m.notices.shown = kept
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
