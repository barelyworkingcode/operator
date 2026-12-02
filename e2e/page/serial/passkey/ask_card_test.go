// feature: B08
// cli: owner approve, secret rm

package passkey

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

func TestAskCard(t *testing.T) {
	for _, v := range page.AllViews() {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			op1 := fx.Load(t).Node(0)
			op1.WaitState(t, "chief", "idle")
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
			tab := v.OpenURLClocked(t, doc.URL)
			tab.WebAuthn(t)
			tab.WaitSel(t, `#go[data-ready="1"]`)
			tab.Tap(t, "#go")
			tab.WaitSel(t, "#msg.ok")
			tab.Open(t, base+"/")
			tab.WaitSel(t, `#go[data-ready="1"]`)
			tab.Tap(t, "#go")
			tab.WaitSel(t, "#ws")

			has := func(name string) bool {
				r := op1.Op(t, "secret", "ls", "--json")
				if r.Exit != 0 {
					t.Fatalf("secret ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
				}
				var d struct {
					Secrets []struct {
						Name string `json:"name"`
					} `json:"secrets"`
				}
				r.JSON(t, &d)
				for _, s := range d.Secrets {
					if s.Name == name {
						return true
					}
				}
				return false
			}
			card := func(t *testing.T, act string) (*fx.Pending, string, string) {
				name := fx.Name(t, "card")
				if r := op1.OpStdin(t, "card-value\n", "secret", "add", name); r.Exit != 0 {
					t.Fatalf("secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
				}
				t.Cleanup(func() { op1.Op(t, "secret", "rm", name) })
				p := op1.AsSessionStart(t, "chief", "secret", "rm", name, "--yes")
				id := op1.WaitAsk(t, "chief", "op secret rm")
				sel := `[data-part="ask"][data-ask-id="` + id + `"] [data-act="` + act + `"]`
				tab.Clock(t, 5*time.Second)
				tab.WaitSel(t, sel)
				tab.Tap(t, sel)
				return p, name, id
			}
			expectNotice := func(t *testing.T, id, decision, name string) {
				t.Helper()
				want := "approval " + id + ": " + decision
				cmd := `"op secret rm ` + name + `"`
				var peek string
				fx.Eventually(t, 20*time.Second, func() bool {
					r := op1.Op(t, "peek", "chief", "-n", "200")
					peek = r.Stdout
					return r.Exit == 0 && strings.Contains(peek, "notice: approval") &&
						strings.Contains(peek, want) && strings.Contains(peek, cmd)
				})
				if got := strings.Count(peek, "approval "+id+":"); got != 1 {
					t.Fatalf("approval %s notice count = %d, want 1:\n%s", id, got, peek)
				}
				op1.WaitState(t, "chief", "idle")
			}
			t.Run("deny", func(t *testing.T) {
				p, name, id := card(t, "deny")
				if r := p.Wait(t); r.Exit != 13 {
					t.Fatalf("secret rm after Deny: exit %d, want 13: %s%s", r.Exit, r.Stdout, r.Stderr)
				}
				if !has(name) {
					t.Fatalf("secret %s is gone after Deny", name)
				}
				expectNotice(t, id, "deny", name)
			})
			t.Run("allow", func(t *testing.T) {
				p, name, id := card(t, "allow")
				if r := p.Wait(t); r.Exit != 0 {
					t.Fatalf("secret rm after Allow: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
				}
				if has(name) {
					t.Fatalf("secret %s is still there after Allow", name)
				}
				expectNotice(t, id, "allow", name)
			})
			// defence: the owner signs the release grant with the passkey on the page ask card; the active grant has no page card, and revoke is the CLI.
			t.Run("release_grant", func(t *testing.T) {
				p := op1.AsSessionStart(t, "chief", "owner", "approve", "--release-grant", "--repo", t.TempDir(), "--no-browser")
				id := op1.WaitAsk(t, "chief", "op owner approve --release-grant")
				sel := `[data-part="ask"][data-ask-id="` + id + `"] [data-act="allow"]`
				tab.Clock(t, 5*time.Second)
				tab.WaitSel(t, sel)
				tab.Tap(t, sel)
				if r := p.Wait(t); r.Exit != 0 {
					t.Fatalf("release grant after Allow: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
				}
				active := func() bool {
					var d struct {
						G *struct{ Active bool } `json:"release_grant"`
					}
					op1.Op(t, "owner", "approve", "--json").JSON(t, &d)
					return d.G != nil && d.G.Active
				}
				if !active() {
					t.Fatal("no active release_grant after Allow")
				}
				// defence: the page shows only the ask card; an active grant has no card, banner or Revoke button on it, and revoke stays the CLI.
				tab.WaitGone(t, sel)
				tab.Reload(t)
				tab.WaitSel(t, "#asks")
				if n := tab.Count(t, `[data-part="release-grant"]`); n != 0 {
					t.Fatalf("active grant renders %d page cards, want 0", n)
				}
				if r := op1.Op(t, "owner", "approve", "--release-grant", "--no"); r.Exit != 0 {
					t.Fatalf("revoke: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
				}
				fx.Eventually(t, 20*time.Second, func() bool { return !active() })
			})
		})
	}
}
