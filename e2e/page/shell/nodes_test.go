// feature: B03
// cli: node ls

package shell

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// The Nodes list's selectors per view. The tree opens grouped by topic (the chief is running), which draws no node rows; the
// By node switch draws them. Both views draw the same markup, kept per view so a layout change is one edit.
var nodesSel = map[string]struct{ byNode, rows string }{
	"phone":  {`.treesw [data-mode="node"]`, ".nodes .nrow"},
	"tablet": {`.treesw [data-mode="node"]`, ".nodes .nrow"},
}

// TestNodesList: every host op node ls names appears as a row with its kind, and an online host's light is the idle one.
func TestNodesList(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		var d struct {
			Hosts []struct{ Name, Kind, State string }
		}
		op1.MustOpJSON(t, &d, "node", "ls", "--json")
		if len(d.Hosts) == 0 {
			t.Fatal("op node ls lists no hosts")
		}
		tab := v.Open(t)
		sel := nodesSel[v.Name]
		rows := sel.rows
		tab.Tap(t, sel.byNode)
		for _, h := range d.Hosts {
			// This node is "local" in op node ls (op1 is its fixture name) and op2, op3 are its peers; other tests may add nodes.
			if h.Name != "local" && h.Name != "op2" && h.Name != "op3" {
				continue
			}
			// The page's own row for the host: its kind text and, for an online host, the idle light.
			online := h.State == "online" || h.State == "up"
			tab.Wait(t, `([sel, name, kind, online]) => [...document.querySelectorAll(sel)].some(r =>
				r.querySelector(".nn").textContent === name && r.querySelector(".nk").textContent.includes(kind) &&
				(!online || !!r.querySelector(".light.idle")))`, []any{rows, h.Name, h.Kind, online})
		}
	})
}
