package session

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/serve"
)

// changeGap is how long a changes stream waits after a pass before the next, so a chatty session sends at most five passes a second.
const changeGap = 200 * time.Millisecond

type changeKind uint8

const (
	changeStatus changeKind = 1 << iota
	changeTranscript
)

// ChangeEvent is one frame of the changes stream. It names a session and a kind and carries no data.
type ChangeEvent struct {
	Kind    string `json:"kind"` // sync | status | transcript
	Session string `json:"session,omitempty"`
}

// changeFeed fans a record's change out to every follower. publish never blocks and holds only a leaf lock.
type changeFeed struct {
	mu        sync.Mutex
	followers map[*follower]struct{}
}

func newChangeFeed() *changeFeed { return &changeFeed{followers: map[*follower]struct{}{}} }

func (f *changeFeed) publish(session string, k changeKind) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for w := range f.followers {
		w.mark(session, k)
	}
}

func (f *changeFeed) follow() *follower {
	w := &follower{feed: f, dirty: map[string]changeKind{}, ch: make(chan struct{}, 1)}
	f.mu.Lock()
	f.followers[w] = struct{}{}
	f.mu.Unlock()
	return w
}

// follower collects the changes since its last take, coalesced per session and kind.
type follower struct {
	feed *changeFeed

	mu    sync.Mutex
	dirty map[string]changeKind
	ch    chan struct{} // capacity 1: a pending wake is never lost, and never queued twice
}

func (w *follower) mark(session string, k changeKind) {
	w.mu.Lock()
	w.dirty[session] |= k
	w.mu.Unlock()
	select {
	case w.ch <- struct{}{}:
	default:
	}
}

func (w *follower) wake() <-chan struct{} { return w.ch }

// take gives the dirty set and clears it.
func (w *follower) take() map[string]changeKind {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.dirty
	w.dirty = map[string]changeKind{}
	return d
}

func (w *follower) close() {
	w.feed.mu.Lock()
	delete(w.feed.followers, w)
	w.feed.mu.Unlock()
}

// announce tells the node's followers that this record changed. It takes no Record lock and is safe on a nil Record.
func (r *Record) announce(k changeKind) {
	if r != nil {
		r.feed.Load().publish(r.meta.Name, k)
	}
}

func (r *Record) setFeed(f *changeFeed) { r.feed.Store(f) }

// changes sends a sync frame once the subscription is live, then a status or transcript frame for each session that changed.
func (m *Manager) changes(ctx context.Context, req serve.Request, st *serve.Stream) (any, error) {
	if len(req.Params) > 0 && string(req.Params) != "null" {
		var p map[string]json.RawMessage
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, badParams("changes params are {}")
		}
	}
	w := m.feed.follow()
	defer w.close()
	if err := st.Event(ChangeEvent{Kind: "sync"}); err != nil {
		return nil, err
	}
	for {
		select {
		case <-w.wake():
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-st.Done():
			return nil, nil
		}
		dirty := w.take()
		names := make([]string, 0, len(dirty))
		for name := range dirty {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			for _, c := range []struct {
				k    changeKind
				kind string
			}{{changeStatus, "status"}, {changeTranscript, "transcript"}} {
				if dirty[name]&c.k == 0 {
					continue
				}
				if err := st.Event(ChangeEvent{Kind: c.kind, Session: name}); err != nil {
					return nil, err
				}
			}
		}
		select {
		case <-time.After(changeGap):
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-st.Done():
			return nil, nil
		}
	}
}
