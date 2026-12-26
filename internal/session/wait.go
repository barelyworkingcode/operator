package session

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/serve"
)

const (
	OutcomeAnswered = "answered"
	OutcomeExited   = "exited"
	OutcomeDead     = "dead"
	OutcomeNeedsYou = "needs_you"
)

type WaitParams struct {
	Name string `json:"name"`
}

// StatusEvent is the first event of wait: where the session stood when the wait began.
type StatusEvent struct {
	Kind   string `json:"kind"`
	State  State  `json:"state"`
	Reason string `json:"reason"`
	Seq    int    `json:"seq"`
}

type WaitResult struct {
	Name    string `json:"name"`
	Tool    string `json:"tool"`
	Outcome string `json:"outcome"`
	State   State  `json:"state"`
	Reason  string `json:"reason"`
	Reply   string `json:"reply"`
	Turn    int    `json:"turn"`

	ExitCode *int `json:"exit_code,omitempty"`
	Terminal bool `json:"terminal,omitempty"`

	Questions []Question  `json:"questions,omitempty"`
	Stall     *StallBrief `json:"stall,omitempty"`
}

// wait ends when the session is idle with an empty inbox, needs the owner, has stalled since the wait began, or has ended. It reads the files
// and writes none, so a waiter that goes away, or runs again, changes nothing.
func (m *Manager) wait(ctx context.Context, req serve.Request, st *serve.Stream) (any, error) {
	var p WaitParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`wait params are {"name"}`)
	}
	rec, _, err := m.lookupTarget(p.Name)
	if err != nil {
		return nil, err
	}
	a, err := adapterOf(rec)
	if err != nil {
		return nil, err
	}
	res, err := m.waitFor(ctx, rec, a, st.Event, st.Done())
	if err != nil || res == nil {
		return nil, err
	}
	return *res, nil
}

// waitFor is the wait loop; emit gets each event and a closed done ends it with no result.
func (m *Manager) waitFor(ctx context.Context, rec *Record, a adapter.Adapter, emit func(any) error, done <-chan struct{}) (*WaitResult, error) {
	terminal := isTerminalSession(rec)
	start := rec.Status()
	if err := emit(StatusEvent{Kind: "status", State: start.State, Reason: start.Reason, Seq: start.Seq}); err != nil {
		return nil, err
	}
	eventsPath := filepath.Join(rec.Dir(), eventsFile)
	var offset int64
	sawStall := false
	for {
		// The state is read before the events, so every event up to that state is sent first.
		changed := rec.Changed()
		cur := rec.Status()
		raw, next, err := readLines(eventsPath, offset)
		if err != nil {
			return nil, readFailed(rec, err)
		}
		offset = next
		for _, line := range raw {
			var ev Event
			if json.Unmarshal(line, &ev) != nil || ev.Seq <= start.Seq {
				continue
			}
			if ev.Kind == EventState && ev.State == Stalled {
				sawStall = true
			}
			if err := emit(json.RawMessage(line)); err != nil {
				return nil, err
			}
		}

		outcome := ""
		switch {
		case cur.State == Exited:
			outcome = OutcomeExited
		case cur.State == Dead:
			outcome = OutcomeDead
		case terminal:
		case cur.State == NeedsYou:
			outcome = OutcomeNeedsYou
		case cur.State == Stalled && sawStall:
			outcome = OutcomeStalled
		case cur.State == Idle:
			if empty, err := rec.InboxEmpty(); err == nil && empty {
				outcome = OutcomeAnswered
			}
		}
		if outcome != "" {
			reply := ""
			if !terminal {
				if reply, err = lastReply(rec, a); err != nil {
					return nil, readFailed(rec, err)
				}
			}
			res := WaitResult{
				Name: rec.Name(), Tool: rec.Meta().Tool, Outcome: outcome, State: cur.State, Reason: cur.Reason,
				Reply: cutText(reply, MaxReplyBytes), Turn: cur.Turns,
			}
			if terminal {
				res.Terminal, res.ExitCode = true, cur.ExitCode
			}
			if outcome == OutcomeNeedsYou {
				res.Questions = rec.Pending()
			}
			res.Stall = stallOf(cur)
			return &res, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-done:
			return nil, nil
		}
	}
}

// lastReply is the reply of the last turn that ended, read from the transcript on disk;
// "" before any turn. A turn the tool ended because it was interrupted often has no reply of
// its own: its reply is then the assistant text streamed since the turn before.
func lastReply(rec *Record, a adapter.Adapter) (string, error) {
	if reply, ok := rec.lastReplyHeld(); ok {
		return reply, nil
	}
	raw, _, err := readLines(filepath.Join(rec.Dir(), outFile), 0)
	if err != nil {
		return "", err
	}
	reply := ""
	var streamed []string
	for _, line := range raw {
		r := a.Parse(line)
		switch {
		case r.Kind == adapter.KindTurnEnd:
			reply = r.Reply
			if reply == "" && r.Interrupted {
				reply = strings.Join(streamed, "\n")
			}
			streamed = nil
		case r.Assistant && r.Kind == adapter.KindText && len(r.ToolStarts) == 0:
			streamed = append(streamed, r.Lines...)
		}
	}
	return reply, nil
}
