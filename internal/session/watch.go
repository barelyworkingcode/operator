package session

import (
	"context"
	"encoding/json"
	"path/filepath"

	"barelyworkingcode/operator/internal/serve"
)

const DefaultWatchLines = 10

type WatchParams struct {
	Name  string `json:"name"`
	Lines int    `json:"lines"`
}

// WatchEvent is one event of watch; the first holds the backlog.
type WatchEvent struct {
	Lines []string `json:"lines"`
}

type WatchResult struct {
	Name   string `json:"name"`
	State  State  `json:"state"`
	Reason string `json:"reason"`
}

// watch follows out.jsonl until the session ends. It holds nothing on the session: the files
// are read, never written, so a watcher that goes away leaves the session as it was.
func (m *Manager) watch(ctx context.Context, req serve.Request, st *serve.Stream) (any, error) {
	var p WatchParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`watch params are {"name", "lines"}`)
	}
	if p.Lines == 0 {
		p.Lines = DefaultWatchLines
	}
	if p.Lines < 1 || p.Lines > MaxPeekLines {
		return nil, badParams("lines is 1 to %d", MaxPeekLines)
	}
	rec, _, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	a, err := adapterOf(rec)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(rec.Dir(), outFile)

	var offset int64
	first := true
	for {
		// Take the wake channel and the state before reading: the final state is written after
		// every output line, so an ended session has nothing left to read.
		changed := rec.Changed()
		cur := rec.Status()
		raw, next, err := readLines(path, offset)
		if err != nil {
			return nil, readFailed(rec, err)
		}
		offset = next
		lines := render(a, raw, false)
		var events [][]string
		if first {
			events = [][]string{fitLines(lastN(lines, p.Lines), MaxLinesFrameBytes)}
		} else {
			events = chunkLines(lines, MaxLinesFrameBytes)
		}
		for _, l := range events {
			if err := st.Event(WatchEvent{Lines: l}); err != nil {
				return nil, err
			}
		}
		first = false
		if cur.State.Ended() {
			return WatchResult{Name: p.Name, State: cur.State, Reason: cur.Reason}, nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-st.Done():
			return nil, nil
		}
	}
}
