// Package schedule holds the verb tests of internal/cli/schedule.
package schedule

// verb: schedule add
// owns: internal/cli/schedule/schedule.go, internal/cron/

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type view struct {
	Name    string                  `json:"name"`
	NextRun string                  `json:"next_run"`
	Running bool                    `json:"running"`
	LastRun struct{ Result string } `json:"last_run"`
}

type run struct {
	ID       int
	Result   string
	ExitCode int `json:"exit_code"`
	Session  string
}

type listing struct {
	Schedules []view
	Runs      []run
}

func TestScheduleAddOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "sched", fx.NoJoin())
	var added struct {
		Schedule view `json:"schedule"`
	}
	n.MustOpJSON(t, &added, "schedule", "add", "nightly", "--cron", "0 4 * * *", "--tz", "Asia/Tokyo", "--script", "true", "--json")
	next, err := time.Parse(time.RFC3339, added.Schedule.NextRun)
	if err != nil || !strings.HasSuffix(added.Schedule.NextRun, "+09:00") || next.Hour() != 4 || next.Minute() != 0 {
		t.Fatalf("next_run %q: want 04:00 at +09:00 (err %v)", added.Schedule.NextRun, err)
	}
	if r := n.MustOp(t, "schedule", "ls", "nightly", "--json"); !strings.Contains(r.Stdout, `"runs":[]`) {
		t.Fatalf("named ls of a new schedule has no empty runs: %s", r.Stdout)
	}
	if info, err := os.Stat(filepath.Join(n.Home, ".op", "schedules.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("schedules.json: %v %v", info, err)
	}
}

// lsOf lists one schedule and reports whether the call answered.
func lsOf(t *testing.T, n *fx.Node, name string) (listing, bool) {
	var l listing
	r := n.Op(t, "schedule", "ls", name, "--json")
	return l, r.Exit == 0 && json.Unmarshal([]byte(r.Stdout), &l) == nil
}
