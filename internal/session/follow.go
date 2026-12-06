package session

import (
	"context"
	"encoding/json"
	"fmt"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const (
	controlSize    = "size"
	controlInput   = "input"
	controlTake    = "take"
	controlRelease = "release"
	controlUnsize  = "unsize"
)

// FollowParams are the params of the terminal stream.
type FollowParams struct {
	Name string `json:"name"`
	// Trace labels this viewer's events with the caller's own trace id. A byte stream's request carries the
	// connection's trace, which a relay that serves many requests on one connection cannot set per request.
	Trace string `json:"trace,omitempty"`
}

func validTrace(t string) bool {
	if t == "" || len(t) > 32 {
		return false
	}
	for _, c := range t {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// terminal streams a terminal session's screen to a follower: a viewer that sets the size only after its
// resize and whose keys reach the tool only between its take and its release. The page is the follower today.
func (m *Manager) terminal(ctx context.Context, req serve.Request, b *serve.Bytes) (any, error) {
	var p FollowParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`terminal params are {"name"}`)
	}
	if validTrace(p.Trace) {
		req.Trace = p.Trace
	}
	rec, _, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	if !isTerminalSession(rec) {
		return nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: fmt.Sprintf("local/%s is not a terminal session", p.Name),
			Hint:    "op attach local/" + p.Name,
		}
	}
	st := rec.Status()
	switch {
	case st.State.Ended():
		return nil, endedDuringAttach(rec, ", so it was not followed")
	case st.State == Starting:
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("session local/%s is starting", p.Name), Hint: "try again"}
	}
	tp, v := m.joinWith(p.Name, func(tp Terminal, _ *entry) (*Viewer, bool) { return tp.Viewers().JoinFollower(req.Trace) })
	if v == nil {
		if _, _, err := m.Lookup(p.Name); err == nil && rec.Status().State.Ended() {
			return nil, endedDuringAttach(rec, ", so it was not followed")
		}
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("session local/%s cannot be followed now", p.Name), Hint: "try again"}
	}
	return m.serveViewer(ctx, req, b, rec, tp, v)
}
