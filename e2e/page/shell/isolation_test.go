// feature: B09
// cli: start, ps

package shell

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestIsolationOwnRows is the parallel neighbour of the serial phase: it runs while other packages start and
// end sessions on op1, so it names its own rows and never counts.
func TestIsolationOwnRows(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		a := op1.Session(t)
		b := op1.Session(t)
		op1.Hold(t, b)
		op1.WaitState(t, a, "idle")

		var d struct{ Hosts []struct{ Name, Kind string } }
		op1.Op(t, "node", "ls", "--json").JSON(t, &d)
		local := ""
		for _, h := range d.Hosts {
			if h.Kind == "local" {
				local = h.Name
			}
		}
		tab := v.Open(t)
		// Both views show a session as an element with data-sid (a row on the tablet, a card on the phone).
		row := func(n string) string { return `[data-sid="` + local + "/" + n + `"]` }
		tab.WaitSel(t, row(a))
		tab.WaitSel(t, row(b))
		tab.WaitSel(t, row(a)+` .light.idle`)
		tab.WaitSel(t, row(b)+` .light.busy`)
	})
}
