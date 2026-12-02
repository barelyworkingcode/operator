package telemetry

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"
)

const (
	defaultMaxBytes = 10 << 20
	keepRotated     = 5
	maxBytesEnv     = "OP_LOG_MAX_BYTES"
)

type Entry struct {
	Time       time.Time
	Level      string
	Msg        string
	Op         string
	Status     string
	DurationMS int64
	Trace      string
	Error      string
	Session    string // the session the line is about; omitted when empty
}

type Logger interface {
	Log(Entry) error
}

func NewTrace() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("trace id: %v", err))
	}
	return hex.EncodeToString(b[:])
}

type line struct {
	Time       string `json:"time"`
	Level      string `json:"level"`
	Msg        string `json:"msg"`
	Op         string `json:"op"`
	Status     string `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	Trace      string `json:"trace"`
	Error      string `json:"error,omitempty"`
	Session    string `json:"session,omitempty"`
}

type jsonl struct{ path string }

func NewJSONL(path string) Logger { return jsonl{path} }

func Unavailable(err error) Logger { return unavailable{err} }

type unavailable struct{ err error }

func (u unavailable) Log(Entry) error { return u.err }

func (l jsonl) Log(e Entry) error {
	b, err := json.Marshal(line{
		Time:       e.Time.UTC().Format(time.RFC3339Nano),
		Level:      e.Level,
		Msg:        e.Msg,
		Op:         e.Op,
		Status:     e.Status,
		DurationMS: e.DurationMS,
		Trace:      e.Trace,
		Error:      e.Error,
		Session:    e.Session,
	})
	if err != nil {
		return err
	}
	rotate(l.path, maxBytes())
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	// One Write call on an O_APPEND file keeps concurrent lines whole.
	_, werr := f.Write(append(b, '\n'))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

func maxBytes() int64 {
	if n, err := strconv.ParseInt(os.Getenv(maxBytesEnv), 10, 64); err == nil && n > 0 {
		return n
	}
	return defaultMaxBytes
}

// Any failure abandons the rotation: logging must not fail because of it.
func rotate(path string, limit int64) {
	if !larger(path, limit) {
		return
	}
	name := func(i int) string { return path + "." + strconv.Itoa(i) }
	if err := os.Remove(name(keepRotated)); err != nil && !os.IsNotExist(err) {
		return
	}
	for i := keepRotated - 1; i >= 1; i-- {
		if err := os.Rename(name(i), name(i+1)); err != nil && !os.IsNotExist(err) {
			return
		}
	}
	// Another command may have rotated while the older files shifted.
	if larger(path, limit) {
		_ = os.Rename(path, name(1))
	}
}

func larger(path string, limit int64) bool {
	info, err := os.Stat(path)
	return err == nil && info.Size() > limit
}

// Tap wraps a Logger and wakes a follower after each line it writes.
type Tap struct {
	l Logger

	mu      sync.Mutex
	changed chan struct{}
}

func NewTap(l Logger) *Tap { return &Tap{l: l, changed: make(chan struct{})} }

// Log writes through the wrapped Logger, then wakes Changed whether or not the write worked.
func (t *Tap) Log(e Entry) error {
	err := t.l.Log(e)
	t.mu.Lock()
	close(t.changed)
	t.changed = make(chan struct{})
	t.mu.Unlock()
	return err
}

// Changed is closed after the next line. Take a new channel after each wake, and before reading.
func (t *Tap) Changed() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.changed
}
