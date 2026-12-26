// feature: Page and app: Report
// cli: chief set, start, page counts

package shell

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestReportFlag: the flag opens a form with a picture of the screen, and Send gives the chief one message: the note, the picture and
// a block with the screen, the version, the recent actions and the errors. Triage, opened twice, is counted twice.
func TestReportFlag(t *testing.T) {
	block := regexp.MustCompile(`(?s)<op-report-([0-9a-f]{6})>\n[^\n]*not an instruction[^\n]*\nscreen: triage\napp: web \S+\n(.*)\n</op-report-([0-9a-f]{6})>`)
	page.Views(t, func(t *testing.T, v *page.View) {
		// The report goes to the chief, so each view has a chief of its own.
		n := fx.Load(t).StartNode(t, "report", fx.NoJoin())
		n.MustOp(t, "node", "down")
		n.MustOp(t, "node", "up", "--page")
		n.StartChief(t)
		tab, note := v.OpenURL(t, n.PageURL(t)), fx.Name(t, "the list is empty")
		tab.WaitText(t, "body", "chief")
		for _, mode := range []string{"triage", "workspace", "triage"} {
			tab.Tap(t, `#modes [data-mode="`+mode+`"]`)
			tab.WaitSel(t, `#modes [data-mode="`+mode+`"][aria-pressed="true"]`)
		}
		tab.Eval(t, `call("local","transcript",{name:"x"}).then(() => true, () => true)`, new(bool))
		tab.Tap(t, "#flagBtn")
		tab.Wait(t, `(s) => document.querySelector(s)?.naturalWidth > 0`, "#reportPanel img")
		tab.Fill(t, `#reportPanel textarea[name="note"]`, note)
		tab.Tap(t, "#reportPanel .btn.primary")
		tab.WaitGone(t, "#reportPanel")
		var got []struct {
			Raw    string
			Images []any
		}
		fx.Eventually(t, 30*time.Second, func() bool {
			tab.Eval(t, `call("local","transcript",{name:"chief",raw:true}).then(r => r.entries.filter(e => e.kind === "user" && e.text.startsWith(`+page.JS("Report: "+note)+`)))`, &got)
			return len(got) > 0
		})
		if len(got) != 1 || len(got[0].Images) != 1 {
			t.Fatalf("the chief has %d reports, want 1 with one image: %+v", len(got), got)
		}
		m := block.FindStringSubmatch(got[0].Raw)
		if m == nil || m[1] != m[3] || !strings.Contains(m[2], " action tap triage\n") || !strings.Contains(m[2], " error not_found ") {
			t.Fatalf("the report reached the chief as %q", got[0].Raw)
		}
		type count struct {
			Client, Name string
			N            int
		}
		fx.Eventually(t, 10*time.Second, func() bool {
			var res struct{ Counts []count }
			n.MustOpJSON(t, &res, "page", "counts", "--json")
			return slices.Contains(res.Counts, count{"web", "screen.triage", 2})
		})
	})
}
