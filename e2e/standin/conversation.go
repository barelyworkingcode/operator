package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// conversationPath is where the stand-in keeps a conversation, as the real
// harness keeps one under the home folder: one Claude user line per message.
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

// readConversation is the user text of each message in the conversation, oldest first.
func readConversation(id string) []string {
	var out []string
	for _, l := range readLines(conversationPath(id)) {
		var e struct {
			Type    string `json:"type"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(l), &e) == nil && e.Type == "user" {
			out = append(out, e.Message.Content)
		}
	}
	return out
}

// remember appends a message to the conversation as the real tool keeps it: a Claude user line.
func remember(id, text string) {
	b, _ := json.Marshal(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
	appendLine(conversationPath(id), string(b))
}

func recallReply(earlier []string) string {
	return "recall: " + strings.Join(earlier, " | ")
}

// claudeTyped logs each line of standin-typed in the working folder to the conversation file as a turn typed
// in the terminal: the user line and the assistant's reply "typed: <line>".
func claudeTyped(id string) {
	for _, l := range readLines("standin-typed") {
		remember(id, l)
		reply, _ := json.Marshal(map[string]any{"type": "assistant", "message": map[string]any{
			"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "typed: " + l}},
		}})
		appendLine(conversationPath(id), string(reply))
	}
}
