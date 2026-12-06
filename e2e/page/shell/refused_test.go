// feature: B06
// cli: node refusals, mcp add

package shell

import (
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// refusedSel is the Refused list's line selector per view; the part sits under the Nodes list on both.
var refusedSel = map[string]string{"phone": ".nodes .refused .rline", "tablet": ".nodes .refused .rline"}

// TestRefusedList: a terminal with no login refused a call the owner must sign in for; the page shows it as a row
// with the caller, the method and a time.
func TestRefusedList(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := fx.Name(t, "mcp")
		if r := op1.OpNoLogin(t, "mcp", "add", name, "--", "true"); r.Exit != 14 {
			t.Fatalf("mcp add with no login: exit %d, want 14: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var doc struct {
			Refusals []struct{ Caller, Method, Target string }
		}
		op1.MustOpJSON(t, &doc, "node", "refusals", "--json")
		found := false
		for _, e := range doc.Refusals {
			found = found || e.Caller == "operator" && e.Method == "mcp.put"
		}
		if !found {
			t.Fatalf("op node refusals has no operator mcp.put refusal: %+v", doc.Refusals)
		}

		tab := v.OpenClocked(t)
		tab.Wait(t, `(_) => !!sock && sock.readyState === 1`, true)
		tab.Clock(t, 11*time.Second)
		// The page folds a caller's refusals into one line, "<caller> tried op <method> <target>" or
		// "<caller> x<n> <methods>", with the time since in .rwhen. The predicate returns the operator's mcp.put lines.
		lines := `([sel]) => [...document.querySelectorAll(sel)].filter(r => { const s = r.querySelector(".rtext").textContent; return s.startsWith("operator ") && s.includes("mcp.put") })`
		tab.Wait(t, `(a) => (`+lines+`)(a).length > 0`, []any{refusedSel[v.Name]})
		var got []struct{ Text, When string }
		tab.Eval(t, `(`+lines+`)(`+page.JS([]string{refusedSel[v.Name]})+`).map(r => ({Text: r.querySelector(".rtext").textContent, When: r.querySelector(".rwhen").textContent}))`, &got)
		if len(got) != 1 {
			t.Fatalf("page shows %d operator rows, want 1: %+v", len(got), got)
		}
		if strings.TrimSpace(got[0].When) == "" {
			t.Fatal("refused row has no time since")
		}
	})
}
