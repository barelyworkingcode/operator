// feature: C13
// cli: send
// order: last

package frontend

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// pollMs is the page's own tick (page-core.js, setInterval(..., 10000)): the only timer that touches an idle mesh. The wait covers one more.
const pollMs = 10000

// TestNoRedrawIdle runs after the other page packages: a session another browser starts or ends redraws this pane. A pane's element survives the page's own poll on a quiet mesh, and a write to another session leaves it in place.
func TestNoRedrawIdle(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		a, b := op1.Session(t), op1.Session(t)
		op1.WaitState(t, a, "idle")
		op1.WaitState(t, b, "idle")

		tab := v.OpenClocked(t)
		tab.Tap(t, `.treesw [data-mode="node"]`)
		tab.WaitSel(t, `.nodes .srow[data-sid$="/`+a+`"]`)
		tab.Tap(t, `.nodes .srow[data-sid$="/`+a+`"]`)
		pane := `.pane[data-id$="/` + a + `"]`
		tab.WaitSel(t, pane+` .mark[data-state="idle"]`)

		// Tag the pane and count the mutations under it; the counter, not a sleep, is the assertion.
		var ok bool
		tab.Eval(t, `(() => { const e = document.querySelector(`+js(pane)+`); e.dataset.marker = "kept"; window.__muts = 0; window.__t0 = Date.now();
		  new MutationObserver((l) => { window.__muts += l.length; }).observe(e, {subtree: true, childList: true, characterData: true, attributes: true}); return true; })()`, &ok)

		same := func(when string) {
			t.Helper()
			var got struct {
				Same bool
				Muts int
			}
			tab.Eval(t, `({Same: document.querySelector(`+js(pane)+`)?.dataset.marker === "kept", Muts: window.__muts})`, &got)
			if !got.Same {
				t.Fatalf("%s: the pane's element was replaced (%d mutations seen)", when, got.Muts)
			}
		}

		tab.Clock(t, (pollMs+1500)*time.Millisecond)
		tab.Wait(t, `(ms) => Date.now() - window.__t0 > ms`, pollMs+1500)
		tab.Wait(t, `(_) => [...pending.values()].every((p) => p.onEvent)`, true)
		same("after the page's poll on an idle mesh")
		var idleMuts int
		tab.Eval(t, "window.__muts", &idleMuts)

		if r := op1.Op(t, "send", b, "hello"); r.Exit != 0 {
			t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		if r := op1.Op(t, "wait", b, "--timeout", "20s"); r.Exit != 0 {
			t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		op1.WaitState(t, b, "idle")
		same("after a send to " + b)
		t.Logf("%d mutations under the pane on an idle mesh", idleMuts)
	})
}
