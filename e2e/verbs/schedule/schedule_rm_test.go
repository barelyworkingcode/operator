package schedule

// verb: schedule rm
// owns: internal/cli/schedule/schedule.go, internal/cron/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestScheduleRmOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "sched", fx.NoJoin())
	n.MustOp(t, "schedule", "add", "hi", "--cron", "0 4 * * *", "--script", "true")
	n.MustOp(t, "schedule", "rm", "hi")
	var l listing
	n.MustOpJSON(t, &l, "schedule", "ls", "--json")
	for _, s := range l.Schedules {
		if s.Name == "hi" {
			t.Fatalf("hi is still listed: %+v", l.Schedules)
		}
	}
}
