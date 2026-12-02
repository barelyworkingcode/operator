package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

const handoverGap = 3 * time.Second

// ResumeAfterHandover resumes the chiefs, the root chief and each topic's lead, that the last upgrade or
// restart of this node ended (exited (upgrade) or exited (restart)), through the same path as op resume,
// run by the node itself. Nothing from before the handover is needed: the node rates a session by its name. Workers and sessions ended any other way stay as they are. A chief that cannot be
// resumed does not stop the others; the errors come back joined.
func (m *Manager) ResumeAfterHandover(ctx context.Context) error {
	recs, err := m.List()
	if err != nil {
		return err
	}
	caller := protocol.Caller{Carrier: "pipe", Role: protocol.RoleChief, Internal: true}
	var errs []error
	waitNext := false
	for _, rec := range recs {
		st := rec.Status()
		if rec.Meta().Role != SessionRoleChief || st.State != Exited || (st.Reason != reasonUpgrade && st.Reason != reasonRestart) {
			continue
		}
		if waitNext {
			timer := time.NewTimer(handoverGap)
			select {
			case <-ctx.Done():
				timer.Stop()
				return errors.Join(errs...)
			case <-timer.C:
			}
			waitNext = false
		}
		params, err := json.Marshal(ResumeParams{Name: rec.Name()})
		if err != nil {
			return err
		}
		if _, err := m.resume(ctx, serve.Request{Params: params, Trace: telemetry.NewTrace(), Caller: caller}); err != nil {
			errs = append(errs, fmt.Errorf("resume local/%s: %w", rec.Name(), err))
			continue
		}
		waitNext = true
		if isRootChief(rec.Meta()) {
			m.sendRestartedNotice(rec.Name())
		}
	}
	return errors.Join(errs...)
}
