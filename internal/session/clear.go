package session

import (
	"context"
	"encoding/json"
	"fmt"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

type ClearParams struct {
	Name string `json:"name"`
}

type ClearResult struct {
	Name   string `json:"name"`
	State  State  `json:"state"`
	Reason string `json:"reason"`
	Trash  string `json:"trash"`
}

// clear moves an ended terminal session to the trash, as kill does. It never stops a process,
// so the page may relay it without gaining power over a live session.
func (m *Manager) clear(_ context.Context, req serve.Request) (any, error) {
	var p ClearParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`clear params are {"name"}`)
	}
	rec, run, err := m.beginKill(p.Name)
	if err != nil {
		return nil, err
	}
	target := "local/" + p.Name
	if !isTerminalSession(rec) {
		m.endKill(p.Name)
		return nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: fmt.Sprintf("%s is not a terminal session; clear removes only an ended terminal session", target),
			Hint:    fmt.Sprintf("op resume %s brings it back, or op kill %s removes it", target, target),
		}
	}
	st := rec.Status()
	live := !st.State.Ended()
	if run != nil {
		select {
		case <-run.Done():
		default:
			live = true
		}
	}
	if live || leftoverRuns(st) {
		m.endKill(p.Name)
		return nil, &protocol.Error{
			Code:    protocol.CodeSessionRunning,
			Message: fmt.Sprintf("session %s is %s (%s), so it is not cleared", target, st.State, st.Reason),
			Hint:    "stop it first: op stop " + target,
		}
	}
	trash, err := m.moveToTrash(rec)
	if err != nil {
		m.endKill(p.Name)
		m.log(p.Name, "session.clear", "error", fmt.Sprintf("cannot move session %s out of %s", p.Name, rec.Dir()), req.Trace, err)
		return nil, &protocol.Error{
			Code: protocol.CodeFailed, Message: err.Error(),
			Hint: fmt.Sprintf("run op kill %s, or move the folder by hand", target),
		}
	}
	m.log(p.Name, "session.clear", "info", fmt.Sprintf("session %s cleared", p.Name), req.Trace, nil)
	return ClearResult{Name: p.Name, State: st.State, Reason: st.Reason, Trash: trash}, nil
}
