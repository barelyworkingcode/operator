// feature: B02
// cli: owner passkey, owner approve

package passkey

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// credentials counts the passkeys the node holds; op has no verb that lists them, so the test reads the node's own file.
func credentials(t *testing.T, n *fx.Node) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(n.Home, ".op", "authz", "passkeys.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Passkeys []json.RawMessage `json:"passkeys"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	return len(doc.Passkeys)
}

// TestAddDevice: op owner passkey prints a device link; a new device with an authenticator opens it, enrols, and the node holds one
// more passkey. The two views run one after the other: each adds a credential to the node's owner.
func TestAddDevice(t *testing.T) {
	for _, v := range page.AllViews() {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			op1 := fx.Load(t).Node(0)
			pu, err := url.Parse(op1.PageURL(t))
			if err != nil || pu.Port() == "" {
				t.Fatalf("page url %q: %v", op1.PageURL(t), err)
			}
			before := credentials(t, op1)

			r := op1.Op(t, "owner", "passkey", "--base", "http://localhost:"+pu.Port(), "--json")
			if r.Exit != 0 {
				t.Fatalf("passkey add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
			var doc struct {
				URL string `json:"url"`
			}
			r.JSON(t, &doc)

			tab := v.OpenURL(t, doc.URL)
			tab.WebAuthn(t)
			tab.WaitSel(t, `#go[data-ready="1"]`)
			tab.Tap(t, "#go")
			tab.WaitSel(t, "#msg.ok")

			if got := credentials(t, op1); got != before+1 {
				t.Fatalf("passkeys: %d before, %d after, want one more", before, got)
			}
		})
	}
}
