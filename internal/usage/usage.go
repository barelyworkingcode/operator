// Package usage reads the quota windows of every tool whose adapter reports them, once for the whole node, and shares the answer.
package usage

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/adapter"
)

// DefaultEvery is how often the node re-reads the sources. A read may start a process, so it is minutes, not seconds.
const DefaultEvery = 5 * time.Minute

const intervalEnv = "OP_USAGE_INTERVAL"

type Window struct {
	Name     string  `json:"name"`  // stable id within the tool
	Label    string  `json:"label"` // what a person reads
	Used     float64 `json:"used"`  // percent
	ResetsAt int64   `json:"resets_at,omitempty"`
}

type Reading struct {
	Tool    string   `json:"tool"`
	Label   string   `json:"label"` // set also when windows is []
	Windows []Window `json:"windows"`
	TakenAt int64    `json:"taken_at,omitempty"`
	Stale   bool     `json:"stale,omitempty"`
}

// Source is one tool's reader.
type Source struct {
	Tool, Label   string
	Read          func(ctx context.Context) (windows []Window, takenAt int64, err error)
	OmitWhenEmpty bool
}

// Every is the read interval: DefaultEvery, or OP_USAGE_INTERVAL when it parses as a positive duration.
func Every() time.Duration {
	if d, err := time.ParseDuration(os.Getenv(intervalEnv)); err == nil && d > 0 {
		return d
	}
	return DefaultEvery
}

// Reader reads its sources in rounds the node's scheduler runs, not per request, so any number of pages add no reads.
// Rounds run only while someone watches: a follow stream is open, or a one-shot Snapshot came within one interval.
type Reader struct {
	sources []Source
	every   time.Duration
	logf    func(tool string, err error)
	wake    func() // asks the scheduler for a round now

	mu        sync.Mutex
	followers int
	lastQuery time.Time
	lastRead  time.Time
	pending   bool          // a stale Snapshot asked for a round that has not started yet
	roundDone chan struct{} // closed, then replaced, at the end of each round
	state     map[string]Reading
	started   map[string]int // reads started per tool; a read that started before the one last stored is dropped
	stored    map[string]int // the start number of the read last stored per tool
	changed   chan struct{}  // closed, then replaced, each time a reading changes
}

func NewReader(sources []Source, every time.Duration, logf func(tool string, err error)) *Reader {
	return &Reader{sources: sources, every: every, logf: logf,
		roundDone: make(chan struct{}), state: map[string]Reading{}, started: map[string]int{}, stored: map[string]int{}, changed: make(chan struct{})}
}

// Refresh reads one tool's source now, without waiting for the timer. It returns at once; the reading shows through Watch.
// It does not wait for a read in flight, so an event never falls between a read and its result. The read is passive:
// the source starts no process, and only a reading it gives without error is stored.
func (r *Reader) Refresh(tool string) {
	for _, s := range r.sources {
		if s.Tool != tool {
			continue
		}
		go r.readOne(context.WithValue(context.Background(), passiveKey{}, true), s)
	}
}

// Watch returns a channel that closes when a reading next changes. Take it before Snapshot, so no change falls between.
func (r *Reader) Watch() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changed
}

func (r *Reader) addFollower(delta int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.followers += delta
}

// Snapshot returns the last reading of each tool, in source order. When the last round is older than one interval it
// wakes a round and waits for it or ctx.
func (r *Reader) Snapshot(ctx context.Context) []Reading { return r.snapshot(ctx, true) }

func (r *Reader) snapshot(ctx context.Context, recordQuery bool) []Reading {
	r.mu.Lock()
	now := time.Now()
	if recordQuery {
		r.lastQuery = now
	}
	stale := r.lastRead.IsZero() || now.Sub(r.lastRead) >= r.every
	wait := r.roundDone
	if stale {
		r.pending = true
	}
	r.mu.Unlock()
	if stale && r.wake != nil {
		r.wake()
		select {
		case <-wait:
		case <-ctx.Done():
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Reading, 0, len(r.sources))
	for _, s := range r.sources {
		rd, ok := r.state[s.Tool]
		if !ok {
			if s.OmitWhenEmpty {
				continue
			}
			rd = Reading{Tool: s.Tool, Label: s.Label}
		}
		if rd.Windows == nil {
			rd.Windows = []Window{}
		}
		out = append(out, rd)
	}
	return out
}

// Run is one round of reads, or none when nobody watches. A round releases the Snapshots waiting on it.
func (r *Reader) Run(ctx context.Context) error {
	r.mu.Lock()
	active := r.followers > 0 || r.pending || (!r.lastQuery.IsZero() && time.Since(r.lastQuery) < r.every)
	r.pending = false
	r.mu.Unlock()
	if !active {
		return nil
	}
	r.readAll(ctx)
	r.mu.Lock()
	r.lastRead = time.Now()
	close(r.roundDone)
	r.roundDone = make(chan struct{})
	r.mu.Unlock()
	return nil
}

func (r *Reader) readAll(ctx context.Context) {
	var wg sync.WaitGroup
	for _, s := range r.sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.readOne(ctx, s)
		}()
	}
	wg.Wait()
}

type passiveKey struct{}

func (r *Reader) readOne(parent context.Context, s Source) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	r.mu.Lock()
	r.started[s.Tool]++
	n := r.started[s.Tool]
	r.mu.Unlock()
	wins, at, err := s.Read(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if n < r.stored[s.Tool] || err != nil && parent.Value(passiveKey{}) != nil {
		return
	}
	r.stored[s.Tool] = n
	before := r.state[s.Tool]
	defer func() {
		if !sameReading(before, r.state[s.Tool]) {
			close(r.changed)
			r.changed = make(chan struct{})
		}
	}()
	var fb *adapter.FallbackError
	switch {
	case err == nil:
		r.state[s.Tool] = Reading{Tool: s.Tool, Label: s.Label, Windows: wins, TakenAt: at}
	case errors.As(err, &fb):
		if fb.Err != nil && parent.Err() == nil && r.logf != nil {
			r.logf(s.Tool, err)
		}
		r.state[s.Tool] = Reading{Tool: s.Tool, Label: s.Label, Windows: wins, TakenAt: at, Stale: time.Since(time.Unix(at, 0)) > r.every}
	case errors.Is(err, adapter.ErrNoLimits):
		delete(r.state, s.Tool)
	default:
		if parent.Err() == nil && r.logf != nil {
			r.logf(s.Tool, err)
		}
		if prev, ok := r.state[s.Tool]; ok {
			prev.Stale = true
			r.state[s.Tool] = prev
		}
	}
}

func sameReading(a, b Reading) bool {
	if a.Tool != b.Tool || a.Label != b.Label || a.TakenAt != b.TakenAt || a.Stale != b.Stale || len(a.Windows) != len(b.Windows) {
		return false
	}
	for i := range a.Windows {
		if a.Windows[i] != b.Windows[i] {
			return false
		}
	}
	return true
}
