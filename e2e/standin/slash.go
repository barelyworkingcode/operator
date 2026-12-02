package main

import (
	"fmt"
	"strings"
)

// slashMark tags a message that arrived as a bare slash line.
const slashMark = "\x00slash "

// slashCommands is the list the init line reports, as the real harness does.
var slashCommands = []string{"clear", "autocompact", "compact", "model", "effort"}

// isSlash is true for a user line whose text starts with "/" and carries no
// node envelope.
func isSlash(raw string) bool {
	t := strings.TrimSpace(raw)
	return strings.HasPrefix(t, "/") && unwrap(raw) == raw
}

var clears int

// slash runs a bare command line. Each command ends with a result line; /clear,
// /model and /compact first write a new init line, as the real harness does. /clear
// starts a conversation with a new id and no history; /model changes the model
// the next init and turns report.
func (h *harness) slash(line string) {
	name, arg, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "/"), " ")
	arg = strings.TrimSpace(arg)
	switch name {
	case "fixture-skill":
		// A project skill: the harness reports the exact line it received.
		h.slashResult(fmt.Sprintf("slash got: %q", line))
		return
	case "clear":
		clears++
		h.id = fmt.Sprintf("cleared-%d-%s", clears, digest(h.id)[:8])
		if !codexMode {
			touchConversation(h.id)
		}
	case "model":
		modelArg = arg
	case "effort":
		if h.slashEffort(arg) {
			return
		}
	}
	if name == "clear" || name == "model" || name == "compact" {
		init := map[string]any{
			"type": "system", "subtype": "init", "session_id": h.id, "slash_commands": slashCommands,
		}
		if m := modelName(); m != "" {
			init["model"] = m
		}
		emit(init)
	}
	h.slashResult("")
}

// slashResult ends a bare command with its result line.
func (h *harness) slashResult(text string) {
	emit(map[string]any{
		"type": "result", "subtype": "success", "is_error": false, "result": text,
		"session_id": h.id, "num_turns": 0, "duration_ms": 0,
		"usage": map[string]any{
			"input_tokens": 0, "output_tokens": 0, "cache_read_input_tokens": 0,
			"cache_creation_input_tokens": 0, "iterations": []any{},
		},
		"modelUsage": map[string]any{},
	})
}
