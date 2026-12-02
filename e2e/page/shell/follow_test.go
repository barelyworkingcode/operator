// feature: B28
// cli: start, stop, ps

package shell

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

const sessRow = `(sess) => !!document.querySelector('.nodes .srow[data-sid$="/' + sess + '"]')`

// TestFollowAndReconnect: a session started from the CLI shows in the open page with no reload; the page's socket is closed from the browser,
// the page shows "Reconnecting…", a session started while it was down shows once it reconnects, and the notice goes away.
func TestFollowAndReconnect(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		tab := v.Open(t)
		tab.Tap(t, `.treesw [data-mode="node"]`)
		tab.WaitSel(t, `.nodes .nrow`)

		a := op1.Session(t)
		tab.Wait(t, sessRow, a)

		// The page's reconnect timer calls connect() by name, so a no-op in its place keeps the socket down until the test restores it.
		var ok bool
		tab.Eval(t, `(() => { window.__connect = connect; connect = () => {}; sock.close(); return true; })()`, &ok)
		tab.Wait(t, `() => { const r = document.getElementById("recon"); return !r.hidden && r.textContent.includes("Reconnecting") }`, nil)

		b := op1.Session(t)
		if _, listed := op1.Ps(t, b); !listed {
			t.Fatalf("op ps does not list %s", b)
		}
		if n := tab.Count(t, `.nodes .srow[data-sid$="/`+b+`"]`); n != 0 {
			t.Fatalf("%s shows before the socket is back", b)
		}

		tab.Eval(t, `(() => { connect = window.__connect; connect(); return true; })()`, &ok)
		tab.Wait(t, sessRow, b)
		tab.Wait(t, `() => document.getElementById("recon").hidden`, nil)
	})
}
