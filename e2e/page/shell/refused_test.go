// feature: B06
// cli: node refusals, start

package shell

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// refusedSel is the Refused list's line selector per view; the part sits under the Nodes list on both.
var refusedSel = map[string]string{"phone": ".nodes .refused .rline", "tablet": ".nodes .refused .rline"}

// TestRefusedList: a worker's repeated refused verb is one row on the page, with the repeat count, the verb and a time.
func TestRefusedList(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		worker := op1.Session(t)
		target := fx.Name(t, "none")
		for i := 0; i < 2; i++ {
			if r := op1.AsWorker(t, worker, "stats", target); r.Exit != 13 {
				t.Fatalf("worker stats: exit %d, want 13: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
		}
		var doc struct {
			Refusals []struct{ Caller, Method, Target, Outcome string }
		}
		op1.Op(t, "node", "refusals", "--json").JSON(t, &doc)
		n := 0
		for _, e := range doc.Refusals {
			if strings.Contains(e.Caller, worker) && e.Method == "stats" {
				n++
			}
		}
		if n < 2 {
			t.Fatalf("op node refusals lists %d stats refusals for %s, want at least 2: %+v", n, worker, doc.Refusals)
		}

		tab := v.OpenClocked(t)
		tab.Wait(t, `(_) => !!sock && sock.readyState === 1`, true)
		tab.Clock(t, 11*time.Second)
		// The page folds a caller's refusals into one line: "<caller> x<n> <methods>" and the time since in .rwhen.
		// Plain CSS cannot pick a line by its text, so the predicate reads the matching lines and returns their texts.
		lines := `([sel, who]) => [...document.querySelectorAll(sel)].filter(r => r.querySelector(".rtext").textContent.includes(who))`
		tab.Wait(t, `(a) => (`+lines+`)(a).length > 0`, []any{refusedSel[v.Name], worker})
		var got []struct{ Text, When string }
		tab.Eval(t, `(`+lines+`)(`+jsonArgs(refusedSel[v.Name], worker)+`).map(r => ({Text: r.querySelector(".rtext").textContent, When: r.querySelector(".rwhen").textContent}))`, &got)
		if len(got) != 1 {
			t.Fatalf("page shows %d rows for %s, want 1: %+v", len(got), worker, got)
		}
		if want := "worker " + worker + " x" + strconv.Itoa(n) + " stats"; got[0].Text != want {
			t.Fatalf("row text %q, want %q", got[0].Text, want)
		}
		if strings.TrimSpace(got[0].When) == "" {
			t.Fatal("refused row has no time since")
		}
	})
}

func jsonArgs(a ...string) string { b, _ := json.Marshal(a); return string(b) }
