// feature: C14
// cli: ps

package pane

import (
	"strconv"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/page"
)

const (
	statusPane = `.pane[data-kind="status"]`
	statusTile = `.tile[data-id="p:status"]`
	sideGutter = `.gutter[data-split="side"]`
)

// TestStatusTileMode: the Status pane is the large form (the counts) at the page's minimum pane size and above, and the compact tile
// below it. The gutter between Status and Nodes stops at the minimum, and the width of the column never goes under it, so no drag and no
// window size at 640 px and up reaches the tile (MERGE-CHECKLIST). The test drags to the smallest the gutter allows, then sets the pane one
// pixel under the minimum and lets the page's own settle() redraw (what the end of a drag runs), then lets a layout give the pane back.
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

		// the Status content fills in as the nodes answer and the layout can move the gutter under the drag, so drag again until the pane is at
		// the minimum
		var h float64
		for try := 0; ; try++ {
			tab.DragStart(t, sideGutter)
			tab.DragMove(t, 0, -400)
			tab.DragEnd(t)
			tab.Settled(t)
			tab.Eval(t, `document.querySelector('`+statusPane+`').getBoundingClientRect().height`, &h)
			if h >= min[1] && h <= min[1]+1.5 {
				break
			}
			if try == 9 {
				t.Fatalf("Status dragged to its smallest is %.1f high after 10 drags, want the minimum %.0f", h, min[1])
			}
			time.Sleep(100 * time.Millisecond)
		}
		if tab.Count(t, statusTile) != 0 || tab.Count(t, statusPane+" .stats") != 1 {
			t.Fatal("Status is not the large form at its minimum height")
		}

		tab.Eval(t, `(() => { document.querySelector('`+statusPane+`').style.flex = "0 0 `+strconv.Itoa(int(min[1])-1)+`px"; settle(); return true; })()`, new(bool))
		tab.Settled(t)
		tab.WaitSel(t, statusTile)
		// textContent: WaitText's innerText never matched the tile's text here (cause not found).
		tab.Wait(t, `(s) => document.querySelector(s+" .tname").textContent === "Status"`, statusTile)
		tab.Wait(t, `(s) => /^\d+ need you · \d+ stalled$/.test(document.querySelector(s+" .tsub").textContent)`, statusTile)
		if tab.Count(t, statusPane) != 0 {
			t.Fatal("the Status pane and its tile are both drawn")
		}

		tab.Eval(t, "(layout(), true)", new(bool))
		tab.WaitSel(t, statusPane+" .stats")
		if tab.Count(t, statusTile) != 0 {
			t.Fatal("Status is still a tile after the layout was redrawn")
		}
	})
}
