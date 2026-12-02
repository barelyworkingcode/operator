package chiefdir

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
)

// WindowCap is the working window the folder's .claude/settings.json caps the model to, in tokens.
// It is 0 when the file is missing or unreadable, or sets no positive number.
func WindowCap(dir string) int {
	b, err := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	if err != nil {
		return 0
	}
	var s struct {
		Env map[string]string `json:"env"`
	}
	if json.Unmarshal(b, &s) != nil {
		return 0
	}
	n, err := strconv.Atoi(s.Env["CLAUDE_CODE_AUTO_COMPACT_WINDOW"])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}
