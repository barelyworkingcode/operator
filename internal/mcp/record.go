package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const RecordFileName = "mcp-record.jsonl"

// Kinds of record entry.
const (
	KindGrant  = "grant"
	KindRevoke = "revoke"
	KindRotate = "rotate"
	KindDrop   = "drop"
	KindCall   = "call"
	KindList   = "list"
	KindFrame  = "frame" // a frame the tailnet listener does not serve
)

// Outcomes of a call or a list.
const (
	OutcomeOK           = "ok"
	OutcomeDenied       = "denied"
	OutcomeUnauthorized = "unauthorized"
)

// RecordEntry is one line of the record. It holds names only: never a credential, a hash or a tool argument.
type RecordEntry struct {
	Time    string `json:"time"`
	Kind    string `json:"kind"`
	Project string `json:"project,omitempty"`
	MCP     string `json:"mcp,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Who     string `json:"who,omitempty"` // the caller of a grant change or a direct call: role and session
}

var recordMu sync.Mutex // one line is one write; keep lines whole

// Record appends one line, opened for append at each call so nothing rewrites earlier lines. An error
// means the line is not known to be written: the caller refuses what it was recording.
func Record(stateDir string, e RecordEntry) error {
	if e.Time == "" {
		e.Time = time.Now().UTC().Format(time.RFC3339)
	}
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("record: %w", err)
	}
	recordMu.Lock()
	defer recordMu.Unlock()
	p := filepath.Join(stateDir, RecordFileName)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("record %s: %w", p, err)
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return fmt.Errorf("record %s: %w", p, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("record %s: %w", p, err)
	}
	return nil
}
