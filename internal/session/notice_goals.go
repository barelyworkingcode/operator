package session

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

const (
	goalResumeMaxAttempts = 3
	goalResumeWindow      = 30 * time.Minute
)

var goalResumeBackoff = []time.Duration{0, 1 * time.Minute, 5 * time.Minute}

func (m *Manager) goalNoticedFor(since time.Time) bool {
	m.notices.mu.Lock()
	defer m.notices.mu.Unlock()
	return !since.IsZero() && m.notices.goalNoticedSince.Equal(since)
}

func (m *Manager) setGoalNoticed(since time.Time) {
	m.notices.mu.Lock()
	m.notices.goalNoticedSince = since
	m.notices.mu.Unlock()
}

func (m *Manager) clearGoalResumeIfProgressed(turns int) {
	m.notices.mu.Lock()
	if len(m.notices.goalResumeAttempts) > 0 && turns > m.notices.goalResumeTurns+1 {
		m.notices.goalResumeAttempts = nil
		m.notices.goalResumeCappedFor = time.Time{}
	}
	m.notices.mu.Unlock()
}

func (m *Manager) loadGoalsForWatch() ([]Goal, bool) {
	goals, err := m.loadActiveGoals()
	if err != nil {
		msg := err.Error()
		m.notices.mu.Lock()
		first := m.notices.goalReadErr != msg
		m.notices.goalReadErr = msg
		m.notices.mu.Unlock()
		if first {
			m.log("", "session.notice", "error", "cannot read active goals", "", err)
		}
		return nil, false
	}
	m.notices.mu.Lock()
	m.notices.goalReadErr = ""
	m.notices.mu.Unlock()
	return goals, true
}

func (m *Manager) goalRemindTick(chief *Record, cfg watchConfig, now time.Time) {
	st := chief.Status()
	if st.State != Idle && st.State != NeedsYou {
		return
	}
	if empty, err := chief.InboxEmpty(); err != nil || !empty {
		return
	}
	if now.Sub(st.Since) < cfg.GoalRemind {
		return
	}
	if m.goalNoticedFor(st.Since) {
		return
	}
	goals, ok := m.loadGoalsForWatch()
	if !ok || len(goals) == 0 {
		return
	}
	lines := []string{
		fmt.Sprintf("local/%s %s for %s since %s with %d active goal(s)",
			chief.Name(), st.State, now.Sub(st.Since).Truncate(time.Second),
			st.Since.UTC().Format(time.RFC3339), len(goals)),
	}
	if pending := chief.Pending(); len(pending) > 0 {
		lines = append(lines, formatPendingQuestionsLine(pending, now))
	}
	lines = append(lines, formatGoalLines(goals)...)
	if _, _, err := m.noticeTarget(chief.Name(), NoticeGoals, strings.Join(lines, "\n")); err != nil {
		m.log(chief.Name(), "session.notice", "error", "cannot send the goals notice to "+chief.Name(), "", err)
		return
	}
	m.setGoalNoticed(st.Since)
}

func isUnexpectedChiefExit(st Status) bool {
	return (st.State == Dead && (st.Reason == "tool_died" || st.Reason == "node_restart")) ||
		(st.State == Exited && st.Reason == reasonToolExit)
}

