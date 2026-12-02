package node

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// The node's VM launcher listens in the node's own state folder, never in the account's default one.
func TestVMLauncherInStateDirOK(t *testing.T) {
	t.Setenv("OP_CONTAINER", "")
	state := t.TempDir()
	stop, err := startVMLauncher(context.Background(), state)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if fi, err := os.Stat(filepath.Join(state, "vm", "launch.sock")); err != nil || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("no launcher socket in %s: %v", state, err)
	}
}
