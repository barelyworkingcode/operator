// feature: B28
// cli: page link

package ops

import (
	"sync"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// A new key signs every open page out, so one view runs at a time.
var rekey sync.Mutex

// TestSignedOut: op page link --new changes the key; the open page, once its socket drops, says it is signed out, and a new
// context opened with the new link loads the page.
func TestSignedOut(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		rekey.Lock()
		defer rekey.Unlock()
		op1 := fx.Load(t).Node(0)
		old := v.Open(t)

		op1.WaitState(t, "chief", "idle")
		p := op1.AsSessionStart(t, "chief", "page", "link", "--new", "--json")
		id := op1.WaitAsk(t, "chief", "op page link")
		if r := op1.Op(t, "owner", "approve", id); r.Exit != 0 {
			t.Fatalf("owner approve %s: exit %d: %s%s", id, r.Exit, r.Stdout, r.Stderr)
		}
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("chief page link --new after the owner's yes: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var ok bool
		old.Eval(t, `(() => { sock.close(); return true; })()`, &ok)
		old.Wait(t, `() => { const r = document.getElementById("recon"); return !r.hidden && r.textContent.includes("Signed out") }`, nil)

		fresh := v.Open(t)
		fresh.Tap(t, `.treesw [data-mode="node"]`)
		fresh.WaitSel(t, `.nodes .nrow`)
		fresh.Wait(t, `() => document.getElementById("recon").hidden`, nil)
	})
}
