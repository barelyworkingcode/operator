package topic

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"time"
)

const auditFile = "audit.jsonl"

// Actor is who asked for a lifecycle action, as the node proved it.
type Actor struct {
	Role    string `json:"role"`
	Node    string `json:"node"`
	Session string `json:"session"`
}

// AuditRow is one line of a topic's lifecycle audit. It holds no message text: the argv of a start is the canonical
// command with the message replaced, and Reason is a stable protocol code.
type AuditRow struct {
	N           int       `json:"n"`
	Time        time.Time `json:"time"` // UTC
	EventID     string    `json:"event_id"`
	Actor       Actor     `json:"actor"`
	Action      string    `json:"action"`  // start | stop | resume | kill
	Target      string    `json:"target"`  // <node>/<name>
	Outcome     string    `json:"outcome"` // ok | denied | failed | pending
	Reason      string    `json:"reason,omitempty"`
	InitiatedBy *Actor    `json:"initiated_by,omitempty"`
	Argv        []string  `json:"argv,omitempty"`
}

// Audit is the lifecycle audits of one node. It has Append and Read and nothing else: no method truncates, edits or
// removes a row, and the file is opened for append only.
type Audit struct {
	dir string
	mu  sync.Mutex
}

var (
	auditsMu sync.Mutex
	audits   = map[string]*Audit{}
)

// OpenAudit gives the audits of a state folder; every call for one folder returns the same Audit, so one mutex
// orders every append and the row numbers stay unique.
func OpenAudit(stateDir string) *Audit {
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		abs = stateDir
	}
	auditsMu.Lock()
	defer auditsMu.Unlock()
	if a, ok := audits[abs]; ok {
		return a
	}
	a := &Audit{dir: filepath.Join(abs, topicsDir)}
	audits[abs] = a
	return a
}

func (a *Audit) path(id string) string { return filepath.Join(a.dir, id, auditFile) }

// checkTopic is ErrNotFound for an id that is not a topic of this node. General has no audit.
func (a *Audit) checkTopic(id string) error {
	if !ValidID(id) {
		return ErrNotFound
	}
	return recordExists(a.dir, id)
}

// Append writes row as the next row of the audit of topic id and returns its number. A row with the same event id
// and outcome that is already there is not written again: it returns that row's number, so a retry is safe.
func (a *Audit) Append(id string, row AuditRow) (int, error) {
	if err := a.checkTopic(id); err != nil {
		return 0, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rows, err := a.readAll(id)
	if err != nil {
		return 0, err
	}
	for _, r := range rows {
		if row.EventID != "" && r.EventID == row.EventID && r.Outcome == row.Outcome {
			return r.N, nil
		}
	}
	n := 0
	if len(rows) > 0 {
		n = rows[len(rows)-1].N
	}
	row.N = n + 1
	if row.Time.IsZero() {
		row.Time = time.Now().UTC()
	}
	b, err := json.Marshal(row)
	if err != nil {
		return 0, fmt.Errorf("encode an audit row for topic %s: %w", id, err)
	}
	if err := appendLine(a.path(id), b); err != nil {
		return 0, err
	}
	return row.N, nil
}

// Read gives the rows of topic id numbered above after, at most limit of them. A topic with no audit yet reads as
// empty; an unknown topic is ErrNotFound.
func (a *Audit) Read(id string, after, limit int) ([]AuditRow, error) {
	if err := a.checkTopic(id); err != nil {
		return nil, err
	}
	a.mu.Lock()
	rows, err := a.readAll(id)
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	out := []AuditRow{}
	for _, r := range rows {
		if r.N > after && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

func (a *Audit) readAll(id string) ([]AuditRow, error) {
	var rows []AuditRow
	err := scanJSONL(a.path(id), func(r AuditRow) bool { rows = append(rows, r); return true })
	if err != nil {
		return nil, err
	}
	return rows, nil
}
