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
	n.MustOp(t, "goal", "add", "Close milestone")
	var done, listed, next goalResp
	n.MustOpJSON(t, &done, "goal", "done", "g-1", "--json")
	n.MustOpJSON(t, &listed, "goal", "ls", "--json")
	n.MustOpJSON(t, &next, "goal", "add", "Next task", "--json")
	if done.Goal.ID != "g-1" || len(listed.Goals) != 0 || next.Goal.ID != "g-2" || !logHas(n, "goal.done", "g-1") {
		t.Fatalf("done=%+v listed=%+v next=%+v", done.Goal, listed.Goals, next.Goal)
	}
}
