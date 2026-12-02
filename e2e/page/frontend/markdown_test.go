// feature: C08
// cli: send, peek

package frontend

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// markdownPane has the stand-in say each text as one assistant message (standin journal), waits until the CLI's peek shows the last
// of them, and opens the session's pane in the page. It answers the tab and the pane's selector.
func markdownPane(t *testing.T, v *page.View, texts []string, last string) (*page.Tab, string) {
	t.Helper()
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t)
	op1.WaitState(t, name, "idle")
	var lines []string
	for _, x := range texts {
		b, _ := json.Marshal(x)
		lines = append(lines, fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":%s}]}}`, b))
	}
	path := filepath.Join(t.TempDir(), "journal")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := op1.Op(t, "send", name, "standin journal "+path); r.Exit != 0 {
		t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	fx.Eventually(t, 30*time.Second, func() bool {
		r := op1.Op(t, "peek", name, "-n", "1000", "--json")
		return r.Exit == 0 && strings.Contains(r.Stdout, last)
	})
	op1.WaitState(t, name, "idle")

	id := localHost(t, op1) + "/" + name
	tab := v.Open(t)
	saved, _ := json.Marshal([]string{id})
	key, _ := json.Marshal(string(saved))
	tab.Eval(t, "(localStorage.setItem('op-page-open', "+string(key)+"), true)", new(bool))
	tab.Reload(t)
	pane := `.pane[data-sid="` + id + `"]`
	if v.Touch {
		tab.Tap(t, `.card[data-sid="`+id+`"] .chead`)
		pane = ".pane"
	}
	tab.WaitSel(t, pane+" .mark")
	// the page draws with the library once it has loaded
	tab.Wait(t, `() => document.documentElement.dataset.md === "ready"`, nil)
	return tab, pane
}

// TestMarkdownRender: a reply of a heading, a list, a code block, a table and a link draws as those elements, and the link opens in a new
// tab without an opener.
func TestMarkdownRender(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		text := "# Heading mdr\n\n- first item\n- second item\n\n```go\nfmt.Println(1)\n```\n\n| col a | col b |\n|---|---|\n| cell 1 | cell 2 |\n\n[the link](https://example.com/docs)"
		tab, pane := markdownPane(t, v, []string{text}, "Heading mdr")
		md := pane + ` .md[data-md="html"]`
		tab.WaitSel(t, md+" h1")
		tab.WaitText(t, md+" h1", "Heading mdr")
		for sel, want := range map[string]int{md + " ul > li": 2, md + " .codeblock pre code": 1, md + " table": 1, md + " table td": 2} {
			if got := tab.Count(t, sel); got != want {
				t.Errorf("%s: %d elements, want %d", sel, got, want)
			}
		}
		tab.WaitText(t, md+" li:first-child", "first item")
		tab.WaitText(t, md+" .codeblock pre", "fmt.Println(1)")
		tab.WaitText(t, md+" table td:first-child", "cell 1")
		var a struct{ Href, Target, Rel, Text string }
		tab.Eval(t, `(() => { const a = document.querySelector(`+"`"+md+` a`+"`"+`); return {Href: a.getAttribute("href"), Target: a.getAttribute("target"), Rel: a.getAttribute("rel"), Text: a.textContent}; })()`, &a)
		if a.Href != "https://example.com/docs" || a.Text != "the link" || a.Target != "_blank" || a.Rel != "noopener noreferrer" {
			t.Errorf("link = %+v, want href https://example.com/docs, target _blank, rel noopener noreferrer", a)
		}
	})
}
