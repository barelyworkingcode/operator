package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const (
	trashDir        = "trash"
	trashTimeFormat = "20060102T150405Z"
	trashAttempts   = 1000
)

type KillParams struct {
	Name string `json:"name"`
}

type KillResult struct {
	Name    string `json:"name"`
	State   State  `json:"state"`
	Reason  string `json:"reason"`
	Changed bool   `json:"changed"`
	Trash   string `json:"trash"`

	WasBusy  bool   `json:"was_busy,omitempty"`
	LastLine string `json:"last_line,omitempty"` // what a busy session last produced
}

// kill ends the harness as stop does, then moves the session folder to the trash. Nothing is
// deleted. The name stays unavailable to other requests from the first step on.
//
// While it waits for the group to die it holds no lock: not the Manager's, and not sendMu,
// which a send blocked in a stdin write holds. Stop needs only the process's own short lock.
// The dying group makes the blocked write fail, and that send ends by itself.
func (m *Manager) kill(ctx context.Context, req serve.Request) (any, error) {
	var p KillParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`kill params are {"name"}`)
	}
	rec, run, err := m.beginKill(p.Name)
	if err != nil {
		return nil, err
	}
	again := fmt.Sprintf("run op kill local/%s again, or move the folder by hand", p.Name)

	before := rec.Status()
	wasBusy := before.State == Busy
	changed := false
	if run != nil {
		select {
		case <-run.Done():
		default:
			changed = true
			if err := run.Stop(ctx, "killed"); err != nil {
				m.endKill(p.Name)
				m.log(p.Name, "session.kill", "error", fmt.Sprintf("cannot stop session %s (%s)", p.Name, rec.Dir()), req.Trace, err)
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("stop %s: %v", p.Name, err), Hint: again}
			}
		}
	}

	rec.mu.Lock()
	m.retainOwnerWait(rec)
	rec.mu.Unlock()
	trash, err := m.moveToTrash(rec)
	if err != nil {
		m.endKill(p.Name)
		m.log(p.Name, "session.kill", "error", fmt.Sprintf("cannot move session %s out of %s", p.Name, rec.Dir()), req.Trace, err)
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: again}
	}
	m.log(p.Name, "session.kill", "info", fmt.Sprintf("session %s killed", p.Name), req.Trace, nil)
	m.cancelWaitsOf(p.Name)
	m.sweepPairs("kill")
	st := rec.Status()
	lastLine := ""
	if wasBusy {
		lastLine = before.LastLine
	}
	return KillResult{Name: p.Name, State: st.State, Reason: st.Reason, Changed: changed, Trash: trash, WasBusy: wasBusy, LastLine: lastLine}, nil
}

// beginKill marks the entry as being killed, so a new request for the name answers not_found.
func (m *Manager) beginKill(name string) (*Record, Running, error) {
	if ValidName(name) != nil {
		return nil, nil, notFound(name)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, err := m.entry(name)
	if err != nil {
		return nil, nil, err
	}
	e.killing = true
	return e.rec, e.run, nil
}

// endKill gives the name back after a kill that could not finish; the session stays in place.
func (m *Manager) endKill(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.entries[name]; ok {
		e.killing = false
	}
}

// moveToTrash renames the folder to <trash>/<name>-<time>, then drops the entry.
func (m *Manager) moveToTrash(rec *Record) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec.mu.Lock()
	defer rec.mu.Unlock()

	dest, err := trashDestination(rec, filepath.Join(filepath.Dir(m.root), trashDir))
	if err != nil {
		return "", err
	}
	if err := raiseFloor(m.root, m.seq.Last()); err != nil {
		return "", fmt.Errorf("cannot move %s to %s: cannot record the event counter: %w", rec.dir, dest, err)
	}
	err = os.Rename(rec.dir, dest)
	if errors.Is(err, syscall.EXDEV) {
		// A worker mounts sessions on its own volume. Keep the move atomic on that volume.
		dest, err = trashDestination(rec, filepath.Join(m.root, ".trash"))
		if err != nil {
			return "", err
		}
		err = os.Rename(rec.dir, dest)
	}
	if err != nil {
		return "", fmt.Errorf("cannot move %s to %s: %w", rec.dir, dest, err)
	}
	rec.markRemoved(dest)
	delete(m.entries, rec.meta.Name)
	m.notices.mu.Lock()
	delete(m.notices.helpers, rec.meta.Name)
	m.notices.mu.Unlock()
	return dest, nil
}

func trashDestination(rec *Record, root string) (string, error) {
	if err := os.MkdirAll(root, dirMode); err != nil {
		return "", fmt.Errorf("cannot move %s to %s: cannot create %s: %w", rec.dir, root, root, err)
	}
	stem := filepath.Join(root, rec.meta.Name+"-"+time.Now().UTC().Format(trashTimeFormat))
	dest := stem
	for n := 2; ; n++ {
		if _, err := os.Lstat(dest); os.IsNotExist(err) {
			return dest, nil
		}
		if n > trashAttempts {
			return "", fmt.Errorf("cannot move %s to %s: no free name", rec.dir, stem)
		}
		dest = fmt.Sprintf("%s-%d", stem, n)
	}
}
