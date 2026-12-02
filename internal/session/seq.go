package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

// lastLineBlock is how much of a journal's end is read at a time to find its last line.
const lastLineBlock = 4 << 10

// maxLastLineScan bounds the tail kept in memory while looking for the last line; past it the
// file is scanned from the start instead.
const maxLastLineScan = 1 << 20

// Sequencer is the one event counter of a node. Numbering, the state.json write and the
// events.jsonl append happen under its lock, so lines reach disk in number order across every
// session. Lock order: Record.mu, then Sequencer.mu, then changeFeed.mu (a leaf). It takes no other lock.
type Sequencer struct {
	mu      sync.Mutex
	next    int // the next number to issue
	last    int // the highest number whose line is on disk
	loaded  bool
	changed chan struct{}
}

func newSequencer() *Sequencer { return &Sequencer{next: 1, changed: make(chan struct{})} }

// append numbers ev, then runs write(seq), then moves Last on and wakes Changed. When write
// fails the number is spent: a gap on disk, never a number issued twice.
func (q *Sequencer) append(ev *Event, write func(seq int) error) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	seq := q.next
	q.next++
	ev.Seq = seq
	if err := write(seq); err != nil {
		return err
	}
	q.last = seq
	close(q.changed)
	q.changed = make(chan struct{})
	return nil
}

// Last is the highest number whose line is on disk; 0 before any event.
func (q *Sequencer) Last() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.last
}

// Changed is closed at the next append. Take a new channel after each wake, and take it
// before Last, so no event falls between the two.
func (q *Sequencer) Changed() <-chan struct{} {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.changed
}

func (q *Sequencer) isLoaded() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.loaded
}

// start sets the counter above highest. It does nothing once the counter is set.
func (q *Sequencer) start(highest int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.loaded {
		return
	}
	q.loaded = true
	q.next, q.last = highest+1, highest
}

// loadSeq sets the node's counter above the highest number on disk: the floor kill left, and
// the last whole line of each session's events.jsonl. It reads one line per session.
func (m *Manager) loadSeq() error {
	m.seqLoad.Lock()
	defer m.seqLoad.Unlock()
	if m.seq.isLoaded() {
		return nil
	}
	highest := 0
	c, err := readCounters(m.root)
	if err != nil {
		// Without the floor a killed session's numbers could be issued again, so the trash
		// folders stand in for it.
		m.log("", "session.seq", "error", "cannot read "+filepath.Join(m.root, countersFile)+"; the event counter starts above the trash", "", err)
		highest = m.trashHighest()
	}
	highest = max(highest, c.SeqFloor)
	names, err := m.folderNames()
	if err != nil {
		return err
	}
	for _, name := range names {
		path := filepath.Join(m.root, name, eventsFile)
		n, err := lastSeq(path)
		if err != nil {
			m.log(name, "session.seq", "error", fmt.Sprintf("cannot read the events of session %s (%s); it is skipped", name, path), "", err)
			continue
		}
		highest = max(highest, n)
	}
	m.seq.start(highest)
	return nil
}

// trashHighest is the highest number in the last whole line of each trash folder's journal.
func (m *Manager) trashHighest() int {
	root := filepath.Join(filepath.Dir(m.root), trashDir)
	dirs, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			m.log("", "session.seq", "error", "cannot read "+root, "", err)
		}
		return 0
	}
	highest := 0
	for _, d := range dirs {
		path := filepath.Join(root, d.Name(), eventsFile)
		n, err := lastSeq(path)
		if err != nil {
			m.log("", "session.seq", "error", "cannot read the events in "+path+"; it is skipped", "", err)
			continue
		}
		highest = max(highest, n)
	}
	return highest
}

// lastSeq is the seq of the last whole line of an events.jsonl; 0 for a missing or empty file.
// A last line with no newline is dropped: it is still being written. A line that does not parse
// makes the whole file be read from the start.
func lastSeq(path string) (int, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err // a *PathError already names the path
	}
	defer f.Close()
	line, ok, err := lastWholeLine(f)
	switch {
	case errors.Is(err, errLineTooLong):
		return highestSeq(f)
	case err != nil:
		return 0, err
	case !ok:
		return 0, nil
	}
	var ev struct {
		Seq int `json:"seq"`
	}
	if json.Unmarshal(line, &ev) == nil {
		return ev.Seq, nil
	}
	return highestSeq(f)
}

// errLineTooLong says the last line did not fit in maxLastLineScan.
var errLineTooLong = errors.New("the last line is too long to hold")

// lastWholeLine reads from the end in blocks. ok is false when the file has no whole line.
func lastWholeLine(f *os.File) (line []byte, ok bool, err error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	off := fi.Size()
	var tail []byte
	for off > 0 {
		n := min(int64(lastLineBlock), off)
		off -= n
		block := make([]byte, n)
		if _, err := f.ReadAt(block, off); err != nil && !errors.Is(err, io.EOF) {
			return nil, false, err
		}
		tail = append(block, tail...)
		if end := bytes.LastIndexByte(tail, '\n'); end >= 0 {
			start := bytes.LastIndexByte(tail[:end], '\n')
			if start >= 0 || off == 0 {
				return tail[start+1 : end], true, nil
			}
		}
		if len(tail) > maxLastLineScan {
			return nil, true, errLineTooLong
		}
	}
	return nil, false, nil
}

// highestSeq reads every line of f and gives the highest seq among those that parse.
func highestSeq(f *os.File) (int, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	br := bufio.NewReaderSize(f, 64<<10)
	highest := 0
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			return highest, nonEOF(err) // a last line with no newline is dropped
		}
		var ev struct {
			Seq int `json:"seq"`
		}
		if json.Unmarshal(line, &ev) == nil {
			highest = max(highest, ev.Seq)
		}
	}
}

func nonEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
