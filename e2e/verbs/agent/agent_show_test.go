package agent

// verb: agent show
// owns: internal/cli/agent/, internal/agent/

import (
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestAgentShowOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name := fx.Name(t, "ag")
	dir := filepath.Join(op1.Home, ".op", "agents", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "agent.md"), []byte("---\nformat: 1\nname: "+name+"\ndescription: Test agent\n---\n# Test agent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := op1.Op(t, "agent", "show", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("agent show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct{ Name, Source, Revision string }
	r.JSON(t, &doc)
	if doc.Name != name || doc.Source != "custom" || len(doc.Revision) != 64 {
		t.Fatalf("agent show: %+v, want %s custom with a 64-digit revision", doc, name)
	}
}
