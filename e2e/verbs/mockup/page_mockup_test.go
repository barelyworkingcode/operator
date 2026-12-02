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
	if r := n.Op(t, "page", "mockup", "demo"); r.Exit != 0 {
		t.Fatalf("page mockup: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}

// mockupNode is a fourth node that serves the page and records a chief folder holding mockups/<slug>/index.html.
// No chief session runs: the folder is what the verbs read.
func mockupNode(t *testing.T, slug string) *fx.Node {
	t.Helper()
	n := fx.Load(t).StartNode(t, "mock")
	if r := n.Op(t, "node", "up", "--page"); r.Exit != 0 {
		t.Fatalf("node up --page: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	dir := filepath.Join(n.Home, "chief")
	if r := n.Op(t, "chief", "set", "--tool", "claude", "--dir", dir); r.Exit != 0 {
		t.Fatalf("chief set: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	m := filepath.Join(dir, "mockups", slug)
	if err := os.MkdirAll(m, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m, "index.html"), []byte("<html><title>Demo</title></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	return n
}
