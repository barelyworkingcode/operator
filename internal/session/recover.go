package session

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	osproc "barelyworkingcode/operator/internal/proc"
)

// leftoverGrace is how long a leftover harness gets after SIGTERM; op stop gives the same.
const leftoverGrace = 10 * time.Second

// recoverParallel caps how many folders Recover works on at once.
const recoverParallel = 8

// Recover makes the disk true after a node restart. It ends each leftover harness whose recorded
// identity still matches, marks each session that was live as dead (node_restart), removes temp
// files and messages that had no receipt, and loads every folder. It starts no harness.
// Only a sessions folder that cannot be read is an error.
func (m *Manager) Recover(ctx context.Context) error {
	if err := m.loadSeq(); err != nil {
		return err
	}
	m.removeTemp(m.root, "")
	names, err := m.folderNames()
	if err != nil {
		return err
	}
	recs := make([]*Record, len(names))
	var wg sync.WaitGroup
	// A crash can leave many live sessions; each check runs ps, so cap the parallel work.
	sem := make(chan struct{}, recoverParallel)
	for i, name := range names {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			rec, err := m.recoverFolder(ctx, name, true)
			if err != nil {
				m.log(name, "session.recover", "error", "cannot read session "+name, "", err)
				return
			}
			recs[i] = rec
		}()
	}
	wg.Wait()

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, rec := range recs {
		if rec == nil {
			continue
		}
		if _, ok := m.entries[rec.Name()]; !ok {
			m.add(rec, nil)
		}
	}
	return nil
}

// recoverFolder runs the whole recovery of one session folder. A session that was live comes
// back dead; one that had ended comes back as it was. Only the start-time pass (endLeftovers)
// may end a process: a folder first seen while the node runs may be a hand copy of a live
// session's folder, whose recorded identity matches the original's live harness.
func (m *Manager) recoverFolder(ctx context.Context, name string, endLeftovers bool) (*Record, error) {
	if err := m.loadSeq(); err != nil {
		return nil, err
	}
	dir := filepath.Join(m.root, name)
	for _, d := range []string{dir, filepath.Join(dir, inboxDir), filepath.Join(dir, sentDir)} {
		m.removeTemp(d, name)
	}
	rec, err := openRecord(m.root, name, m.seq)
	if err != nil {
		return nil, err
	}
	if err := rec.ensureGUID(); err != nil {
		return nil, err
	}
	st := rec.Status()
	if st.State.Ended() {
		return rec, nil
	}
	if endLeftovers {
		m.endLeftover(ctx, name, st)
	} else {
		m.log(name, "session.leftover", "warn", fmt.Sprintf("session folder %s was added while the node runs; nothing was ended", name), "", nil)
	}
	err = rec.Update(Event{Kind: EventState, State: Dead, Reason: "node_restart"}, func(s *Status) {
		s.State, s.Reason, s.ExitCode = Dead, "node_restart", nil
	})
	if err != nil {
		return nil, err
	}
	m.log(name, "session.recover", "info", fmt.Sprintf("session %s dead reason=node_restart", name), "", nil)
	if endLeftovers {
		m.noteCrashed(rec, st)
	}
	m.removeUnreceipted(rec)
	return rec, nil
}

// removeTemp deletes the files that a write by temp-and-rename left when the node died. The
// session is empty for the sessions folder itself.
func (m *Manager) removeTemp(dir, session string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), ".") || !strings.Contains(e.Name(), ".tmp-") {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			m.log(session, "session.recover", "error", "cannot remove the temp file "+e.Name(), "", err)
			continue
		}
		m.log(session, "session.recover", "info", "removed the temp file "+e.Name(), "", nil)
	}
}

// removeUnreceipted deletes each message still in inbox/: no receipt was written, so the harness
// never took it, and the node never sends one again on its own.
func (m *Manager) removeUnreceipted(rec *Record) {
	dir := filepath.Join(rec.Dir(), inboxDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	name := rec.Name()
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			m.log(name, "session.recover", "error", fmt.Sprintf("cannot remove message %s of %s", id, name), "", err)
			continue
		}
		m.log(name, "session.recover", "warn", fmt.Sprintf("message %s of %s had no receipt; removed", id, name), "", nil)
	}
}

// endLeftover ends the process group the state file records, only when the process that holds
// the recorded pid is provably the same harness: same start time, same command line, and the
// recorded group. Anything else ends nothing, and the caller still marks the session dead.
func (m *Manager) endLeftover(ctx context.Context, name string, st Status) {
	const op = "session.leftover"
	skip := func(format string, a ...any) {
		m.log(name, op, "warn", fmt.Sprintf(format, a...)+"; nothing was ended", "", nil)
	}
	if st.PID == 0 {
		m.log(name, op, "info", fmt.Sprintf("no harness was recorded for %s", name), "", nil)
		return
	}
	switch {
	case st.PID <= 1 || st.PGID <= 1:
		skip("cannot check pid %d for %s: pid %d, group %d is not a harness", st.PID, name, st.PID, st.PGID)
		return
	case st.PGID == osproc.OwnGroup():
		skip("cannot check pid %d for %s: its group is the node's own", st.PID, name)
		return
	case st.ProcStart == "" || st.Cmdline == "":
		skip("cannot check pid %d for %s: no start time or command line was recorded", st.PID, name)
		return
	}
	got, err := osproc.Read(st.PID)
	switch {
	case errors.Is(err, osproc.ErrGone):
		m.log(name, op, "info", fmt.Sprintf("the harness of %s, pid %d, is gone", name, st.PID), "", nil)
		return
	case err != nil:
		skip("cannot check pid %d for %s: %v", st.PID, name, err)
		return
	case got.Start != st.ProcStart:
		skip("pid %d recorded for %s is not its harness (start time differs)", st.PID, name)
		return
	case got.Cmdline != st.Cmdline:
		skip("pid %d recorded for %s is not its harness (command line differs)", st.PID, name)
		return
	}
	pgid, err := osproc.GroupOf(st.PID)
	switch {
	case errors.Is(err, osproc.ErrGone):
		m.log(name, op, "info", fmt.Sprintf("the harness of %s, pid %d, is gone", name, st.PID), "", nil)
		return
	case err != nil:
		skip("cannot check pid %d for %s: %v", st.PID, name, err)
		return
	case pgid != st.PGID:
		skip("pid %d recorded for %s is not its harness (group differs)", st.PID, name)
		return
	}
	if err := osproc.EndGroup(ctx, st.PGID, leftoverGrace); err != nil {
		m.log(name, op, "error", fmt.Sprintf("group %d of %s is still not empty", st.PGID, name), "", err)
		return
	}
	m.log(name, op, "info", fmt.Sprintf("ended the leftover harness of %s, pid %d, group %d", name, st.PID, st.PGID), "", nil)
}