func (m *Manager) goalAutoResume(ctx context.Context, now time.Time) {
	if m.PinnedToChief() {
		return
	}
	goals, ok := m.loadGoalsForWatch()
	if !ok {
		return
	}
	rec, run, err := m.Lookup(ChiefAlias)
	if err != nil || run != nil || rec.Trash() != "" {
		return
	}
	meta := rec.Meta()
	if meta.Role != SessionRoleChief || meta.LeadOf != "" || isTerminalSession(rec) {
		return
	}
	st := rec.Status()
	if !isUnexpectedChiefExit(st) || (len(goals) == 0 && st.Reason != "node_restart") {
		return
	}
	if !m.allowGoalResume(rec.Name(), st, now) {
		return
	}
	prevState, prevReason, prevExitCode, prevSince := st.State, st.Reason, st.ExitCode, st.Since
	params, err := json.Marshal(ResumeParams{Name: rec.Name()})
	if err != nil {
		m.log(rec.Name(), "session.goal_resume", "error", "cannot marshal auto-resume params for "+rec.Name(), "", err)
		return
	}
	caller := protocol.Caller{Carrier: "pipe", Role: protocol.RoleChief, Internal: true}
	rawRes, err := m.resume(ctx, serve.Request{Params: params, Trace: telemetry.NewTrace(), Caller: caller})
	if err != nil {
		m.log(rec.Name(), "session.goal_resume", "error", "cannot auto-resume "+rec.Name(), "", err)
		return
	}
	m.log(rec.Name(), "session.goal_resume", "info", "auto-resumed "+rec.Name()+fmt.Sprintf(" (%d active goals)", len(goals)), "", nil)
	if len(goals) == 0 {
		return
	}

	var unanswered []string
	if rr, ok := rawRes.(ResumeResult); ok {
		unanswered = rr.UnansweredIDs
	}
	exitPart := ""
	if prevExitCode != nil {
		exitPart = fmt.Sprintf(", exit_code=%d", *prevExitCode)
	}
	lines := []string{
		fmt.Sprintf("local/%s exited unexpectedly (%s, reason=%s%s at %s) and was auto-resumed with %d active goal(s)",
			rec.Name(), prevState, prevReason, exitPart, prevSince.UTC().Format(time.RFC3339), len(goals)),
	}
	if len(unanswered) > 0 {
		lines = append(lines, "unanswered messages before exit: "+strings.Join(unanswered, ", "))
	}
	if pending := rec.Pending(); len(pending) > 0 {
		lines = append(lines, formatPendingQuestionsLine(pending, now))
	}
	lines = append(lines, formatGoalLines(goals)...)
	if _, _, err := m.noticeTarget(rec.Name(), NoticeGoals, strings.Join(lines, "\n")); err != nil {
		m.log(rec.Name(), "session.notice", "error", "cannot send the goals notice to "+rec.Name(), "", err)
		return
	}
	m.setGoalNoticed(rec.Status().Since)
}

func (m *Manager) allowGoalResume(name string, st Status, now time.Time) bool {
	m.notices.mu.Lock()
	if len(m.notices.goalResumeAttempts) > 0 && st.Turns > m.notices.goalResumeTurns+1 {
		m.notices.goalResumeAttempts = nil
		m.notices.goalResumeCappedFor = time.Time{}
	}
	cutoff := now.Add(-goalResumeWindow)
	kept := m.notices.goalResumeAttempts[:0]
	for _, t := range m.notices.goalResumeAttempts {
		if !t.Before(cutoff) {
			kept = append(kept, t)
		}
	}
	m.notices.goalResumeAttempts = kept

	if len(kept) >= goalResumeMaxAttempts {
		logCap := !m.notices.goalResumeCappedFor.Equal(st.Since)
		m.notices.goalResumeCappedFor = st.Since
		m.notices.mu.Unlock()
		if logCap {
			m.log(name, "session.goal_resume", "error",
				fmt.Sprintf("auto-resume of %s capped after %d attempts in %s", name, goalResumeMaxAttempts, goalResumeWindow), "", nil)
		}
		return false
	}
	if len(kept) > 0 {
		backoff := goalResumeBackoff[len(kept)]
		if now.Sub(kept[len(kept)-1]) < backoff {
			m.notices.mu.Unlock()
			return false
		}
	}
	m.notices.goalResumeAttempts = append(m.notices.goalResumeAttempts, now)
	m.notices.goalResumeTurns = st.Turns
	m.notices.mu.Unlock()
	return true
}

func formatGoalLines(goals []Goal) []string {
	out := make([]string, len(goals))
	for i, g := range goals {
		out[i] = fmt.Sprintf("%s (since %s): %s", g.ID, g.CreatedAt.UTC().Format(time.RFC3339), strconv.Quote(g.Text))
	}
	return out
}

func formatPendingQuestionsLine(pending []Question, now time.Time) string {
	parts := make([]string, len(pending))
	for i, q := range pending {
		parts[i] = fmt.Sprintf("%s (waiting %s since %s)", q.ID, formatAge(now.Sub(q.AskedAt)), q.AskedAt.UTC().Format(time.RFC3339))
	}
	return "unanswered owner questions: " + strings.Join(parts, ", ")
}

func formatAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	mins := int(d / time.Minute)
	if mins < 60 {
		return fmt.Sprintf("%dm", mins)
	}
	h, m := mins/60, mins%60
	if m == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh%dm", h, m)
}
