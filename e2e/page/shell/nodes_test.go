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
		if !v.IsTablet() {
			return // the nodes wire is the same in every view; one view sets and clears the node-wide setting
		}
		// The nodes answer and the first follow event name the chief's assistant project; with none set the key holds "".
		asst := fx.Name(t, "asst")
		op1.MustOp(t, "chief", "set", "--assistant", asst)
		t.Cleanup(func() { op1.Op(t, "chief", "set", "--assistant", "") })
		for _, params := range []map[string]any{{}, {"follow": true}} {
			if got := nodesAssistant(t, tab, params); got != asst {
				t.Fatalf("nodes %v: assistant_project %q, want %q", params, got, asst)
			}
		}
		op1.MustOp(t, "chief", "set", "--assistant", "")
		if got := nodesAssistant(t, tab, map[string]any{}); got != "" {
			t.Fatalf("nodes with none set: assistant_project %q, want \"\"", got)
		}
	})
}

// nodesAssistant sends one nodes frame on a fresh /ws from the tab and returns assistant_project of its first frame:
// an event for a follow, else a result. A missing envelope or a value that is not a string comes back as a <marker>.
func nodesAssistant(t *testing.T, tab *page.Tab, params map[string]any) string {
	t.Helper()
	envelope := "result"
	if params["follow"] == true {
		envelope = "event"
	}
	var got string
	tab.Eval(t, `new Promise((ok, fail) => {
		const ws = new WebSocket(location.origin.replace(/^http/, "ws") + "/ws");
		ws.onopen = () => ws.send(JSON.stringify({id: "1", method: "nodes", params: `+page.JS(params)+`}));
		ws.onmessage = e => {
			const a = JSON.parse(e.data), o = a[`+page.JS(envelope)+`];
			if (a.id !== "1") return;
			ws.close();
			ok(!o ? "<no envelope: " + e.data + ">" : typeof o.assistant_project === "string" ? o.assistant_project : "<not a string: " + JSON.stringify(o.assistant_project) + ">");
		};
		ws.onerror = () => fail(new Error("ws error"));
	})`, &got)
	return got
}
