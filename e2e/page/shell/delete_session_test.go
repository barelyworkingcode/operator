// feature: B11
// cli: start, kill, ps

package shell

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// deleteGesture is how a view deletes the session sess from the By node list. The phone swipes the row left and taps Delete under it;
// the tablet opens the session's pane and taps Delete session in its menu, twice, because the menu asks to confirm.
var deleteGesture = map[string]func(t *testing.T, tab *page.Tab, sess string){
	"phone": func(t *testing.T, tab *page.Tab, sess string) {
		wrap := `.nodes .swrap[data-swipe$="/` + sess + `"]`
		tab.WaitSel(t, wrap)
		tab.Swipe(t, wrap, -120)
		tab.Tap(t, wrap+".swiped .sdel")
	},
	"tablet": func(t *testing.T, tab *page.Tab, sess string) {
		tab.Tap(t, `.nodes .srow[data-sid$="/`+sess+`"]`)
		tab.WaitSel(t, `.pane[data-id$="/`+sess+`"] [data-act="pane-menu"]`)
		tab.Settled(t) // the pane's layout (and the 60 ms mode redraw) must not land between the two Delete taps
		tab.Tap(t, `.pane[data-id$="/`+sess+`"] [data-act="pane-menu"]`)
		tab.Tap(t, `#hmenu [data-act="delete"]`)
		tab.Tap(t, `#hmenu [data-act="delete"]`)
	},
}

// TestDeleteSession: deleting one session from the page removes it from op ps and from the list; a second session stays.
func TestDeleteSession(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		gone, kept := op1.Session(t), op1.Session(t)
		op1.WaitState(t, gone, "idle")
		op1.WaitState(t, kept, "idle")

		tab := v.Open(t)
		tab.Tap(t, `.treesw [data-mode="node"]`)
		tab.WaitSel(t, `.nodes .srow[data-sid$="/`+kept+`"]`)
		deleteGesture[v.Name](t, tab, gone)

		tab.Wait(t, `(sess) => !document.querySelector('.nodes .srow[data-sid$="/' + sess + '"]')`, gone)
		fx.Eventually(t, 30e9, func() bool { _, ok := op1.Ps(t, gone); return !ok })
		if _, ok := op1.Ps(t, kept); !ok {
			t.Fatalf("op ps lost %s when %s was deleted", kept, gone)
		}
		if n := tab.Count(t, `.nodes .srow[data-sid$="/`+kept+`"]`); n != 1 {
			t.Fatalf("page shows %d rows for %s, want 1", n, kept)
		}
	})
}
