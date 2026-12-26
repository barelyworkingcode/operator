package session

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

const reasonStallRecovery = "stall_recovery"

// chiefRecoveryGap is the least time between two recoveries, so a chief that stalls at once again cannot spin.
const chiefRecoveryGap = time.Minute

// recoverStalledChief stops a stalled root chief and resumes it on the same conversation. The resume delivers
// what waits in its inbox, and a recovered notice names the call that was cut.
func (m *Manager) recoverStalledChief(ctx context.Context, chief *Record, now time.Time) {
	name := chief.Name()
	rec, run, err := m.Lookup(name)
	if err != nil || run == nil {
		return
	}
	st := rec.Status()
	if st.State != Stalled {
		return
	}
	m.notices.mu.Lock()
	if now.Sub(m.notices.chiefRecoveredAt) < chiefRecoveryGap {
		m.notices.mu.Unlock()
		return
	}
	m.notices.chiefRecoveredAt = now
	m.notices.mu.Unlock()
	if err := run.Stop(ctx, reasonStallRecovery); err != nil {
		m.log(name, "session.stall_recover", "error", "cannot stop the stalled chief "+name, "", err)
		return
	}
	params, _ := json.Marshal(ResumeParams{Name: name})
	caller := protocol.Caller{Carrier: "pipe", Role: protocol.RoleChief, Internal: true}
	if _, err := m.resume(ctx, serve.Request{Params: params, Trace: telemetry.NewTrace(), Caller: caller}); err != nil {
		m.log(name, "session.stall_recover", "error", "cannot resume the stalled chief "+name, "", err)
		return
	}
	body := fmt.Sprintf("local/%s stalled (reason=%s, limit %s); op stopped it and resumed the same conversation",
		name, st.Reason, time.Duration(st.StallLimitMS)*time.Millisecond)
	if st.ToolCall != "" {
		body += "; cancelled: " + st.ToolCall
	}
	if _, _, err := m.noticeTarget(name, NoticeRecovered, body); err != nil {
		m.log(name, "session.stall_recover", "error", "cannot send the recovered notice to "+name, "", err)
	}
}
