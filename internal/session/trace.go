package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

type TraceParams struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// TraceResult is one message's path into a session. A step not reached is left out.
type TraceResult struct {
	Name        string          `json:"name"`
	ID          string          `json:"id"`
	From        protocol.Caller `json:"from"`
	Trace       string          `json:"trace,omitempty"`
	QueuedAt    *time.Time      `json:"queued_at,omitempty"`
	DeliveredAt *time.Time      `json:"delivered_at,omitempty"`
	BusyAt      *time.Time      `json:"busy_at,omitempty"`
	TurnEndAt   *time.Time      `json:"turn_end_at,omitempty"`
	Turn        int             `json:"turn,omitempty"`
}

// trace reads the message file and events.jsonl of the receiving session: when the message was queued,
// delivered, made the session busy, and when the turn that followed ended.
func (m *Manager) trace(_ context.Context, req serve.Request) (any, error) {
	var p TraceParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" || p.ID == "" {
		return nil, badParams(`trace params are {"name", "id"}`)
	}
	rec, _, err := m.lookupTarget(p.Name)
	if err != nil {
		return nil, err
	}
	res := TraceResult{Name: rec.Name(), ID: p.ID}
	if p.ID != filepath.Base(p.ID) || strings.HasPrefix(p.ID, ".") {
		return nil, noMessage(rec.Name(), p.ID)
	}
	found := false
	for _, dir := range []string{inboxDir, sentDir} {
		var msg Message
		if readJSON(filepath.Join(rec.Dir(), dir, p.ID+".json"), &msg) == nil {
			at := msg.QueuedAt
			res.From, res.Trace, res.QueuedAt, found = msg.From, msg.Trace, &at, true
			break
		}
	}
	raw, _, err := readLines(filepath.Join(rec.Dir(), eventsFile), 0)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, readFailed(rec, err)
	}
	var afterMsg, afterBusy *Event
	var turnEvents []Event
	want := 0
	for _, line := range raw {
		var ev Event
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch {
		case res.DeliveredAt == nil && ev.Kind == EventMessage && ev.MessageID == p.ID:
			at := ev.Time
			res.DeliveredAt, found, want = &at, true, ev.Turn
			if res.QueuedAt == nil && ev.From != nil { // no message file: a terminal session
				res.From, res.Trace = *ev.From, ev.Trace
			}
		case res.BusyAt == nil && ev.Kind == EventState && ev.State == Busy && ev.MessageID == p.ID:
			at := ev.Time
			res.BusyAt = &at
		case ev.Kind == EventTurn:
			turnEvents = append(turnEvents, ev)
			if res.BusyAt != nil && afterBusy == nil {
				afterBusy = &ev
			}
			if res.DeliveredAt != nil && afterMsg == nil {
				afterMsg = &ev
			}
		}
	}
	end := afterMsg
	if res.BusyAt != nil {
		end = afterBusy
	}
	if want > 0 {
		end = nil
		for i := range turnEvents {
			if turnEvents[i].Turn >= want {
				end = &turnEvents[i]
				break
			}
		}
	}
	if end != nil {
		res.TurnEndAt, res.Turn = &end.Time, end.Turn
	}
	if !found {
		return nil, noMessage(rec.Name(), p.ID)
	}
	return res, nil
}

func noMessage(name, id string) *protocol.Error {
	return &protocol.Error{
		Code: protocol.CodeNotFound, Message: fmt.Sprintf("session %s holds no message %q", name, id),
		Hint: "run: op peek " + name,
	}
}
