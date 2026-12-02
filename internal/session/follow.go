package session

import (
	"context"
	"encoding/json"
	"fmt"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/term"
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
	tp, v := m.joinFollower(p.Name, req.Trace)
	if v == nil {
		if _, _, err := m.Lookup(p.Name); err == nil && rec.Status().State.Ended() {
			return nil, endedDuringAttach(rec, ", so it was not followed")
		}
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("session local/%s cannot be followed now", p.Name), Hint: "try again"}
	}
	return m.serveFollower(ctx, req, b, rec, tp, v)
}

func (m *Manager) joinFollower(name, trace string) (Terminal, *Viewer) {
	return m.joinWith(name, func(tp Terminal, _ *entry) (*Viewer, bool) { return tp.Viewers().JoinFollower(trace) })
}

func (m *Manager) serveFollower(ctx context.Context, req serve.Request, b *serve.Bytes, rec *Record, tp Terminal, v *Viewer) (any, error) {
	hello := map[string]any{"kind": controlAttached, "cols": v.joinSize.Cols, "rows": v.joinSize.Rows, "input": false}
	return m.serveStream(ctx, req, b, rec, tp, v, hello, "terminal stream", "reopen the pane", func() string { return m.followPump(b, rec, tp, v, req.Trace) })
}

// followPump moves screen bytes and size notices out and a follower's frames in. Keys the follower sends
// while its input is off are dropped, with one warning per stream.
func (m *Manager) followPump(b *serve.Bytes, rec *Record, tp Terminal, v *Viewer, trace string) string {
	pty := tp.Pty()
	warned := false
	for {
		select {
		case chunk, open := <-v.out:
			if !open {
				<-tp.Exited()
				return endTool
			}
			if b.Data(chunk) != nil {
				return endWrite
			}
		case size := <-v.sizes:
			if b.Control(map[string]any{"kind": controlSize, "cols": size.Cols, "rows": size.Rows}) != nil {
				return endWrite
			}
		case <-v.dropped:
			return endSlow
		case f, ok := <-b.Recv():
			if !ok {
				return endLeft
			}
			switch f.Type {
			case protocol.TypeData:
				if v.input.Load() {
					tp.Viewers().typed.Store(true)
					_, _ = pty.Write(f.Data)
				} else if !warned {
					warned = true
					m.log(rec.Name(), "session.follow", "warn", fmt.Sprintf("keys from a follower of %s were dropped: its input is off", rec.Name()), trace, nil)
				}
			case protocol.TypeControl:
				var c AttachControl
				if json.Unmarshal(f.Control, &c) != nil {
					continue
				}
				switch c.Kind {
				case controlDetach:
					return endDetach
				case controlTake, controlRelease:
					tp.Viewers().SetInput(v, c.Kind == controlTake)
					if b.Control(map[string]any{"kind": controlInput, "on": c.Kind == controlTake}) != nil {
						return endWrite
					}
				case controlResize:
					if c.Cols > 0 && c.Cols <= maxTermDim && c.Rows > 0 && c.Rows <= maxTermDim {
						tp.Viewers().SizeFollower(v, term.Size{Cols: uint16(c.Cols), Rows: uint16(c.Rows)})
					}
				case controlUnsize:
					tp.Viewers().UnsizeFollower(v)
				}
			}
		case <-tp.Exited():
			return flush(b, v)
		}
	}
}
