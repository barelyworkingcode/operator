// feature: B26
// cli: page open
// order: last

package pane

import (
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestFilePaneViewers: op page open shows each file kind in its pane (a Markdown mermaid fence as a diagram); the route serves each kind safely, refuses a signed-out or closed or rotated token, and Reload shows the new content.
func TestFilePaneViewers(t *testing.T) {
	op1 := fx.Load(t).Node(0)
	for _, v := range page.AllViews() {
		t.Run(v.Name, func(t *testing.T) {
			tab := v.Open(t)
			jar, _ := cookiejar.New(nil)
			signedIn := http.Client{Jar: jar}
			signedIn.Get(op1.PageURL(t))
			csp := "sandbox; default-src 'none'; script-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"
			open := func(ext, body string) (id, sel, path string, closePane func()) {
				path = filepath.Join(t.TempDir(), "f"+ext)
				os.WriteFile(path, []byte(body), 0o644)
				var res struct{ Pane string }
				tab.Wait(t, "() => focusSeq !== null", nil)
				op1.MustOpJSON(t, &res, "page", "open", path, "--json")
				if v.Touch {
					tab.Tap(t, `.card.file .chead`)
				}
				sel = `.pane[data-id="p:file:` + res.Pane + `"]`
				tab.WaitSel(t, sel)
				return res.Pane, sel, path, func() { tab.Click(t, sel+` [data-act="file-close"]`); tab.WaitGone(t, sel) }
			}
			urlOf := func(id string) (u string) {
				tab.Eval(t, `new URL(FILES.find((f) => f.id === "`+id+`").url, location.origin).href`, &u)
				return u
			}
			get := func(c *http.Client, u string) *http.Response {
				r, err := c.Get(u)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			safe := func(r *http.Response, want int, typ string) {
				status, h := r.StatusCode, r.Header.Get
				if status != want || !strings.HasPrefix(h("content-type"), typ) || (h("content-security-policy") != csp && (typ != "application/pdf" || !strings.Contains(h("content-security-policy"), "script-src 'none'"))) ||
					h("x-content-type-options")+h("cache-control")+h("referrer-policy")+h("set-cookie") != "nosniffno-storeno-referrer" {
					t.Fatalf("status %d (want %d), type %q, headers %q %q %q %q, csp %q", status, want, h("content-type"), h("x-content-type-options"), h("cache-control"), h("referrer-policy"), h("set-cookie"), h("content-security-policy"))
				}
			}
			text := `(a) => new RegExp(a[1]).test(document.querySelector(a[0]).innerText)`
			for _, u := range tab.Requests(t) {
				if strings.Contains(u, "mermaid") {
					t.Fatalf("diagram library fetched before any diagram: %s", u)
				}
			}
			id, sel, md, closePane := open(".md", "# Title\n\n<script>window.__xss=1</script>\n\n```mermaid\nflowchart LR\nsubgraph S1[Stage one]\nA-->B\nend\nB-->C-->D-->E-->F\n```\n\n```mermaid\nflowchart LR\nA-->>>\n```\n")
			tab.WaitSel(t, sel+" h1")
			// the good fence draws as a diagram with its source hidden; the bad one stays a visible code block
			tab.Wait(t, `(s) => { const g = document.querySelector(s + ' [data-diagram="drawn"] .diagram svg'), f = document.querySelector(s + ' [data-diagram="failed"] pre');
				const p = document.querySelector(s + ' [data-diagram="drawn"] > pre');
				return !!g && g.textContent.includes("Stage one") && !!p && p.getClientRects().length === 0 && !!f && f.getClientRects().length > 0 && f.textContent.includes("A-->>>") }`, sel)
			if v.Touch {
				tab.Wait(t, `(s) => { const d = document.querySelector(s + " .diagram"); return d.scrollWidth > d.clientWidth }`, sel)
			}
			tab.Wait(t, `() => window.__xss === undefined`, nil)
			tab.Wait(t, text, []string{sel + " h1", `^Title$`})
			tab.Wait(t, `(a) => [".ptitle", ".psub"].every((s, i) => document.querySelector(a[0] + " " + s).innerText.includes(a[i + 1]))`, []string{sel, filepath.Base(md), md})
			tab.Click(t, sel+` button:has-text("Source")`)
			tab.Wait(t, text, []string{sel, `(^|\n)2(\s|$)[\s\S]*# Title[\s\S]*<script>window\.__xss=1</script>`})
			old := urlOf(id)
			os.WriteFile(md, []byte("# Changed\n"), 0o644)
			tab.Click(t, sel+` [data-act="file-reload"]`)
			tab.Wait(t, `(a) => FILES.find((f) => f.id === a[0]).url !== a[1]`, []string{id, old})
			tab.Wait(t, text, []string{sel, "Changed"})
			if r := get(&signedIn, old); r.StatusCode != http.StatusUnauthorized {
				t.Fatalf("old token answers %d, want 401", r.StatusCode)
			}
			closePane()
			var u string
			pdf := "%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 20 20]>>endobj\n" +
				"xref\n0 4\n0000000000 65535 f \n0000000009 00000 n \n0000000052 00000 n \n0000000101 00000 n \ntrailer<</Size 4/Root 1 0 R>>\nstartxref\n162\n%%EOF\n"
			for _, c := range []struct{ ext, body, wait, typ string }{
				{".bin", "a\x00b", `(s) => /Binary file.*\b3\b/.test(document.querySelector(s).innerText)`, "text/plain; charset=utf-8"},
				{".svg", `<svg xmlns="http://www.w3.org/2000/svg" width="4" height="4"><script>window.__xss=1</script></svg>`,
					`(s) => { const i = document.querySelector(s + " img"); return i && i.complete && i.naturalWidth > 0 && window.__xss === undefined }`, "image/svg+xml"},
				{".pdf", pdf, `(s) => !!document.querySelector(s + ' iframe[src*="/files/"]')`, "application/pdf"},
				{".html", "<h1>x</h1><script>window.__xss=1</script>", `(s) => /<h1>x<\/h1>/.test(document.querySelector(s).innerText)`, "text/plain; charset=utf-8"},
			} {
				id, sel, _, closePane = open(c.ext, c.body)
				tab.Wait(t, c.wait, sel)
				u = urlOf(id)
				safe(get(&signedIn, u), 200, c.typ)
				if c.ext == ".html" {
					safe(get(&http.Client{}, u), 401, c.typ)
				}
				closePane()
			}
			if r := get(&signedIn, u); r.StatusCode != http.StatusUnauthorized {
				t.Fatalf("closed token answers %d, want 401", r.StatusCode)
			}
		})
	}
}
