package mockup

// verb: page mockup
// owns: internal/cli/mockup/, internal/page/mockup.go

import (
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestPageMockupOK(t *testing.T) {
	t.Parallel()
	n := mockupNode(t, "demo")
	n.MustOp(t, "page", "mockup", "demo")
}

// mockupNode is a fourth node that serves the page and records a chief folder holding mockups/<slug>/index.html.
// No chief session runs: the folder is what the verbs read.
func mockupNode(t *testing.T, slug string) *fx.Node {
	t.Helper()
	n := fx.Load(t).StartNode(t, "mock")
	n.MustOp(t, "node", "up", "--page")
	dir := filepath.Join(n.Home, "chief")
	n.MustOp(t, "chief", "set", "--tool", "claude", "--dir", dir)
	m := filepath.Join(dir, "mockups", slug)
	if err := os.MkdirAll(m, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m, "index.html"), []byte("<html><title>Demo</title></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return n
}
