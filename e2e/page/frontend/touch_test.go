// feature: C11
// cli: start

package frontend

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestTouchNoZoom: on the phone no text field and not the compose box has a computed font size under 16 px, the size below which iOS
// zooms the page on focus, and the reading view does not scroll sideways with a long unbroken line in the transcript.
//
// Real zoom, the iOS keyboard and pinch cannot be emulated in WebKit here (plan risk 6): this pins the cause (the font size and the
// overflow), not the zoom itself.
func TestTouchNoZoom(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		if v.IsTablet() { // the rule is for coarse pointers; the tablet is a mouse
			return
		}
		op1 := fx.Load(t).Node(0)
		long := fx.Name(t, "unbroken") + strings.Repeat("x", 400)
		sess := op1.Session(t, fx.Message(long))
		op1.WaitState(t, sess, "idle")
		id := localHost(t, op1) + "/" + sess

		tab := v.Open(t)
		openCards(t, tab, id)
		tab.Tap(t, `.card[data-sid="`+id+`"]`)
		tab.WaitSel(t, `#ws .pane[data-id="p:`+id+`"] .compose textarea`)
		tab.WaitText(t, `#ws .pane[data-id="p:`+id+`"] .log`, long[:30])

		var small []string
		tab.Eval(t, `[...document.querySelectorAll('input:not([type=hidden]):not([type=checkbox]):not([type=radio]),textarea,select')].filter((e) => e.offsetParent !== null).map((e) => ({e, f: parseFloat(getComputedStyle(e).fontSize)})).filter((x) => x.f < 16).map((x) => x.e.tagName + "." + x.e.className + " " + x.f)`, &small)
		if len(small) > 0 {
			t.Fatalf("fields under 16px: %v", small)
		}
		var n int
		tab.Eval(t, `document.querySelectorAll('#ws .compose textarea').length`, &n)
		if n == 0 {
			t.Fatalf("no compose box was checked")
		}

		var w struct{ Scroll, Client int }
		tab.Eval(t, `(() => { const l = document.querySelector('#ws .pane[data-id="p:`+id+`"] .log'); return {Scroll: l.scrollWidth, Client: l.clientWidth}; })()`, &w)
		if w.Scroll > w.Client {
			t.Fatalf("reading view scrolls sideways: scrollWidth %d > clientWidth %d", w.Scroll, w.Client)
		}
		var page struct{ Scroll, Client int }
		tab.Eval(t, `({Scroll: document.documentElement.scrollWidth, Client: document.documentElement.clientWidth})`, &page)
		if page.Scroll > page.Client {
			t.Fatalf("page scrolls sideways: scrollWidth %d > clientWidth %d", page.Scroll, page.Client)
		}
	})
}
