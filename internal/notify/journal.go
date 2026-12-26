package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const (
	journalName = "notify.jsonl"

	OutcomeSent   = "sent"
	OutcomeFailed = "failed"
	OutcomeQuiet  = "quiet"
	OutcomeHeld   = "held"
)

// Entry is one journal line: a decision about one notification.
type Entry struct {
	Notification
	Kind    string `json:"kind"`
	Outcome string `json:"outcome"`
	Error   string `json:"error,omitempty"`
	// APNsDevices is the registrations Apple accepted; set, 0 included, only on a sent +apns line.
	APNsDevices *int `json:"apns_devices,omitempty"`
}

// journal is log/notify.jsonl. A line is written in one append, then readers are woken.
type journal struct {
	path string

	mu      sync.Mutex
	changed chan struct{}
}

func newJournal(stateDir string) *journal {
	return &journal{path: filepath.Join(stateDir, "log", journalName), changed: make(chan struct{})}
}

func (j *journal) append(e Entry) error {
	b, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("encode a journal line: %w", err)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(j.path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(j.path), err)
	}
	f, err := os.OpenFile(j.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open %s: %w", j.path, err)
	}
	_, werr := f.Write(append(b, '\n'))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("write %s: %w", j.path, werr)
	}
	close(j.changed)
	j.changed = make(chan struct{})
	return nil
}

func (j *journal) wake() <-chan struct{} {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.changed
}

type LogParams struct {
	Follow bool `json:"follow"`
}

type LogResult struct {
	Count int `json:"count"`
}

// stream sends each journal line, oldest first, as one event. With follow it then sends each new
// line once until the caller goes away.
func (j *journal) stream(ctx context.Context, req serve.Request, st *serve.Stream) (any, error) {
	var p LogParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `notify.log params are {"follow"}`, Hint: "see docs/PROTOCOL.md"}
		}
	}
	var off int64
	count := 0
	for {
		wake := j.wake()
		lines, next, err := readLines(j.path, off)
		if err != nil {
			return nil, err
		}
		off = next
		for _, l := range lines {
			if err := st.Event(json.RawMessage(l)); err != nil {
				return nil, err
			}
			count++
		}
		if !p.Follow {
			return LogResult{Count: count}, nil
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-st.Done():
			return nil, nil
		}
	}
}

// readLines gives the whole lines of path from off, and the offset after the last of them.
func readLines(path string, off int64) ([][]byte, int64, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, off, nil
	}
	if err != nil {
		return nil, off, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return nil, off, fmt.Errorf("read %s: %w", path, err)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, off, fmt.Errorf("read %s: %w", path, err)
	}
	end := bytes.LastIndexByte(b, '\n') + 1
	var lines [][]byte
	for _, l := range bytes.Split(b[:end], []byte{'\n'}) {
		if len(l) > 0 {
			lines = append(lines, l)
		}
	}
	return lines, off + int64(end), nil
}
