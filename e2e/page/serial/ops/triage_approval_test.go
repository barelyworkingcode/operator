// feature: C15
// cli: secret add, secret rm

package ops

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestTriageApproval: a pending ask is a line under Approvals in Triage's Needs you; tapping it focuses the ask's own card, and Deny
// there takes both away. An ask's card covers the top of every open page, so the views run one after the other.
func TestTriageApproval(t *testing.T) {
	for _, v := range page.AllViews() {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			op1 := fx.Load(t).Node(0)
			op1.WaitState(t, "chief", "idle")
			tab := v.Open(t)
			tab.Tap(t, `#modes [data-mode="triage"]`)
			tab.WaitSel(t, `#tview [data-tview="needs"][aria-pressed="true"]`)

			name := fx.Name(t, "tri")
			op1.AddSecret(t, name, "tri-value")
			p := op1.AsSessionStart(t, "chief", "secret", "rm", name, "--yes")
			id := op1.WaitAsk(t, "chief", "op secret rm")
			row := `.nylist .nygroup[data-group="asks"] .nyitem[data-ask-id="` + id + `"]`
			card := `#asks [data-part="ask"][data-ask-id="` + id + `"]`
			tab.WaitSel(t, row)
			tab.Tap(t, row)
			tab.Wait(t, `(s) => { const c = document.querySelector(s); return !!c && c.contains(document.activeElement) && document.activeElement.tagName === "BUTTON"; }`, card)

			tab.Tap(t, card+` [data-act="deny"]`)
			if r := p.Wait(t); r.Exit != 13 {
				t.Fatalf("secret rm after Deny: exit %d, want 13: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
			tab.WaitGone(t, card)
			tab.WaitGone(t, row)
			op1.WaitState(t, "chief", "idle")
		})
	}
}
