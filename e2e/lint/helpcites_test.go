package main

import (
	"go/token"
	"os"
	"path/filepath"
	"testing"
)

func TestHelpCites(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		bad   int
	}{
		{"holds the token", map[string]string{"help-data.js": `{cite:"a.js|foo(\"x\")"}`, "a.js": `foo("x")`}, 0},
		{"token gone", map[string]string{"help-data.js": `{cite:"a.js|foo"}`, "a.js": `bar`}, 1},
		{"file missing", map[string]string{"help-data.js": `{cite:"b.js|foo"}`, "a.js": `foo`}, 1},
		{"file outside static", map[string]string{"help-data.js": `{cite:"../x.js|foo"}`}, 1},
		{"no token", map[string]string{"help-data.js": `{cite:"a.js"}`, "a.js": `foo`}, 1},
		{"two on a line, one stale", map[string]string{"help-data.js": `{cite:"a.js|foo"},{cite:"a.js|zzz"}`, "a.js": `foo`}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, staticDir)
			os.MkdirAll(dir, 0o755)
			for n, b := range c.files {
				os.WriteFile(filepath.Join(dir, n), []byte(b), 0o644)
			}
			l := &linter{root: root, fset: token.NewFileSet()}
			l.helpCites()
			if l.bad != c.bad {
				t.Fatalf("%d problems, want %d", l.bad, c.bad)
			}
		})
	}
}
