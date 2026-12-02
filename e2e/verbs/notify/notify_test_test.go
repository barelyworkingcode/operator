// Package notify holds the verb tests of internal/cli/notify and internal/notify.
package notify

// verb: notify test
// owns: internal/cli/notify/, internal/notify/

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// notifyNode is a fourth node that is the notifier with the log kind, which sends nothing outside the box.
func notifyNode(t *testing.T) *fx.Node {
	t.Helper()
	n := fx.Load(t).StartNode(t, "notify")
	dir := filepath.Join(n.Home, ".op")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notify.json"), []byte(`{"kind":"log"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := n.Op(t, "node", "up", "--notify"); r.Exit != 0 {
		t.Fatalf("node up --notify: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	return n
}

func TestNotifyTestOK(t *testing.T) {
	t.Parallel()
	n := notifyNode(t)
	if r := n.Op(t, "notify", "test"); r.Exit != 0 {
		t.Fatalf("notify test: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := n.Op(t, "notify", "log")
	if r.Exit != 0 || !strings.Contains(r.Stdout, "test from") {
		t.Fatalf("notify log: exit %d, no test line: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}
