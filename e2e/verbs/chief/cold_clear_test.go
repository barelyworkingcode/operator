package chief

// verb: chief set
// owns: internal/session/cold.go

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// TestChiefAgyColdClear: an idle agy root chief past its cache clock is cleared by a restart on a new conversation.
//
// evidence: the owner asked that an idle agy chief clear itself past its prompt cache, as a Claude chief does.
func TestChiefAgyColdClear(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "agycold", fx.NoJoin())
	n.AddTool(t, "local", "agy", "--path", fx.Load(t).Standin)
	n.MustOp(t, "chief", "set", "--tool", "agy", "--dir", filepath.Join(n.Home, "chief"))
	t.Cleanup(func() { n.Op(t, "kill", "chief") })
	n.MustOp(t, "start", "chief")
	n.WaitState(t, "chief", "idle")
	n.MustOp(t, "send", "chief", "before the clear\nstandin usage 60000 5 0")
	n.MustOp(t, "wait", "chief", "--timeout", "30s")

	var st struct {
		ColdRestart struct {
			DueAt     string `json:"due_at"`
			ClearedAt string `json:"cleared_at"`
		} `json:"cold_restart"`
	}
	if n.MustOpJSON(t, &st, "stats", "chief", "--json"); st.ColdRestart.DueAt == "" {
		t.Fatalf("stats: want a cold restart due time for the agy chief")
	}

	// The cache clock runs for an hour, so the test moves the last cache turn back while the node is down.
	n.MustOp(t, "node", "down")
	path := filepath.Join(n.Home, ".op", "sessions", "chief", "state.json")
	var state map[string]any
	if b, err := os.ReadFile(path); err != nil || json.Unmarshal(b, &state) != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	state["cache"].(map[string]any)["at"] = time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339Nano)
	b, _ := json.Marshal(state)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := n.OpNoLogin(t, "node", "up"); r.Exit != 0 {
		t.Fatalf("node up: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	n.MustOp(t, "resume", "chief")

	fx.Eventually(t, 30*time.Second, func() bool {
		r := n.Op(t, "stats", "chief", "--json")
		return r.Exit == 0 && json.Unmarshal([]byte(r.Stdout), &st) == nil && st.ColdRestart.ClearedAt != ""
	})
	n.WaitState(t, "chief", "idle")
	n.MustOp(t, "send", "chief", "standin recall")
	var w struct{ Reply string }
	n.MustOpJSON(t, &w, "wait", "chief", "--json", "--timeout", "30s")
	if strings.Contains(w.Reply, "before the clear") {
		t.Fatalf("recall after the cold clear = %q, want a new conversation", w.Reply)
	}
}
