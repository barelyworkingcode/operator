package repair

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	claudeAdapter = "claude-stream-json"
	maxLineBytes  = 64 << 20
)

// findStubs lists the conversation files of sessions that hold no assistant turn, for sessions
// whose meta says the conversation was started by a command and holds no message.
func (u *runner) findStubs() []Stub {
	out := []Stub{}
	projects := filepath.Join(u.claudeDir(), "projects")
	for _, name := range u.sessionDirs() {
		m, err := readMeta(filepath.Join(u.o.StateDir, "sessions", name, "meta.json"))
		if err != nil || m.Adapter != claudeAdapter || !m.ConversationEmpty || !plainName(m.Conversation) {
			continue
		}
		for _, file := range conversationFiles(projects, m.Conversation) {
			if isStub(file) {
				out = append(out, Stub{Session: name, Conversation: m.Conversation, File: file})
			}
		}
	}
	return out
}

func (u *runner) claudeDir() string {
	if u.o.ClaudeConfigDir != "" {
		return u.o.ClaudeConfigDir
	}
	home := u.o.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, ".claude")
}

// plainName is true for a conversation id that cannot reach outside a project folder.
func plainName(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\`+"\x00")
}

// conversationFiles finds <projects>/*/<id>.jsonl, as HasConversation does, and returns the paths.
func conversationFiles(projects, id string) []string {
	ents, err := os.ReadDir(projects)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join(projects, e.Name(), id+".jsonl")
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			out = append(out, p)
		}
	}
	return out
}

// isStub is true when the file is empty or no line is JSON with "type":"assistant". A line that
// is not JSON counts as a turn, and so does a line too long to read: both keep the file.
func isStub(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), maxLineBytes)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var l struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(line), &l) != nil || l.Type == "assistant" {
			return false
		}
	}
	return sc.Err() == nil
}

// asideStubs renames each stub to <file>.aside-<stamp>. The new name does not end in .jsonl, so
// the tool starts the conversation as new. A file that gained a turn since detection stays.
func (u *runner) asideStubs() {
	for _, s := range u.r.State.Stubs {
		if !isStub(s.File) {
			continue
		}
		to, err := moveAside(s.File, "aside", u.stamp)
		if err != nil {
			u.r.Add(&u.r.CouldNotFix, "stub_conversation", fmt.Sprintf("could not move the stub conversation of %s aside: %v", s.Session, err), "")
			continue
		}
		u.r.Add(&u.r.Fixed, "stub_conversation",
			fmt.Sprintf("session %s: moved the stub conversation %s to %s", s.Session, s.File, to), "")
	}
}
