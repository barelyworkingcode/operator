// Package usage holds the verb tests of internal/cli/usage.
package usage

// verb: usage
// owns: internal/cli/usage/, internal/usage/

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestUsageOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	var doc struct {
		Tools []struct {
			Tool    string           `json:"tool"`
			Label   string           `json:"label"`
			Windows []map[string]any `json:"windows"`
		} `json:"tools"`
	}
	r := op1.MustOpJSON(t, &doc, "usage", "--json")
	seen := map[string]bool{}
	for _, tool := range doc.Tools {
		seen[tool.Tool] = true
		if want := map[string]string{"claude": "Claude", "codex": "Codex"}[tool.Tool]; tool.Label != want {
			t.Fatalf("%s: label %q, want %q: %s", tool.Tool, tool.Label, want, r.Stdout)
		}
		if tool.Windows == nil || len(tool.Windows) != 0 {
			t.Fatalf("%s: windows %v with the poll off, want an empty array: %s", tool.Tool, tool.Windows, r.Stdout)
		}
	}
	if !seen["claude"] || !seen["codex"] {
		t.Fatalf("tools %v, want claude and codex: %s", doc.Tools, r.Stdout)
	}
	if seen["agy"] {
		t.Fatalf("agy present in tools with the poll off, want omitted: %s", r.Stdout)
	}
	txt := op1.MustOp(t, "usage")
	if !strings.Contains(txt.Stdout, "claude") || !strings.Contains(txt.Stdout, "codex") {
		t.Fatalf("usage text: %s%s", txt.Stdout, txt.Stderr)
	}
	if strings.Contains(txt.Stdout, "agy") {
		t.Fatalf("usage text mentions agy with the poll off, want omitted: %s", txt.Stdout)
	}
}
