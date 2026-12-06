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

// adoptTerminalConversation stores the conversation a new-session Codex terminal made. Codex
// chooses the thread id and writes its rollout at the first turn, so the node learns the id by
// reading CODEX_HOME/sessions after the terminal ends. A terminal that held no turn leaves no rollout.
func adoptTerminalConversation(rec *Record, a adapter.Adapter, since time.Time) error {
	if a.Name() != "codex-app-server" || rec.Meta().Conversation != "" || since.IsZero() {
		return nil
	}
	id := newestRollout(codexHome(), rec.Meta().Dir, since)
	if id == "" {
		return nil
	}
	return rec.setConversation(id)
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
