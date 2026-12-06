package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// conversationPath is where the stand-in keeps a conversation, as the real
// harness keeps one under the home folder: one line per message.
func conversationPath(id string) string {
	if codexMode {
		return filepath.Join(codexThreadDir(), id)
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "projects", "standin", id+".jsonl")
}

// touchConversation creates an empty conversation, as the real harness does when /clear starts a
// new one: the file exists before any message.
func touchConversation(id string) {
	if err := os.MkdirAll(filepath.Dir(conversationPath(id)), 0o700); err != nil {
		return
	}
	if f, err := os.OpenFile(conversationPath(id), os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.Close()
	}
}

// checkConversation checks the conversation state a start flag needs, as the
// real harness does. A conversation exists after its first message, or when /clear
// starts it, so --session-id fails when one exists and creates nothing itself, and --resume
// fails when there is none. Both refusals are the real harness's.
func checkConversation(id string, args []string) error {
	_, err := os.Stat(conversationPath(id))
	exists := err == nil
	for i, a := range args {
		if i+1 >= len(args) || args[i+1] != id {
			continue
		}
		switch a {
		case "--session-id":
			if exists {
				return fmt.Errorf("Error: Session ID %s is already in use.", id)
			}
		case "--resume":
			if !exists {
				return fmt.Errorf("No conversation found with session ID: %s", id)
			}
		}
	}
	return nil
}

func appendLine(path, line string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(line + "\n")
}

func readLines(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func readConversation(id string) []string { return readLines(conversationPath(id)) }

// typedPath holds the lines typed in the terminal since the headless harness last ran. The real
// tool shows them on resume; the stand-in writes them to the stream as user lines.
func typedPath(id string) string { return conversationPath(id) + ".typed" }

func rememberTyped(id, line string) { appendLine(typedPath(id), line) }

// takeTyped returns the typed lines and forgets them.
func takeTyped(id string) []string {
	p := typedPath(id)
	out := readLines(p)
	_ = os.Remove(p)
	return out
}

func remember(id, line string) { appendLine(conversationPath(id), line) }

func recallReply(earlier []string) string {
	return "recall: " + strings.Join(earlier, " | ")
}
