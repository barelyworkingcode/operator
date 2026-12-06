// feature: C14
// cli: ps

package pane

import (
	"strconv"
	"testing"

	"barelyworkingcode/operator/e2e/page"
)

const (
	statusPane = `.pane[data-kind="nodes"]`
	statusTile = `.tile[data-id="p:nodes"]`
)

// TestStatusTileMode: the Overview pane is the large form (the counts) at the page's normal size and the compact tile below the minimum pane
// size. The test sets the pane one pixel under the minimum and lets the page's own settle() redraw, then lets a layout give the pane back.
func TestStatusTileMode(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		if !v.IsTablet() { // the phone draws the overview, with no panes to size
			return
		}
		tab := v.Open(t)
		tab.WaitSel(t, statusPane+" .stats")
		// the stats draw a dash until the first node answers, and the tile reads "waiting for the node" until then, so the tile's counts
		// are only there to match once the pane shows a number
		tab.Wait(t, `(s) => /^\d+$/.test(document.querySelector(s+" .stat .n").textContent)`, statusPane)
		var min []float64
		tab.Eval(t, "MIN.pane", &min)

		if tab.Count(t, statusTile) != 0 || tab.Count(t, statusPane+" .stats") != 1 {
			t.Fatal("Overview is not the large form at its normal size")
		}

		tab.Eval(t, `(() => { document.querySelector('`+statusPane+`').style.flex = "0 0 `+strconv.Itoa(int(min[1])-1)+`px"; settle(); return true; })()`, new(bool))
		tab.Settled(t)
		tab.WaitSel(t, statusTile)
		// textContent: WaitText's innerText never matched the tile's text here (cause not found).
		tab.Wait(t, `(s) => document.querySelector(s+" .tname").textContent === "Overview"`, statusTile)
		tab.Wait(t, `(s) => /^\d+ need you · \d+ stalled$/.test(document.querySelector(s+" .tsub").textContent)`, statusTile)
		if tab.Count(t, statusPane) != 0 {
			t.Fatal("the Overview pane and its tile are both drawn")
		}

		tab.Eval(t, "(layout(), true)", new(bool))
		tab.WaitSel(t, statusPane+" .stats")
		if tab.Count(t, statusTile) != 0 {
			t.Fatal("Overview is still a tile after the layout was redrawn")
		}
	})
}
