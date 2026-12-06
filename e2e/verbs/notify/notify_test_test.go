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
	n.MustOp(t, "node", "up", "--notify")
	return n
}

func TestNotifyTestOK(t *testing.T) {
	t.Parallel()
	n := notifyNode(t)
	n.MustOp(t, "notify", "test")
	if r := n.MustOp(t, "notify", "log"); !strings.Contains(r.Stdout, "test from") {
		t.Fatalf("notify log: no test line: %s%s", r.Stdout, r.Stderr)
	}
}
