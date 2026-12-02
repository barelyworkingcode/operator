package main

import (
	"os"
	"path/filepath"
	"strings"
)

// appended is the text of --append-system-prompt; appendedSet is false when
// the flag was absent.
var (
	appended    string
	appendedSet bool
)

// promptHas answers prompt-has: prompt:none when --append-system-prompt was
// absent, else prompt:yes or prompt:no for whether the text holds needle.
func promptHas(needle string) string {
	switch {
	case !appendedSet:
		return "prompt:none"
	case strings.Contains(appended, needle):
		return "prompt:yes"
	}
	return "prompt:no"
}

// contextHas answers context-has: yes or no for whether needle is in CLAUDE.md of the working
// folder once its @path imports are expanded, as Claude Code loads it at every start, resume and
// clear. A line that is only @path imports that file, relative to the importing file.
func contextHas(needle string) string {
	if strings.Contains(expandImports("CLAUDE.md", 0), needle) {
		return "context:yes"
	}
	return "context:no"
}

func expandImports(path string, depth int) string {
	b, err := os.ReadFile(path)
	if err != nil || depth > 4 {
		return ""
	}
	var out strings.Builder
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "@"); ok && rest != "" && !strings.ContainsAny(rest, " \t") {
			out.WriteString(expandImports(filepath.Join(filepath.Dir(path), rest), depth+1))
			continue
		}
		out.WriteString(line + "\n")
	}
	return out.String()
}
