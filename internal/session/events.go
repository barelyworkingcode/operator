package session

import (
	"bytes"
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const (
	// maxEventLine is the longest events.jsonl line that is sent; a longer one is skipped and logged.
	maxEventLine = 64 << 10
	// eventChunk is how much of a journal one read takes.
	eventChunk = 8 << 10
	// journalAttempts is how often a read looks again for a folder that kill has just moved.
	journalAttempts = 3
)

// eventSource is one events.jsonl that a request reads, with how far it has read.
type eventSource struct {
	name     string
	rec      *Record // nil for a trash folder that an earlier node run made
	path     string  // the journal of a source with no record
	off      int64   // bytes consumed
	skipping bool    // inside a line over maxEventLine
}

// file is where the journal is now: a killed session's folder moves, and its record knows where.
func (s *eventSource) file() string {
	if s.rec == nil {
		return s.path
	}
	if t := s.rec.Trash(); t != "" {
		return filepath.Join(t, eventsFile)
	}
	return filepath.Join(s.rec.Dir(), eventsFile)
}

// events sends the events numbered above a cursor, merged by number across every session, those
// of killed sessions included. With follow it then sends each new event, once, until the caller
// goes away. It reads files and holds nothing between passes.
func (m *Manager) events(ctx context.Context, req serve.Request, st *serve.Stream) (any, error) {
	var p protocol.EventsParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, badParams(`events params are {"since", "follow"}`)
	}
	if p.Since != nil && *p.Since < 0 {
		return nil, badParams("since is a whole number from 0")
	}
	if err := m.loadSeq(); err != nil {
		return nil, failed(err)
	}
	if _, err := m.List(); err != nil {
		return nil, failed(err)
	}
	cursor := 0
	switch {
	case p.Since != nil:
		cursor = *p.Since
	case p.Follow:
		cursor = m.seq.Last()
	}
	srcs, seen, err := m.eventSources(cursor)
	if err != nil {
		return nil, failed(err)
	}
	for {
		// The wake channel comes before Last: an event written after Last wakes the next pass.
		changed := m.seq.Changed()
		var fresh []*eventSource
		var last int
		fresh, seen, last = m.newEventSources(seen)
		srcs = append(srcs, fresh...)
		srcs, err = m.eventPass(srcs, cursor, last, st, req.Trace)
		if err != nil {
			return nil, err
		}
		cursor = max(cursor, last)
		if !p.Follow {
			return protocol.EventsResult{LastSeq: last}, nil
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

// eventSources lists the journals of every record this node run holds, and of the trash folders
// that earlier runs left with events above after. It also gives how many records it covered.
func (m *Manager) eventSources(after int) ([]*eventSource, int, error) {
	// A kill renames the folder and records the move under the Manager lock, so under it each
	// folder is either a record's own or a trash folder no record knows.
	m.mu.Lock()
	recs := append([]*Record(nil), m.records...)
	owned := map[string]bool{}
	for _, r := range recs {
		if t := r.Trash(); t != "" {
			owned[t] = true
		}
	}
	trashRoot := filepath.Join(filepath.Dir(m.root), trashDir)
	dirs, err := os.ReadDir(trashRoot)
	m.mu.Unlock()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, 0, fmt.Errorf("read %s: %w", trashRoot, err)
	}

	srcs := recordSources(recs)
	for _, d := range dirs {
		dir := filepath.Join(trashRoot, d.Name())
		if !d.IsDir() || owned[dir] {
			continue
		}
		path := filepath.Join(dir, eventsFile)
		n, err := lastSeq(path)
		if err != nil || n <= after {
			continue
		}
		var meta Meta
		if readJSON(filepath.Join(dir, metaFile), &meta) != nil {
			continue
		}
		srcs = append(srcs, &eventSource{name: meta.Name, path: path})
	}
	return srcs, len(recs), nil
}

// newEventSources gives the records added since seen, and the highest number on disk, read under
// the Manager lock. launch holds that lock from its first event to the add of its record, so a
// number at or below last always has its record in the sources: read last outside the lock and a
// session born between the two would have its first events passed over for good.
func (m *Manager) newEventSources(seen int) ([]*eventSource, int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	recs := append([]*Record(nil), m.records[seen:]...)
	return recordSources(recs), seen + len(recs), m.seq.Last()
}

func recordSources(recs []*Record) []*eventSource {
	srcs := make([]*eventSource, len(recs))
	for i, r := range recs {
		srcs[i] = &eventSource{name: r.Name(), rec: r}
	}
	return srcs
}

// eventPass sends every event numbered above after and up to limit, in number order, from the
// sources that may hold one. It returns the sources to read next time: a trash folder is
// dropped once nothing above limit is left in it.
func (m *Manager) eventPass(srcs []*eventSource, after, limit int, st *serve.Stream, trace string) ([]*eventSource, error) {
	var h readerHeap
	var readers []*eventReader
	for i, src := range srcs {
		// A session whose last event is at or below the cursor has nothing to send.
		if src.rec != nil && src.rec.Status().Seq <= after {
			continue
		}
		r := &eventReader{src: src, m: m, trace: trace, order: i}
		readers = append(readers, r)
		ok, err := r.next(after, limit)
		if err != nil {
			return nil, err
		}
		if ok {
			h = append(h, r)
		}
	}
	heap.Init(&h)
	for len(h) > 0 {
		r := h[0]
		if err := st.Event(json.RawMessage(r.head)); err != nil {
			return nil, err
		}
		r.consume()
		ok, err := r.next(after, limit)
		if err != nil {
			return nil, err
		}
		if ok {
			heap.Fix(&h, 0)
		} else {
			heap.Pop(&h)
		}
	}
	left := make(map[*eventSource]bool, len(readers))
	for _, r := range readers {
		left[r.src] = r.limited
	}
	keep := make([]*eventSource, 0, len(srcs))
	for _, src := range srcs {
		if src.rec != nil || left[src] {
			keep = append(keep, src)
		}
	}
	return keep, nil
}

// eventReader reads one journal in chunks and holds no file between reads, so a pass over many
// sessions keeps no descriptor open.
type eventReader struct {
	src     *eventSource
	m       *Manager
	trace   string
	buf     []byte // unconsumed bytes, from src.off
	head    []byte // the next event to send, with the session added
	seq     int
	order   int  // the place of the source in the pass
	headLen int  // bytes the head takes in the journal
	limited bool // stopped at an event above the limit
}

// next finds the next event numbered above after and up to limit. It consumes the lines at or
// below after, and the ones it cannot use. A last line with no newline is still being written.
func (r *eventReader) next(after, limit int) (bool, error) {
	for {
		i := bytes.IndexByte(r.buf, '\n')
		if i < 0 {
			if len(r.buf) > maxEventLine && !r.src.skipping {
				r.src.skipping = true
				r.skipped("an event line is over 64 KiB; it is skipped")
			}
			if r.src.skipping {
				r.drop(len(r.buf))
			}
			more, err := r.fill()
			if err != nil || !more {
				return false, err
			}
			continue
		}
		line := r.buf[:i]
		switch {
		case r.src.skipping:
			r.src.skipping = false
			r.drop(i + 1)
			continue
		case len(line) > maxEventLine:
			r.skipped("an event line is over 64 KiB; it is skipped")
			r.drop(i + 1)
			continue
		}
		var ev struct {
			Seq int `json:"seq"`
		}
		trimmed := bytes.TrimRight(line, " \t\r")
		if err := json.Unmarshal(trimmed, &ev); err != nil || len(trimmed) == 0 || trimmed[len(trimmed)-1] != '}' {
			r.skipped("an event line does not parse; it is skipped")
			r.drop(i + 1)
			continue
		}
		switch {
		case ev.Seq <= after:
			r.drop(i + 1)
		case ev.Seq > limit:
			r.limited = true
			return false, nil
		default:
			name, _ := json.Marshal(r.src.name)
			head := append(make([]byte, 0, len(trimmed)+len(name)+16), trimmed[:len(trimmed)-1]...)
			head = append(head, `,"session":`...)
			head = append(head, name...)
			r.head, r.seq, r.headLen = append(head, '}'), ev.Seq, i+1
			return true, nil
		}
	}
}

func (r *eventReader) consume() { r.drop(r.headLen) }

func (r *eventReader) drop(n int) {
	r.buf = r.buf[n:]
	r.src.off += int64(n)
}

// skipped logs a line that is not sent. It names the session and never holds the line.
func (r *eventReader) skipped(msg string) {
	r.m.log(r.src.name, "session.events", "error", fmt.Sprintf("%s (session %s, byte %d)", msg, r.src.name, r.src.off), r.trace, nil)
}

// fill reads the next chunk after the bytes held; false at the end of the file.
func (r *eventReader) fill() (bool, error) {
	f, err := r.open()
	if err != nil || f == nil {
		return false, err
	}
	defer f.Close()
	var chunk [eventChunk]byte
	n, err := f.ReadAt(chunk[:], r.src.off+int64(len(r.buf)))
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("cannot read the events of session %s: %w", r.src.name, pathOnce(err))
	}
	r.buf = append(r.buf, chunk[:n]...)
	return n > 0, nil
}

// open finds the journal again if kill moved it since the last read. A journal that is gone
// reads as empty: a session whose start failed leaves no folder.
func (r *eventReader) open() (*os.File, error) {
	for range journalAttempts {
		f, err := os.Open(r.src.file())
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("cannot read the events of session %s: %w", r.src.name, pathOnce(err))
		}
	}
	return nil, nil
}

// readerHeap orders readers by the number of the event each holds. Equal numbers (lines that an
// earlier release numbered per session) go in the order the sources were added.
type readerHeap []*eventReader

func (h readerHeap) Len() int { return len(h) }
func (h readerHeap) Less(i, j int) bool {
	if h[i].seq != h[j].seq {
		return h[i].seq < h[j].seq
	}
	return h[i].order < h[j].order
}
func (h readerHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *readerHeap) Push(x any)   { *h = append(*h, x.(*eventReader)) }
func (h *readerHeap) Pop() any {
	old := *h
	r := old[len(old)-1]
	*h = old[:len(old)-1]
	return r
}

// pathOnce rewrites a *PathError so the message names the path once.
func pathOnce(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s %s: %w", pe.Op, pe.Path, pe.Err)
	}
	return err
}
