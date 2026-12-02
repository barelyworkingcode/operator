// feature: B04
// cli: start, ps, stats

package ops

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// Both views move the node-wide counts, so one runs at a time.
var counting sync.Mutex

// The Status pane's four state counts, by the label the page draws.
var statusLabels = []string{"Needs you", "Stalled", "Busy", "Idle"}

// psCounts counts every session op ps lists on every node the way the page does: running is idle, ended is not counted.
func psCounts(t *testing.T, op1 *fx.Node) map[string]int {
	t.Helper()
	var d struct{ Sessions []struct{ State string } }
	op1.Op(t, "ps", "--json").JSON(t, &d)
	c := map[string]int{}
	for _, s := range d.Sessions {
		switch s.State {
		case "needs-you":
			c["Needs you"]++
		case "stalled":
			c["Stalled"]++
		case "busy":
			c["Busy"]++
		case "idle", "running":
			c["Idle"]++
		}
	}
	return c
}

func pageCounts(t *testing.T, tab *page.Tab) map[string]string {
	t.Helper()
	var m map[string]string
	tab.Eval(t, `(() => { const o = {}; document.querySelectorAll(".stats .stat").forEach(s => { o[s.querySelector(".l").textContent.trim()] = s.querySelector(".n").textContent.trim(); }); return o; })()`, &m)
	return m
}

// agree polls until the page's four numbers equal op ps's on two reads in a row. The last mismatch is logged, so a timeout shows both.
func agree(t *testing.T, op1 *fx.Node, tab *page.Tab) map[string]int {
	t.Helper()
	streak := 0
	var want map[string]int
	fx.Eventually(t, 30*time.Second, func() bool {
		got := pageCounts(t, tab)
		want = psCounts(t, op1)
		for _, l := range statusLabels {
			if got[l] != fmt.Sprint(want[l]) {
				streak = 0
				t.Logf("Status shows %v, op ps counts %v", got, want)
				return false
			}
		}
		streak++
		return streak == 2
	})
	return want
}

func TestStatusCounts(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		counting.Lock()
		defer counting.Unlock()
		op1 := fx.Load(t).Node(0)
		idle := op1.Session(t)
		busy := op1.Session(t)
		ended := op1.Session(t)
		op1.Hold(t, busy)
		op1.WaitState(t, idle, "idle")
		if r := op1.Op(t, "stop", ended); r.Exit != 0 {
			t.Fatalf("stop %s: exit %d: %s%s", ended, r.Exit, r.Stdout, r.Stderr)
		}
		op1.WaitState(t, ended, "exited")

		tab := v.Open(t)
		tab.WaitSel(t, ".stats .stat")
		before := agree(t, op1, tab)
		if before["Busy"] < 1 || before["Idle"] < 1 {
			t.Fatalf("op ps counts %v with a busy and an idle session started", before)
		}

		if r := op1.Op(t, "stop", idle); r.Exit != 0 {
			t.Fatalf("stop %s: exit %d: %s%s", idle, r.Exit, r.Stdout, r.Stderr)
		}
		op1.WaitState(t, idle, "exited")
		after := agree(t, op1, tab)
		if after["Idle"] != before["Idle"]-1 || after["Busy"] != before["Busy"] {
			t.Fatalf("after stopping an idle session: idle %d busy %d, before idle %d busy %d", after["Idle"], after["Busy"], before["Idle"], before["Busy"])
		}
	})
}
