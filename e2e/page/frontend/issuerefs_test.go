// feature: C08
// cli: project create, topic new, send, peek

package frontend

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestIssueRefs: in a topic lead's reply, name#N and a bare #N link to the project's GitHub issue whatever the case of name; an unknown name, inline code and an
// existing link are left alone. In an Azure DevOps project's topic #N and AB#N link to the work item, a pull request number stays plain, and a project
// named ab takes AB#N. Kind: per view, cross-platform. The chief-repo rows need a chief folder with a GitHub origin, which no
// door reaches here (owner pass).
func TestIssueRefs(t *testing.T) {
	body := func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		proj := fx.Name(t, "refs")
		op1.MustOp(t, "project", "create", proj, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude", "--git-url", "https://github.com/acme/widgets.git")
		t.Cleanup(func() { op1.Op(t, "project", "rm", proj) })
		var topic struct{ ID, Lead string }
		op1.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "refs"), "--project", proj, "--json")
		t.Cleanup(func() { op1.Op(t, "topic", "done", topic.ID) })
		op1.WaitState(t, topic.Lead, "idle")

		journalSay(t, op1, topic.Lead, []string{proj + "#12 #7 " + strings.ToUpper(proj[:1]) + proj[1:] + "#13 " + strings.ToUpper(proj) + "#14 nosuch#3 `" + proj + "#4` [x](https://example.com/a#5)"}, "nosuch#3")

		tab, pane := v.OpenPane(t, op1, topic.Lead)
		tab.Wait(t, `() => document.documentElement.dataset.md === "ready"`, nil)
		tab.WaitSel(t, pane+" a.issueref")

		var got struct {
			Hrefs     []string
			CodeLinks int
			Example   string
		}
		tab.Eval(t, `(() => { const p = document.querySelector(`+"`"+pane+"`"+`);
			const ex = p.querySelector('a[href^="https://example.com"]');
			return {Hrefs: [...p.querySelectorAll('a.issueref')].map(a => a.getAttribute('href')),
				CodeLinks: p.querySelectorAll('code a').length, Example: ex ? ex.getAttribute('href') : ''}; })()`, &got)
		want := "https://github.com/acme/widgets/issues/12 https://github.com/acme/widgets/issues/7 https://github.com/acme/widgets/issues/13 https://github.com/acme/widgets/issues/14"
		if strings.Join(got.Hrefs, " ") != want || got.CodeLinks != 0 || got.Example != "https://example.com/a#5" {
			t.Errorf("issue links %v, code links %d, example %q; want %s, 0, https://example.com/a#5", got.Hrefs, got.CodeLinks, got.Example, want)
		}
		tab.Shot(t, "issuerefs")

		ado := fx.Name(t, "ado")
		op1.MustOp(t, "project", "create", ado, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude", "--git-url", "https://dev.azure.com/acme/app/_git/app")
		t.Cleanup(func() { op1.Op(t, "project", "rm", ado) })
		op1.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "ado"), "--project", ado, "--json")
		adoTopic := topic.ID
		t.Cleanup(func() { op1.Op(t, "topic", "done", adoTopic) })
		op1.WaitState(t, topic.Lead, "idle")
		// evidence: a number after a bold PR linked to a work item.
		journalSay(t, op1, topic.Lead, []string{"#7 AB#8 PR #9 pull request #9 **PR** #11 " + proj + "#12 ado-tail"}, "ado-tail")
		// evidence: a number in a URL in the owner's plain-text message linked to a work item. The lead's echo repeats the message.
		op1.MustOp(t, "send", topic.Lead, "#7 https://example.com/?id=#13")
		fx.Eventually(t, 30e9, func() bool { return strings.Contains(op1.Op(t, "peek", topic.Lead).Stdout, "echo: #7") })
		links := func(want ...string) {
			tab, pane := v.OpenPane(t, op1, topic.Lead)
			tab.Wait(t, `([pane, ...want]) => [...document.querySelectorAll(pane + " a.issueref")].map(a => a.getAttribute("href")).join(" ") === want.join(" ")`, append([]string{pane}, want...))
		}
		item, widget := "https://dev.azure.com/acme/app/_workitems/edit/", "https://github.com/acme/widgets/issues/12"
		links(item+"7", item+"8", widget, item+"7", item+"7")
		op1.MustOp(t, "project", "create", "ab", "--scope", "local", "--dir", t.TempDir(), "--tool", "claude", "--git-url", "https://github.com/acme/ab.git")
		t.Cleanup(func() { op1.Op(t, "project", "rm", "ab") })
		links(item+"7", "https://github.com/acme/ab/issues/8", widget, item+"7", item+"7")
	}
	// The project ab is node-wide, so the views run one after the other.
	for _, v := range page.AllViews() {
		t.Run(v.Name, func(t *testing.T) { body(t, &v) })
	}
}
