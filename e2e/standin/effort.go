package main

import (
	"slices"
)

// claudeEfforts are the levels /effort takes, as measured. A mode such as ultracode is not one.
var claudeEfforts = []string{"low", "medium", "high", "xhigh", "max", "auto"}

func effortSeenReply() string {
	return "effort: " + codexEffortSeen()
}

// slashEffort notes /effort in an assistant line, as the real harness does, and
// answers a bad level with text, not an error. It reports whether the command
// is already answered.
func (h *harness) slashEffort(arg string) bool {
	emit(map[string]any{"type": "assistant", "local_command_run": map[string]any{"command": "effort", "args": arg},
		"message": map[string]any{"role": "assistant", "content": []any{}}})
	if !slices.Contains(claudeEfforts, arg) {
		h.slashResult("Invalid argument: " + arg)
		return true
	}
	return false
}
