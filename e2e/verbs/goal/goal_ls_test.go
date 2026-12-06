package goal

// verb: goal ls
// owns: internal/cli/goal/goal.go, internal/session/goals.go

import (
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestGoalLsOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "goal", fx.NoJoin())
	var empty goalResp
	n.MustOpJSON(t, &empty, "goal", "ls", "--json")
	if r := n.MustOp(t, "goal", "ls"); strings.TrimSpace(r.Stdout) != "no active goals" || empty.Goals == nil || len(empty.Goals) != 0 {
		t.Fatalf("empty goal ls: stdout=%q json=%#v", r.Stdout, empty.Goals)
	}
	n.MustOp(t, "goal", "add", "Review pending PRs")
	r := n.MustOp(t, "goal", "ls")
	fields := strings.Fields(strings.TrimSpace(r.Stdout))
	if len(fields) < 3 || fields[0] != "g-1" || !strings.Contains(r.Stdout, "Review pending PRs") {
		t.Fatalf("goal ls: %q", r.Stdout)
	}
	if _, err := time.Parse(time.RFC3339, fields[1]); err != nil {
		t.Fatalf("timestamp %q: %v", fields[1], err)
	}
}
