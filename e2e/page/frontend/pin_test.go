// feature: C14
// cli: node ls

package frontend

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

const (
	pinOverview = `.pane[data-kind="nodes"]`
	pinButton   = pinOverview + ` [data-act="pane-pin"]`
	pinSideOpen = `[data-act="side-open"]:not([hidden])`
	pinTab      = `[data-act="side-tab"]:not([hidden])`
	pinChat     = `.split[data-id="root"]>:last-child`
)

func pinStored(t *testing.T, tab *page.Tab) string {
	t.Helper()
	var s string
	tab.Eval(t, "localStorage.getItem('op-page-pin') ?? 'absent'", &s)
	return s
}

func chatWidth(t *testing.T, tab *page.Tab) float64 {
	t.Helper()
	var w float64
	tab.Eval(t, "document.querySelector("+page.JS(pinChat)+").getBoundingClientRect().width", &w)
	return w
}

// TestPagePinOverview: on the tablet the pin in the Overview header folds the left column away; the left-edge tab and the top bar's Overview
// button slide it back over the chat as a drawer until a press outside it or a session opens; the pin there re-pins it, and a reload keeps
// either choice. The phone always draws its overview, with no pin, no Overview button and no drawer tab, and does not scroll sideways even
// when the device saved an unpinned choice.
func TestPagePinOverview(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		local := page.LocalHost(t, fx.Load(t).Node(0))
		tab := v.Open(t)

		if !v.IsTablet() {
			tab.SetStorage(t, "op-page-pin", "0")
			tab.Reload(t)
			tab.WaitText(t, ".phone .nodes", local)
			if n := tab.Count(t, pinButton+", "+pinSideOpen+", "+pinTab); n != 0 {
				t.Fatalf("the phone shows %d pin, Overview or drawer buttons, want none", n)
			}
			var wide bool
			tab.Eval(t, "document.documentElement.scrollWidth > document.documentElement.clientWidth", &wide)
			if wide {
				t.Fatal("the phone overview scrolls sideways")
			}
			return
		}

		tab.WaitSel(t, pinButton+`[aria-pressed="true"]`)
		if n := tab.Count(t, pinSideOpen); n != 0 {
			t.Fatal("the Overview button shows while the pane is pinned")
		}

		tab.Tap(t, pinButton)
		tab.WaitGone(t, pinOverview)
		tab.WaitSel(t, pinSideOpen)
		tab.WaitSel(t, pinTab)
		if s := pinStored(t, tab); s != "0" {
			t.Fatalf("op-page-pin is %q after unpinning, want \"0\"", s)
		}

		tab.Reload(t)
		tab.WaitSel(t, pinSideOpen)
		if n := tab.Count(t, pinOverview); n != 0 {
			t.Fatal("the unpinned Overview is back after a reload")
		}

		chat := chatWidth(t, tab)
		tab.Tap(t, pinTab)
		tab.WaitText(t, `#ws[data-drawer] `+pinOverview+" .nodes", local)
		tab.WaitSel(t, pinButton+`[aria-pressed="false"]`)
		if w := chatWidth(t, tab); w != chat {
			t.Fatalf("the chat is %vpx wide with the drawer open, want %vpx: the drawer pushed it", w, chat)
		}
		tab.Tap(t, "header.top .brand")
		tab.WaitGone(t, pinOverview)

		s := fx.Load(t).Node(0).Session(t)
		tab.Tap(t, pinSideOpen)
		tab.Tap(t, `.treesw [data-mode="node"]`)
		tab.Tap(t, `.nodes .srow[data-sid$="/`+s+`"]`)
		tab.WaitSel(t, `.pane[data-id$="/`+s+`"]`)
		tab.WaitGone(t, pinOverview)
		tab.DblClick(t, `.pane[data-id$="/`+s+`"] .phead`)
		tab.Wait(t, `() => !document.getElementById("outBtn").disabled`, true)
		tab.Tap(t, pinTab)
		tab.WaitSel(t, `#ws[data-drawer] `+pinOverview)
		tab.Tap(t, "header.top .brand")
		tab.WaitGone(t, pinOverview)

		tab.Tap(t, pinSideOpen)
		tab.Tap(t, pinButton)
		tab.WaitSel(t, pinButton+`[aria-pressed="true"]`)
		tab.WaitGone(t, pinSideOpen)
		tab.WaitGone(t, pinTab)
		if s := pinStored(t, tab); s != "absent" {
			t.Fatalf("op-page-pin is %q after pinning, want it removed", s)
		}
		tab.Reload(t)
		tab.WaitText(t, pinOverview+" .nodes", local)
	})
}
