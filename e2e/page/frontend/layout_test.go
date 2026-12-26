// feature: C01
// cli: start

package frontend

import (
	"encoding/json"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// openSet is the saved open set: the page keeps the "node/name" of every open pane in localStorage.
func openSet(t *testing.T, tab *page.Tab) []string {
	t.Helper()
	var s string
	tab.Eval(t, "localStorage.getItem('op-page-open') || '[]'", &s)
	var ids []string
	if err := json.Unmarshal([]byte(s), &ids); err != nil {
		t.Fatalf("op-page-open %q: %v", s, err)
	}
	return ids
}

// TestLayoutOpenClose: sessions opened from the Nodes list show beside the chief on the tablet and one at a time on the phone, closing one
// leaves the other, and the open set survives a reload.
func TestLayoutOpenClose(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		a, b := op1.Session(t), op1.Session(t)
		op1.WaitState(t, a, "idle")
		op1.WaitState(t, b, "idle")

		tab := v.Open(t)
		tab.Tap(t, `.treesw [data-mode="node"]`)
		row := func(n string) string { return `.nodes .srow[data-sid$="/` + n + `"]` }
		pane := func(n string) string { return `.pane[data-id$="/` + n + `"]` }
		card := func(n string) string { return `.phone .card[data-sid$="/` + n + `"]` }

		if v.IsTablet() {
			tab.WaitSel(t, row(a))
			tab.Tap(t, row(a))
			tab.WaitSel(t, pane(a))
			tab.Tap(t, row(b))
			tab.WaitSel(t, pane(b))

			// every pane of a session, and the chief's, is a column of its own: none overlaps another and none is under the page's minimum
			var rects []struct {
				ID               string
				L, T, R, B, MinW float64
			}
			tab.Eval(t, `[...document.querySelectorAll('.pane[data-sid]')].map(e => { const r = e.getBoundingClientRect();
			  return {ID: e.dataset.sid, L: r.left, T: r.top, R: r.right, B: r.bottom, MinW: MIN.pane[0]}; })`, &rects)
			if len(rects) < 3 {
				t.Fatalf("%d panes with a session id, want the chief and both sessions: %+v", len(rects), rects)
			}
			var chief string
			tab.Eval(t, "chiefId() || ''", &chief)
			sawChief := false
			for i, x := range rects {
				sawChief = sawChief || x.ID == chief
				if x.R-x.L < x.MinW {
					t.Fatalf("pane %s is %.0f wide, the page's minimum is %.0f", x.ID, x.R-x.L, x.MinW)
				}
				for _, y := range rects[i+1:] {
					if x.L < y.R-0.5 && y.L < x.R-0.5 && x.T < y.B-0.5 && y.T < x.B-0.5 {
						t.Fatalf("panes %s and %s overlap: %+v %+v", x.ID, y.ID, x, y)
					}
				}
			}
			if chief == "" || !sawChief {
				t.Fatalf("the chief %q is not one of the panes: %+v", chief, rects)
			}
			tab.Tap(t, pane(a)+` [data-act="pane-close"]`)
		} else {
			tab.WaitSel(t, row(a))
			tab.Tap(t, row(a))
			tab.WaitSel(t, pane(a))
			if n := tab.Count(t, `.pane[data-id$="/`+a+`"], .pane[data-id$="/`+b+`"]`); n != 1 {
				t.Fatalf("phone shows %d session panes, want one", n)
			}
			tab.Tap(t, `#crumbs .back`)
			tab.WaitSel(t, card(a))
			tab.Tap(t, row(b))
			tab.WaitSel(t, pane(b))
			if n := tab.Count(t, `.pane[data-id$="/`+a+`"], .pane[data-id$="/`+b+`"]`); n != 1 {
				t.Fatalf("phone shows %d session panes, want one", n)
			}
			tab.Tap(t, `#crumbs .back`)
			tab.WaitSel(t, card(a))
			tab.WaitSel(t, card(b))
			tab.Wait(t, `(sel) => {
				const spans = [...document.querySelectorAll(sel + ' .cmeta > span')].filter(s => s.getClientRects().length);
				return spans.length >= 2 && spans[0].getBoundingClientRect().bottom <= spans[1].getBoundingClientRect().top + 1 &&
					spans.every(s => { const r = document.createRange(); r.selectNodeContents(s); return r.getClientRects().length === 1 && getComputedStyle(s).textOverflow === 'ellipsis'; });
			}`, card(a))
			tab.Tap(t, card(a))
			tab.WaitSel(t, pane(a))
			tab.Tap(t, pane(a)+` [data-act="pane-close"]`)
		}

		tab.Wait(t, `(sess) => !(JSON.parse(localStorage.getItem('op-page-open') || '[]')).some(x => x.endsWith('/' + sess))`, a)
		if got := openSet(t, tab); len(got) != 1 || got[0][len(got[0])-len(b):] != b {
			t.Fatalf("op-page-open is %v after closing %s, want only %s", got, a, b)
		}

		tab.Reload(t)
		if v.IsTablet() {
			tab.WaitSel(t, pane(b))
		} else {
			tab.WaitSel(t, card(b))
		}
		if n := tab.Count(t, pane(a)+", "+card(a)); n != 0 {
			t.Fatalf("closed session %s is back after a reload", a)
		}
		if got := openSet(t, tab); len(got) != 1 || got[0][len(got[0])-len(b):] != b {
			t.Fatalf("op-page-open is %v after reload, want only %s", got, b)
		}
		if v.IsTablet() {
			// just over the page's breakpoint the workspace still lays out wide: the open pane, no back row, no phone head
			mid := page.Between.Open(t)
			mid.OpenPane(t, openSet(t, tab)[0])
			if n := mid.Count(t, "#crumbs .back, .pane .ptitle .pstate"); n != 0 {
				t.Fatalf("a %d px window shows %d phone-layout parts, want the wide layout", page.Between.Width, n)
			}
		}
	})
}
