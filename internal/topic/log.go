package topic

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// GeneralID is the log of messages that belong to no topic. It cannot collide with a topic id.
const GeneralID = "general"

const logFile = "log.jsonl"

// Line is one line of a topic's log. Kind says which of the groups of fields is set.
type Line struct {
	N    int       `json:"n"`
	Kind string    `json:"kind"` // "message" | "tool" | "event"
	Time time.Time `json:"time"` // UTC

	ID          string   `json:"id,omitempty"`           // message: the node's message id
	From        string   `json:"from,omitempty"`         // message: as the wrapper names it, "operator" or "<node>/<session>"
	FromSession string   `json:"from_session,omitempty"` // message: the real session; "" for the operator
	To          string   `json:"to,omitempty"`           // message: as addressed
	ToSession   string   `json:"to_session,omitempty"`   // message: the real session behind To
	Text        string   `json:"text,omitempty"`
	Entries     *Entries `json:"entries,omitempty"` // message: a worker's reply, the transcript entries of its turn

	Session string `json:"session,omitempty"` // tool and event: "<node>/<name>"

	Tool      string `json:"tool,omitempty"`
	Input     string `json:"input,omitempty"`  // the call's first line, 200 runes
	Result    string `json:"result,omitempty"` // 4 KiB at most
	Failed    bool   `json:"failed,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`

	Event  string `json:"event,omitempty"` // "start" | "stop" | "resume"
	Reason string `json:"reason,omitempty"`
}

// Entries is a range of a session's transcript entries, first to last, both included.
type Entries struct {
	First int `json:"first"`
	Last  int `json:"last"`
}

// Log is the message logs of one node. It has Append and Read and nothing else: no method truncates,
// edits or removes a line.
type Log struct {
	dir string
	mu  sync.Mutex
	n   map[string]int // lines in each file this process has counted
}

type dirPool[T any] struct {
	mu    sync.Mutex
	items map[string]*T
	make  func(dir string) *T
}

func (p *dirPool[T]) open(stateDir string) *T {
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		abs = stateDir
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if v, ok := p.items[abs]; ok {
		return v
	}
	v := p.make(filepath.Join(abs, topicsDir))
	p.items[abs] = v
	return v
}

var logs = dirPool[Log]{items: map[string]*Log{}, make: func(dir string) *Log { return &Log{dir: dir, n: map[string]int{}} }}

// OpenLog gives the logs of a state folder. Every call for one folder returns the same Log, so its one
// mutex orders every append and the line numbers stay unique.
func OpenLog(stateDir string) *Log { return logs.open(stateDir) }

func (l *Log) valid(id string) bool { return id == GeneralID || ValidID(id) }

func (l *Log) path(id string) string { return filepath.Join(l.dir, id, logFile) }

// Append writes ln as the next line of the log of topic id, or of General when id is "". It returns the
// line's number. It is the only write.
func (l *Log) Append(id string, ln Line) (int, error) {
	if id == "" {
		id = GeneralID
	}
	if !l.valid(id) {
		return 0, fmt.Errorf("append to the log of %q: not a topic id", id)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	folder := filepath.Join(l.dir, id)
	if id == GeneralID {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			return 0, fmt.Errorf("create %s: %w", folder, err)
		}
	} else if err := recordExists(l.dir, id); err != nil {
		return 0, err
	}
	path := l.path(id)
	n, known := l.n[id]
	if !known {
		var err error
		if n, err = countLines(path); err != nil {
			return 0, err
		}
	}
	ln.N = n + 1
	if ln.Time.IsZero() {
		ln.Time = time.Now().UTC()
	}
	b, err := json.Marshal(ln)
	if err != nil {
		return 0, fmt.Errorf("encode a log line for topic %s: %w", id, err)
	}
	if err := appendLine(path, b); err != nil {
		delete(l.n, id) // the file may hold a part line; count it again next time
		return 0, err
	}
	l.n[id] = ln.N
	return ln.N, nil
}

// Read gives the lines of the log of id with n above after, at most limit of them. A topic that exists
// and has no log yet reads as empty; an unknown topic is ErrNotFound.
func (l *Log) Read(id string, after, limit int) ([]Line, error) {
	out := []Line{}
	err := l.scan(id, func(ln Line) bool {
		if len(out) >= limit {
			return false
		}
		if ln.N > after {
			out = append(out, ln)
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// scan calls fn with each whole line of the log of id, in order, until fn returns false.
func (l *Log) scan(id string, fn func(Line) bool) error {
	if id == "" {
		id = GeneralID
	}
	if !l.valid(id) {
		return ErrNotFound
	}
	if id != GeneralID {
		if err := recordExists(l.dir, id); err != nil {
			return err
		}
	}
	return scanJSONL(l.path(id), fn)
}

// recordExists is ErrNotFound when dir holds no topic record for id.
func recordExists(dir, id string) error {
	if _, err := os.Stat(filepath.Join(dir, id, recordFile)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return fmt.Errorf("check topic %s: %w", id, err)
	}
	return nil
}

// appendLine adds b and a newline to the end of path, creating it.
func appendLine(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	_, werr := f.Write(append(b, '\n'))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("append to %s: %w", path, werr)
	}
	return nil
}

// scanJSONL calls fn with each whole decodable line of path, in order, until fn returns false. A missing file is empty.
func scanJSONL[T any](path string, fn func(T) bool) error {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		raw, err := br.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil // a part line at the end is not a line yet
			}
			return fmt.Errorf("read %s: %w", path, err)
		}
		var v T
		if json.Unmarshal(bytes.TrimSpace(raw), &v) != nil {
			continue
		}
		if !fn(v) {
			return nil
		}
	}
}

func countLines(path string) (int, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	n := 0
	br := bufio.NewReaderSize(f, 64<<10)
	for {
		_, err := br.ReadBytes('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return n, nil
			}
			return 0, fmt.Errorf("read %s: %w", path, err)
		}
		n++
	}
}
