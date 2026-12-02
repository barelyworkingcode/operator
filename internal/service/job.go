package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"time"
	"unicode"

	"barelyworkingcode/operator/internal/protocol"
)

// Limits of the job table (docs/DESIGN.md section 23, Jobs).
const (
	QueueLimit    = 16
	NodeCap       = 4
	KeepEnded     = 64
	LiveInputCap  = 1 << 30
	UploadTimeout = 60 * time.Second
	TombstoneFor  = time.Hour
	DefaultTTL    = 900 * time.Second
	TTLEnv        = "OP_SERVICE_TTL"

	maxParamsBytes = 4096
	maxParamKeys   = 16
	maxParamString = 256
)

var (
	jobIDRule    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	paramKeyRule = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
	allStates    = map[string]bool{StateUploading: true, StateQueued: true, StateRunning: true, StateDone: true, StateFailed: true, StateExpired: true}
)

// Job is what the node knows of one job. The engine's mutex guards it; the struct holds no lock, so
// buildEnv takes a copy.
type Job struct {
	ID        string
	Owner     string
	Interface string
	InType    string
	OutType   string
	Dir       string // <state>/service/jobs/<id>
	Trace     string
	Entry     Entry

	Size     int64
	Received int64
	OutSize  int64
	State    string
	Reason   string
	Message  string
	ExitCode int

	Created time.Time
	Ended   time.Time
}

// tracked is a Job with the parts that only the engine touches.
type tracked struct {
	Job
	changed   chan struct{} // closed and replaced on every change, so a long poll wakes without a sleep loop
	cancel    context.CancelFunc
	exited    chan struct{} // closed when the command's run has returned
	inputLive bool
	timers    [3]*time.Timer // upload, expiry, tombstone
}

const (
	timerUpload = iota
	timerExpiry
	timerTombstone
)

func (t *tracked) setTimer(slot int, d time.Duration, f func()) {
	t.stopTimer(slot)
	t.timers[slot] = time.AfterFunc(d, f)
}

func (t *tracked) stopTimer(slot int) {
	if t.timers[slot] != nil {
		t.timers[slot].Stop()
		t.timers[slot] = nil
	}
}

func terminal(state string) bool {
	return state == StateDone || state == StateFailed || state == StateExpired
}

// ownerKey names the submitter from the node-stamped caller, never from a frame field.
func ownerKey(c protocol.Caller) string {
	return c.Carrier + "\x00" + c.Device + "\x00" + c.Node + "\x00" + c.Session
}

func badParams(format string, a ...any) error {
	return &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf(format, a...)}
}

// parseJobID is the check before any path is built from an id.
func parseJobID(id string) (string, error) {
	if !jobIDRule.MatchString(id) {
		return "", badParams("job must be 32 lowercase hex characters")
	}
	return id, nil
}

// validateParams re-encodes the caller's params object under the contract's rules.
func validateParams(raw json.RawMessage) ([]byte, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return []byte("{}"), nil
	}
	if len(raw) > maxParamsBytes {
		return nil, badParams("params are longer than %d bytes", maxParamsBytes)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, badParams("params must be a JSON object")
	}
	if len(m) > maxParamKeys {
		return nil, badParams("params hold more than %d keys", maxParamKeys)
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if !paramKeyRule.MatchString(k) {
			return nil, badParams("param key %q must be a lowercase name of at most 32 characters", k)
		}
		val, err := paramValue(k, v)
		if err != nil {
			return nil, err
		}
		out[k] = val
	}
	b, err := json.Marshal(out)
	if err != nil || len(b) > maxParamsBytes {
		return nil, badParams("params are longer than %d bytes", maxParamsBytes)
	}
	return b, nil
}

func paramValue(key string, v json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(v))
	dec.UseNumber()
	var x any
	if err := dec.Decode(&x); err != nil {
		return nil, badParams("param %q is not valid JSON", key)
	}
	switch val := x.(type) {
	case bool, json.Number:
		return val, nil
	case string:
		if len(val) > maxParamString {
			return nil, badParams("param %q is longer than %d bytes", key, maxParamString)
		}
		for _, r := range val {
			if unicode.IsControl(r) {
				return nil, badParams("param %q holds a control character", key)
			}
		}
		return val, nil
	}
	return nil, badParams("param %q must be a string, a number or a boolean", key)
}
