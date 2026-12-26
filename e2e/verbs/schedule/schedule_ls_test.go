package schedule

// verb: schedule ls
// owns: internal/cli/schedule/schedule.go, internal/cron/

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestScheduleLsOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "sched", fx.NoJoin())
	n.StartChief(t)
	n.MustOp(t, "schedule", "add", "tick", "--cron", "* * * * *", "--script", "exit 3")
	var l listing
	// The cron fires at the next real minute.
	fx.Eventually(t, 120*time.Second, func() bool {
		var ok bool
		l, ok = lsOf(t, n, "tick")
		return ok && len(l.Runs) > 0
	})
	if l.Runs[0].Result != "failed" || l.Runs[0].ExitCode != 3 {
		t.Fatalf("runs[0] %+v, want failed with exit 3", l.Runs[0])
	}
	notice := fmt.Sprintf("schedule tick run %d failed", l.Runs[0].ID)
	fx.Eventually(t, 30*time.Second, func() bool {
		p := n.Op(t, "peek", "chief", "-n", "200")
		return p.Exit == 0 && strings.Contains(p.Stdout, notice) && strings.Contains(p.Stdout, "op schedule ls tick") && strings.Contains(p.Stdout, "exit status 3")
	})
	var all listing
	n.MustOpJSON(t, &all, "schedule", "ls", "--json")
	if len(all.Schedules) != 1 || all.Schedules[0].Name != "tick" || all.Schedules[0].LastRun.Result != "failed" {
		t.Fatalf("bulk ls: %+v", all.Schedules)
	}
}
