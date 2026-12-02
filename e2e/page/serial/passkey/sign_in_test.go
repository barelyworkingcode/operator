// feature: B01
// cli: owner passkey

package passkey

import (
	"net/url"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestPasskeySignIn: a device enrols a passkey, then opens the page with no key and no cookie; the sign-in screen shows, the passkey
// button signs it in, and a second load without the key still shows the page. The credential lives in the context's authenticator, so
// the same context does the enrolling and the signing in; the enrolling adds no cookie. The views run one after the other.
func TestPasskeySignIn(t *testing.T) {
	for _, v := range page.AllViews() {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			op1 := fx.Load(t).Node(0)
			pu, err := url.Parse(op1.PageURL(t))
			if err != nil || pu.Port() == "" {
				t.Fatalf("page url %q: %v", op1.PageURL(t), err)
			}
			base := "http://localhost:" + pu.Port()

			r := op1.Op(t, "owner", "passkey", "--base", base, "--json")
			if r.Exit != 0 {
				t.Fatalf("passkey add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
			var doc struct {
				URL string `json:"url"`
			}
			r.JSON(t, &doc)

			before := credentials(t, op1)
			tab := v.OpenURL(t, doc.URL)
			tab.WebAuthn(t)
			tab.WaitSel(t, `#go[data-ready="1"]`)
			tab.Tap(t, "#go")
			tab.WaitSel(t, "#msg.ok")
			if got := credentials(t, op1); got != before+1 {
				t.Fatalf("passkeys: %d before, %d after, want one more", before, got)
			}

			tab.Open(t, base+"/")
			tab.WaitSel(t, `#go[data-ready="1"]`)
			if n := tab.Count(t, "#ws"); n != 0 {
				t.Fatalf("the page loaded before sign-in")
			}
			tab.Tap(t, "#go")
			tab.WaitSel(t, "#ws")
			tab.Tap(t, `.treesw [data-mode="node"]`)
			tab.WaitSel(t, ".nodes .nrow")

			tab.Open(t, base+"/")
			tab.WaitSel(t, "#ws")
			if n := tab.Count(t, `#go`); n != 0 {
				t.Fatalf("the sign-in screen shows on a second load")
			}
		})
	}
}
