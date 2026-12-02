package node

// verb: node jobs run
// owns: internal/session/trash.go, internal/cli/node/node_jobs.go

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// TestNodeJobsRunTrashOK: the trash job removes a session folder killed 15 days ago, keeps a young one, and raises
// the event counter floor to the removed folder's last seq first.
// evidence: trash kept 14 days, highest seq kept
func TestNodeJobsRunTrashOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	state := filepath.Join(n.Home, ".op")

	kill := func() string {
		t.Helper()
		name := n.Session(t)
		r := n.Op(t, "kill", name, "--json")
		if r.Exit != 0 {
			t.Fatalf("kill %s: exit %d: %s%s", name, r.Exit, r.Stdout, r.Stderr)
		}
		var d struct {
			Trash string `json:"trash"`
		}
		r.JSON(t, &d)
		return d.Trash
	}
	old, young := kill(), kill()

	// Re-stamp the first folder to 15 days ago: the name is <name>-<yyyymmddThhmmssZ>[-<n>].
	base := filepath.Base(old)
	i := strings.LastIndex(base, "T")
	if i < 9 || i+8 > len(base) {
		t.Fatalf("trash folder %q has no kill stamp", base)
	}
	aged := base[:i-8] + time.Now().Add(-15*24*time.Hour).UTC().Format("20060102T150405Z") + base[i+8:]
	oldPath := filepath.Join(filepath.Dir(old), aged)
	if err := os.Rename(old, oldPath); err != nil {
		t.Fatal(err)
	}
	const last = 4711
	line, _ := json.Marshal(map[string]any{"seq": last})
	if err := os.WriteFile(filepath.Join(oldPath, "events.jsonl"), append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	r := n.Op(t, "node", "jobs", "run", "trash", "--json")
	if r.Exit != 0 {
		t.Fatalf("node jobs run trash: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("the folder killed 15 days ago is still there (stat err %v)", err)
	}
	if _, err := os.Stat(young); err != nil {
		t.Fatalf("the young trash folder is gone: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(state, "sessions", "counters.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c struct {
		SeqFloor int `json:"seq_floor"`
	}
	if err := json.Unmarshal(b, &c); err != nil || c.SeqFloor < last {
		t.Fatalf("counters.json %s (%v), want seq_floor >= %d", b, err, last)
	}
}
