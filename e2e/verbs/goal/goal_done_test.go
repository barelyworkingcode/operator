package goal

// verb: goal done
// owns: internal/cli/goal/goal.go, internal/session/goals.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestGoalDoneOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "goal", fx.NoJoin())
	mustOp(t, n, "goal", "add", "Close milestone")
	var done, listed, next goalResp
	mustOp(t, n, "goal", "done", "g-1", "--json").JSON(t, &done)
	mustOp(t, n, "goal", "ls", "--json").JSON(t, &listed)
	mustOp(t, n, "goal", "add", "Next task", "--json").JSON(t, &next)
	if done.Goal.ID != "g-1" || len(listed.Goals) != 0 || next.Goal.ID != "g-2" || !logHas(n, "goal.done", "g-1") {
		t.Fatalf("done=%+v listed=%+v next=%+v", done.Goal, listed.Goals, next.Goal)
	}
}
