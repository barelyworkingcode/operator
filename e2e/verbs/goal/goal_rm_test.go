package goal

// verb: goal rm
// owns: internal/cli/goal/goal.go, internal/session/goals.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestGoalRmOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "goal", fx.NoJoin())
	n.MustOp(t, "goal", "add", "Drop stale item")
	var removed, listed, next goalResp
	n.MustOpJSON(t, &removed, "goal", "rm", "g-1", "--json")
	n.MustOpJSON(t, &listed, "goal", "ls", "--json")
	n.MustOpJSON(t, &next, "goal", "add", "Fresh item", "--json")
	if removed.Goal.ID != "g-1" || len(listed.Goals) != 0 || next.Goal.ID != "g-2" || !logHas(n, "goal.rm", "g-1") {
		t.Fatalf("rm=%+v listed=%+v next=%+v", removed.Goal, listed.Goals, next.Goal)
	}
}
