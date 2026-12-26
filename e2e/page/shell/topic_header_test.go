// feature: B14
// cli: project create, topic new, send, peek

package shell

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestTopicHeader: a topic PM's pane shows its issue as a link with the topic title and chips for project, status and workflow, folded behind a centred handle on its border that pulls the whole block down and folds it up again; a topic
// with no issue shows a "no issue" chip and no link; a global Azure DevOps project links to its work item without a folder;
// a rename shows in the header with a leading ref dropped and the link unchanged; on the phone it does not scroll sideways; on the tablet a double-click on the zoomed pane's head zooms back out. Kind: per view,
// cross-platform. No fetch is made for it (read from the diff).
func TestTopicHeader(t *testing.T) {
	op1 := fx.Load(t).Node(0)
	global := fx.Name(t, "hdr-global")
	op1.MustOp(t, "project", "create", global, "--scope", "global", "--git-url", "https://dev.azure.com/acme/global/_git/global", "--tool", "claude", "--nodes", "op2")
	t.Cleanup(func() { op1.Op(t, "project", "rm", global) })
	var globalTopic struct{ ID, Lead string }
	op1.MustOpJSON(t, &globalTopic, "topic", "new", fx.Name(t, "hdr-global-title"), "--project", global, "--issue", "2646", "--json")
	t.Cleanup(func() { op1.Op(t, "topic", "done", globalTopic.ID) })

	page.Views(t, func(t *testing.T, v *page.View) {
		proj, title, plain := fx.Name(t, "hdr"), fx.Name(t, "hdr-title"), fx.Name(t, "hdr-plain")
		op1.MustOp(t, "project", "create", proj, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude", "--git-url", "https://github.com/acme/widgets.git")
		t.Cleanup(func() { op1.Op(t, "project", "rm", proj) })
		var rec struct{ ID, Lead string }
		op1.MustOpJSON(t, &rec, "topic", "new", title, "--project", proj, "--workflow", "fix", "--issue", "2530", "--json")
		t.Cleanup(func() { op1.Op(t, "topic", "done", rec.ID) })
		op1.WaitState(t, rec.Lead, "idle")
		plainID := op1.NewTopic(t, plain)
		plainLead := showTopic(t, op1, plainID).Lead

		text, _ := json.Marshal(strings.Repeat("paragraph\n\n", 80) + "header-tail")
		line := fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":%s}]}}`, text)
		op1.SendJournal(t, rec.Lead, line)
		fx.Eventually(t, 30e9, func() bool { return strings.Contains(op1.Op(t, "peek", rec.Lead, "-n", "1000").Stdout, "header-tail") })
		op1.WaitState(t, rec.Lead, "idle")

		host := page.LocalHost(t, op1)
		pane := func(lead string) string { return `.pane:has(form.compose[data-sid="` + host + "/" + lead + `"])` }
		tab := v.Open(t)
		tab.Tap(t, `.treesw [data-mode="topic"]`)
		tab.Tap(t, `.nodes .trow[data-topic="`+rec.ID+`"] .tn`)
		p := pane(rec.Lead)
		tab.WaitSel(t, p+" .topichead a.issueref")

		var got struct {
			Href, Link, Name string
			Chips            []string
		}
		tab.Eval(t, `(() => { const h = document.querySelector(`+"`"+p+" .topichead`"+`); const a = h.querySelector("a");
			return {Href: a.getAttribute("href"), Link: a.textContent, Name: h.querySelector(".th-name").textContent,
				Chips: [...h.querySelectorAll(".th-chips .chip")].map(c => c.textContent)}; })()`, &got)
		if got.Href != "https://github.com/acme/widgets/issues/2530" || got.Link != proj+"#2530" || got.Name != title ||
			strings.Join(got.Chips, "|") != proj+"|open|fix" {
			t.Errorf("header %+v; want link %s#2530, title %q, chips %s|open|fix", got, proj, title, proj)
		}

		renamed := title + " renamed"
		op1.MustOp(t, "topic", "rename", rec.ID, proj+"#2530 "+renamed)
		tab.Wait(t, `() => document.querySelector(`+"`"+p+" .topichead .th-name`"+`)?.textContent === `+page.JS(renamed), true)
		var href string
		tab.Eval(t, `document.querySelector(`+"`"+p+" .topichead a.issueref`"+`).getAttribute("href")`, &href)
		if href != "https://github.com/acme/widgets/issues/2530" {
			t.Errorf("href after rename %q; want the issue link", href)
		}

		// the header opens folded to its handle, centred on the border line; the handle pulls the whole block down and folds it again
		q := func(sel string) string { return `document.querySelector(` + "`" + p + " " + sel + "`" + `)` }
		state := func(open bool) {
			o := strconv.FormatBool(open)
			cond := q(".topichead") + `.open === ` + o + ` && ` + q(".th-title") + `.checkVisibility() === ` + o + ` && ` + q(".th-chips") + `.checkVisibility() === ` + o
			if open {
				cond += ` && ` + q("a.issueref") + `.getClientRects().length > 0 && ` + q(".th-name") + `.getClientRects().length > 0`
			} else {
				cond += ` && (() => { const f = ` + q(".th-fold") + `.getBoundingClientRect(), h = ` + q(".topichead") + `.getBoundingClientRect(), x = f.left + f.width / 2;
					return Math.abs(x - (h.left + h.width / 2)) <= 1 && f.top < h.bottom && f.bottom > h.bottom && !!document.elementFromPoint(x, f.top + 2)?.closest(".th-fold") })()`
			}
			tab.Wait(t, `() => `+cond, true)
		}
		state(false)
		tab.Tap(t, p+" .topichead .th-fold")
		state(true)
		tab.Tap(t, p+" .topichead .th-fold")
		state(false)

		if !v.IsTablet() {
			var fits bool
			tab.Eval(t, `(() => { const e = document.querySelector(`+"`"+p+"`"+`); return e.scrollWidth <= e.clientWidth })()`, &fits)
			if !fits {
				t.Errorf("the pane scrolls sideways at phone width")
			}
			tab.Tap(t, `#crumbs .back`)
		}

		tab.Tap(t, `.nodes .trow[data-topic="`+plainID+`"] .tn`)
		p = pane(plainLead)
		tab.WaitSel(t, p+" .topichead")
		var plainGot struct {
			Name  string
			Links int
			Chips []string
		}
		tab.Eval(t, `(() => { const h = document.querySelector(`+"`"+p+" .topichead`"+`);
			return {Name: h.querySelector(".th-name").textContent, Links: h.querySelectorAll("a").length,
				Chips: [...h.querySelectorAll(".chip")].map(c => c.textContent)}; })()`, &plainGot)
		if plainGot.Name != plain || plainGot.Links != 0 || !strings.Contains(strings.Join(plainGot.Chips, "|"), "no issue") {
			t.Errorf("plain topic header %+v; want title %q, no link, chip \"no issue\"", plainGot, plain)
		}

		// a mouse double-click: the tablet only
		if v.IsTablet() {
			tab.DblClick(t, p+" .phead")
			tab.Wait(t, `() => !document.getElementById("outBtn").disabled`, true)
			tab.DblClick(t, p+" .phead")
			tab.Wait(t, `() => document.getElementById("outBtn").disabled`, true)
		} else {
			tab.Tap(t, `#crumbs .back`)
		}

		tab.Tap(t, `.nodes .trow[data-topic="`+globalTopic.ID+`"] .tn`)
		p = pane(globalTopic.Lead)
		tab.Tap(t, p+" .topichead .th-fold")
		var link struct{ Href, Text string }
		tab.Eval(t, `(() => { const a = `+q(".topichead a.issueref")+`;
			return {Href: a.getAttribute("href"), Text: a.textContent}; })()`, &link)
		if link.Href != "https://dev.azure.com/acme/global/_workitems/edit/2646" || link.Text != global+"#2646" {
			t.Errorf("global topic issue link %+v; want %s#2646", link, global)
		}
	})
}
