// feature: B26
// cli: page mockup, page focus
// order: last

package pane

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// makeMockup writes mockups/<slug>/index.html in op1's chief folder: a heading and a body tall enough to scroll.
func makeMockup(t *testing.T, op1 *fx.Node, slug, heading string) {
	t.Helper()
	dir := filepath.Join(op1.Home, "chief", "mockups", slug)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	html := `<!doctype html><html><head><title>` + heading + `</title></head><body><h1 id="h">` + heading + `</h1><div style="height:3000px">tall</div></body></html>`
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
}

// openMockup opens the slug's pane as the chief's verb does and returns its selector in the page: the pane on the tablet,
// the zoomed pane after a tap on its card on the phone. Closing it at the end keeps the node's panes for the next test.
func openMockup(t *testing.T, v *page.View, tab *page.Tab, op1 *fx.Node, slug string) string {
	t.Helper()
	var res struct {
		Slug string `json:"slug"`
		Pane string `json:"pane"`
	}
	tab.Wait(t, "() => focusSeq !== null", nil)
	r := op1.Op(t, "page", "mockup", slug, "--json")
	if r.Exit != 0 {
		t.Fatalf("page mockup: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r.JSON(t, &res)
	if res.Slug != slug || res.Pane == "" {
		t.Fatalf("page mockup answered %+v for %s", res, slug)
	}
	closeMockupAtEnd(t, tab, res.Pane)
	if v.Touch {
		card := `.card.mockup[data-mid="` + res.Pane + `"] .chead`
		tab.WaitSel(t, card)
		tab.Tap(t, card)
	}
	tab.WaitSel(t, `.pane[data-id="p:mockup:`+res.Pane+`"][data-state="loaded"]`)
	return res.Pane
}

// closeMockupAtEnd closes the pane as its own close button does when the test ends: panes are node-wide, so one left open
// would be in the next test's page and the other view's.
func closeMockupAtEnd(t *testing.T, tab *page.Tab, pane string) {
	t.Helper()
	t.Cleanup(func() {
		tab.Eval(t, `(call("", "mockups", {close: "`+pane+`"}), true)`, new(bool))
		tab.Wait(t, `(id) => !MOCKUPS.some((m) => m.id === id) && !document.querySelector('#frames .mockup-frame[data-mid="' + id + '"]')`, pane)
	})
}

// TestMockupOpen: the views run one after the other, as page focus acts on every page of the node. A mockup in the chief's folder opens: op page mockup opens a pane on the page that renders its heading.
func TestMockupOpen(t *testing.T) {
	for _, v := range page.AllViews() {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			op1 := fx.Load(t).Node(0)
			slug := fx.Name(t, "mo")
			heading := "Heading " + slug
			makeMockup(t, op1, slug, heading)

			tab := v.Open(t)
			mid := openMockup(t, &v, tab, op1, slug)

			var h string
			tab.FrameEval(t, "/"+slug+"/", `document.getElementById("h").textContent`, &h)
			if h != heading {
				t.Fatalf("the frame shows heading %q, want %q", h, heading)
			}
			// page focus is the chief's verb and names a session: it brings that pane forward and leaves the mockup pane open
			if r := op1.AsWorker(t, "chief", "page", "focus", "chief", "--json"); r.Exit != 0 || !strings.Contains(r.Stdout, `"viewers"`) {
				t.Fatalf("page focus chief: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
			tab.WaitSel(t, `#frames .mockup-frame[data-mid="`+mid+`"]`)
			var src string
			tab.Eval(t, `document.querySelector('#frames .mockup-frame[data-mid="`+mid+`"]').getAttribute("src")`, &src)
			if !strings.Contains(src, "/mockups/") || !strings.Contains(src, "/"+slug+"/") {
				t.Fatalf("frame src %q does not name the mockup path and slug", src)
			}
		})
	}
}

// TestMockupThemeAndScroll: the frame takes the system colour scheme the page follows; a scrolled mockup keeps its scroll, and its frame
// does not reload, when a CLI event (a second mockup opened) redraws the page.
func TestMockupThemeAndScroll(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		slug, other := fx.Name(t, "ms"), fx.Name(t, "ms2")
		makeMockup(t, op1, slug, "Heading "+slug)
		makeMockup(t, op1, other, "Heading "+other)

		tab := v.Open(t)
		mid := openMockup(t, v, tab, op1, slug)
		bg := func() string {
			var s string
			tab.FrameEval(t, "/"+slug+"/", `getComputedStyle(document.body).backgroundColor`, &s)
			return s
		}
		for scheme, want := range map[string]string{"light": "rgb(238, 240, 242)", "dark": "rgb(15, 19, 22)"} {
			tab.Scheme(t, scheme)
			fx.Eventually(t, 10*time.Second, func() bool { return bg() == want })
		}

		scrollY := func() int {
			var y int
			tab.FrameEval(t, "/"+slug+"/", `Math.round(window.scrollY)`, &y)
			return y
		}
		tab.FrameEval(t, "/"+slug+"/", `(window.scrollTo(0, 400), true)`, new(bool))
		fx.Eventually(t, 10*time.Second, func() bool { return scrollY() == 400 })
		loads := `document.querySelector('#frames .mockup-frame[data-mid="` + mid + `"]').dataset.loads`

		// the second pane's frame is the redraw: the other view's panes share the node, so wait for this slug's own
		var second struct{ Pane string }
		if r := op1.Op(t, "page", "mockup", other, "--json"); r.Exit != 0 {
			t.Fatalf("page mockup %s: exit %d: %s%s", other, r.Exit, r.Stdout, r.Stderr)
		} else {
			r.JSON(t, &second)
		}
		closeMockupAtEnd(t, tab, second.Pane)
		tab.WaitSel(t, `#frames .mockup-frame[data-mid="`+second.Pane+`"][data-loaded="1"]`)
		var n string
		tab.Eval(t, loads, &n)
		if n != "1" {
			t.Fatalf("the frame loaded %s times, want 1", n)
		}
		if y := scrollY(); y != 400 {
			t.Fatalf("scroll is %d after the page redrew, want 400", y)
		}
	})
}
