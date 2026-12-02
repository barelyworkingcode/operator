package main

import (
	"go/token"
	"os"
	"path/filepath"
	"testing"
)

func TestHintVerbs(t *testing.T) {
	const goHdr = "package x\n\nvar s = "
	cases := []struct {
		name  string
		files map[string]string
		bad   int
	}{
		{"verb resolves", map[string]string{"internal/x/x.go": goHdr + `"run: op node show"` + "\n"}, 0},
		{"verb with args", map[string]string{"internal/x/x.go": goHdr + `"run: op topic show 12"` + "\n"}, 0},
		{"missing verb", map[string]string{"internal/x/x.go": goHdr + `"run: op mesh"` + "\n"}, 1},
		{"noun without sub-verb", map[string]string{"internal/x/x.go": goHdr + `"run: op topic"` + "\n"}, 1},
		{"comment not scanned", map[string]string{"internal/x/x.go": "package x\n\n// run: op mesh\n"}, 0},
		{"test file not scanned", map[string]string{"internal/x/x_test.go": goHdr + `"run: op mesh"` + "\n"}, 0},
		{"newest stock scanned", map[string]string{"internal/chiefdir/stock/CLAUDE.v2.md": "run `op mesh`\n"}, 1},
		{"old stock not scanned", map[string]string{"internal/chiefdir/stock/CLAUDE.v1.md": "run `op mesh`\n", "internal/chiefdir/stock/CLAUDE.v2.md": "run `op node show`\n"}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			os.MkdirAll(filepath.Join(root, "internal/session"), 0o755)
			os.WriteFile(filepath.Join(root, "internal/session/chief.md"), nil, 0o644)
			for n, b := range c.files {
				p := filepath.Join(root, n)
				os.MkdirAll(filepath.Dir(p), 0o755)
				os.WriteFile(p, []byte(b), 0o644)
			}
			l := &linter{root: root, fset: token.NewFileSet()}
			l.hintVerbs()
			if l.bad != c.bad {
				t.Fatalf("%d problems, want %d", l.bad, c.bad)
			}
		})
	}
}
