// feature: Page: Running
// cli: waiting, ps

package shell

import (
	"math"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestRunningChip: the top bar's Running chip is hidden while nothing runs or waits outside a turn, counts a declared wait, and its
// list names the wait; a tap on the row opens that session. The flag beside it keeps its place, in one row with the chip and the gear.
func TestRunningChip(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		// The chip counts a whole node, so each view has a node of its own.
		n := fx.Load(t).StartNode(t, "run", fx.NoJoin())
		n.MustOp(t, "node", "down")
		n.MustOp(t, "node", "up", "--page")
		name, what := n.Session(t), fx.Name(t, "pipeline")
		n.WaitState(t, name, "idle")
		id := page.LocalHost(t, n) + "/" + name

		tab := v.OpenURL(t, n.PageURL(t))
		tab.WaitText(t, "body", name)
		if c := tab.Count(t, "#runBtn[hidden]"); c != 1 {
			t.Fatalf("%d hidden Running chips with nothing running, want 1", c)
		}
		var before, after float64
		tab.Eval(t, `document.getElementById("flagBtn").getBoundingClientRect().left`, &before)
		n.MustAsWorker(t, name, "waiting", "10m", what)
		tab.WaitText(t, "#runBtn:not([hidden])", "1")
		tab.Eval(t, `(() => { const [c, f, g] = ["runBtn", "flagBtn", "gearBtn"].map((id) => document.getElementById(id).getBoundingClientRect());
			const row = c.width > 0 && c.right <= f.left && f.right <= g.left && Math.max(c.top, f.top, g.top) < Math.min(c.bottom, f.bottom, g.bottom);
			return row ? f.left : -1 })()`, &after)
		if before <= 0 || math.Abs(after-before) > 0.5 {
			t.Fatalf("the flag's left edge is %v before the chip shows and %v after (-1: chip, flag and gear are not in one row)", before, after)
		}
		tab.Tap(t, "#runBtn")
		item := `#runList .runitem[data-sid="` + id + `"][data-kind="waiting"]`
		tab.WaitText(t, item, what)
		pane := `.pane[data-sid="` + id + `"] .mark`
		if c := tab.Count(t, pane); c != 0 {
			t.Fatalf("the pane of %s is open before the tap", name)
		}
		tab.Tap(t, item)
		tab.WaitSel(t, pane)
	})
}
