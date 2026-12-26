package session

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
)

// adoptTerminalConversation stores the conversation a new-session terminal made, for a tool that
// chooses its own id and names it only in its headless output. Codex writes its rollout at the first
// turn, so the node reads CODEX_HOME/sessions after the terminal ends; agy is read from its own logs.
// A terminal that held no turn leaves no file. An id taken by another session is never adopted.
func adoptTerminalConversation(rec *Record, a adapter.Adapter, since time.Time, taken func(id string) bool) error {
	if rec.Meta().Conversation != "" || since.IsZero() {
		return nil
	}
	var id string
	if a.Name() == "codex-app-server" {
		id = newestRollout(codexHome(), rec.Meta().Dir, since)
	} else if tl, ok := a.(adapter.TerminalLogger); ok {
		id = newestTerminalLog(tl.TerminalLog(os.Environ(), "*"), since, taken)
	}
	if id == "" {
		return nil
	}
	return rec.setConversation(id)
}

// fileClockSlack covers a file time from the kernel's coarse clock, which can read a little before
// the start time the node took after it started the tool.
const fileClockSlack = time.Second

// newestTerminalLog is the conversation, not taken, whose log under pattern (one * for the id)
// changed last, at or after since.
func newestTerminalLog(pattern string, since time.Time, taken func(id string) bool) string {
	before, after, ok := strings.Cut(pattern, "*")
	if !ok {
		return ""
	}
	paths, _ := filepath.Glob(pattern)
	since = since.Add(-fileClockSlack)
	var id string
	var newest time.Time
	for _, p := range paths {
		c := strings.TrimSuffix(strings.TrimPrefix(p, before), after)
		info, err := os.Stat(p)
		if err != nil || info.ModTime().Before(since) || !info.ModTime().After(newest) || taken(c) {
			continue
		}
		id, newest = c, info.ModTime()
	}
	return id
}

func codexHome() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(h, ".codex")
}

// newestRollout is the id of the latest thread under home/sessions that began at or after since in dir.
func newestRollout(home, dir string, since time.Time) string {
	if home == "" {
		return ""
	}
	want := realPath(dir)
	var id string
	var newest time.Time
	_ = filepath.WalkDir(filepath.Join(home, "sessions"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		if info, ierr := d.Info(); ierr != nil || info.ModTime().Before(since) {
			return nil
		}
		meta, ok := rolloutMeta(path)
		if ok && meta.At.After(newest) && !meta.At.Before(since) && realPath(meta.Cwd) == want {
			id, newest = meta.ID, meta.At
		}
		return nil
	})
	return id
}

type rolloutHead struct {
	ID  string
	Cwd string
	At  time.Time
}

// rolloutMeta reads the session_meta line that opens a rollout file.
func rolloutMeta(path string) (rolloutHead, bool) {
	f, err := os.Open(path)
	if err != nil {
		return rolloutHead{}, false
	}
	defer f.Close()
	var line struct {
		Type    string `json:"type"`
		Payload struct {
			ID        string    `json:"id"`
			Cwd       string    `json:"cwd"`
			Timestamp time.Time `json:"timestamp"`
		} `json:"payload"`
	}
	if json.NewDecoder(f).Decode(&line) != nil || line.Type != "session_meta" || line.Payload.ID == "" {
		return rolloutHead{}, false
	}
	return rolloutHead{ID: line.Payload.ID, Cwd: line.Payload.Cwd, At: line.Payload.Timestamp}, true
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}
