package release

// verb: release ls
// owns: internal/cli/release/, internal/release/

import (
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// TestReleaseLsOK: after an add, release ls --json holds one row for the platform with its fields.
func TestReleaseLsOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "opr", fx.NoJoin())
	platform := foreign
	b, err := os.ReadFile(fx.Bin("op"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "op-"+platform)
	if err := os.WriteFile(file, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if r := n.Op(t, "release", "add", file); r.Exit != 0 {
		t.Fatalf("release add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := n.Op(t, "release", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("release ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d struct {
		Releases []struct {
			Platform, Version, SHA256, AddedAt string
			Size                               int64
		} `json:"releases"`
	}
	r.JSON(t, &d)
	if len(d.Releases) != 1 || d.Releases[0].Platform != platform || len(d.Releases[0].SHA256) != 64 || d.Releases[0].Size != int64(len(b)) || d.Releases[0].Version == "" {
		t.Fatalf("release ls --json: %s", r.Stdout)
	}
}
