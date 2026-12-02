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
	mustOp(t, n, "goal", "add", "Drop stale item")
	var removed, listed, next goalResp
	mustOp(t, n, "goal", "rm", "g-1", "--json").JSON(t, &removed)
	mustOp(t, n, "goal", "ls", "--json").JSON(t, &listed)
	mustOp(t, n, "goal", "add", "Fresh item", "--json").JSON(t, &next)
	if removed.Goal.ID != "g-1" || len(listed.Goals) != 0 || next.Goal.ID != "g-2" || !logHas(n, "goal.rm", "g-1") {
		t.Fatalf("rm=%+v listed=%+v next=%+v", removed.Goal, listed.Goals, next.Goal)
	}
}
