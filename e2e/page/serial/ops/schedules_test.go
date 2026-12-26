// feature: C17
// cli: schedule add, schedule run, schedule ls, schedule rm

package ops

import (
	"strings"
	"sync"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// Schedules live on op1, and the empty state is node-wide, so phone and tablet views run one at a time.
var schedulesMu sync.Mutex

// TestSchedulesView: Mesh → Schedules lists a schedule with its cron, zone, target and last result; a row tap shows its runs;
// Delete then Cancel keeps it, and Delete then Confirm removes it.
func TestSchedulesView(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		schedulesMu.Lock()
		defer schedulesMu.Unlock()
		op1 := fx.Load(t).Node(0)
		name := fx.Name(t, "sv")
		op1.MustOp(t, "schedule", "add", name, "--cron", "0 3 * * *", "--tz", "UTC", "--script", "true")
		t.Cleanup(func() { op1.Op(t, "schedule", "rm", name) })
		op1.MustOp(t, "schedule", "run", name)

		tab := v.Open(t)
		tab.Tap(t, `#modes [data-mode="mesh"]`)
		tab.Tap(t, `.mview [data-mview="schedules"]`)
		row := `.msched[data-sready="1"] .msrow[data-schedule="` + name + `"]`
		tab.WaitSel(t, row)
		text := tab.Text(t, row)
		for _, want := range []string{"0 3 * * *", "UTC", "true", "ok"} {
			if !strings.Contains(text, want) {
				t.Fatalf("row %q lacks %q", text, want)
			}
		}

		tab.Tap(t, row+` .mimeta`)
		detail := `.msdetail[data-name="` + name + `"][data-runs-ready="1"]`
		tab.WaitSel(t, detail)
		if n := tab.Count(t, detail+` [data-run]`); n != 1 || !strings.Contains(tab.Text(t, detail), "true") {
			t.Fatalf("detail has %d runs: %q", n, tab.Text(t, detail))
		}

		tab.Tap(t, row+` [data-act="sched-rm"]`)
		tab.Tap(t, row+` [data-act="sched-rm-cancel"]`)
		tab.WaitSel(t, row+` [data-act="sched-rm"]`)
		if r := op1.Op(t, "schedule", "ls", name); r.Exit != 0 {
			t.Fatalf("schedule ls after Cancel exit %d: %s", r.Exit, r.Stderr)
		}

		tab.Tap(t, row+` [data-act="sched-rm"]`)
		tab.Tap(t, row+` [data-act="sched-rm-confirm"]`)
		tab.WaitGone(t, row)
		if r := op1.Op(t, "schedule", "ls", name); r.Exit != 3 {
			t.Fatalf("schedule ls after Confirm exit %d, want 3", r.Exit)
		}
		tab.WaitSel(t, `.msched[data-sready="1"] .tempty`)
	})
}
