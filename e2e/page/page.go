// Package page is the library of the page tests: one WebKit per test binary, two views, a fresh context per test. It imports
// only the standard library and e2e/fx. Page tests live in packages under e2e/page/ and never start a browser themselves.
package page

import (
	"fmt"
	"os"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

const hostRefusal = "page tests run in the box: go run ./e2e/cmd/optest run --pkg ./e2e/page/<pkg>"

// Option changes how Main starts the browser.
type Option int

// Chromium launches Chromium instead of WebKit, for a virtual authenticator. Only e2e/page/serial/passkey may use it (lint).
const Chromium Option = 1

// Main is the TestMain of a page package: it needs the box's browser, starts the one driver and stops it.
func Main(m *testing.M, opts ...Option) {
	engine := "webkit"
	for _, o := range opts {
		if o == Chromium {
			engine = "chromium"
		}
	}
	core := os.Getenv("OPTEST_BROWSER")
	if core == "" {
		fmt.Fprintln(os.Stderr, hostRefusal)
		os.Exit(1)
	}
	d, err := startDriver(core, engine)
	if err != nil {
		fmt.Fprintln(os.Stderr, "page: browser driver:", err)
		os.Exit(1)
	}
	drv = d
	code := m.Run()
	d.stop()
	os.Exit(code)
}

// Views runs body as the subtests phone and tablet, in parallel.
func Views(t *testing.T, body func(t *testing.T, v *View)) {
	t.Helper()
	for _, v := range views {
		v := v
		t.Run(v.Name, func(t *testing.T) {
			t.Parallel()
			body(t, &v)
		})
	}
}

// AllViews are the two views, for a test that shares node-wide state and runs them one after the other.
func AllViews() []View { return append([]View(nil), views...) }

// Open is a fresh browser context at this view with op1's page loaded and ready (#ws present). The context closes when the test ends.
func (v *View) Open(t *testing.T) *Tab { t.Helper(); return v.open(t, false) }

// OpenClocked is Open with the browser clock installed before the page's scripts run, so Tab.Clock can move time.
func (v *View) OpenClocked(t *testing.T) *Tab { t.Helper(); return v.open(t, true) }

// OpenURL is a fresh context at this view that loads url, a page of its own that has no #ws (a device link).
func (v *View) OpenURL(t *testing.T, url string) *Tab {
	t.Helper()
	tab := v.newTab(t, false)
	tab.cmd(t, map[string]any{"cmd": "open", "url": url})
	return tab
}

// OpenURLClocked is OpenURL with the browser clock installed, so Tab.Clock can move time on a tab that starts on a device link.
func (v *View) OpenURLClocked(t *testing.T, url string) *Tab {
	t.Helper()
	tab := v.newTab(t, true)
	tab.cmd(t, map[string]any{"cmd": "open", "url": url})
	return tab
}

func (v *View) open(t *testing.T, clock bool) *Tab {
	t.Helper()
	url := fx.Load(t).Node(0).PageURL(t)
	tab := v.newTab(t, clock)
	tab.cmd(t, map[string]any{"cmd": "open", "url": url})
	tab.WaitSel(t, "#ws")
	return tab
}

func (v *View) newTab(t *testing.T, clock bool) *Tab {
	t.Helper()
	r, err := drv.do(map[string]any{"cmd": "ctx", "test": t.Name(), "view": map[string]any{
		"width": v.Width, "height": v.Height, "scale": v.Scale, "touch": v.Touch,
	}, "clock": clock})
	if err != nil || !r.OK {
		t.Fatalf("browser context: %v %s", err, r.Error)
	}
	tab := &Tab{id: r.Tab, view: v}
	t.Cleanup(func() { drv.do(map[string]any{"cmd": "close", "tab": tab.id}) })
	return tab
}

// LocalHost returns the name of n's local host from `op node ls --json`.
func LocalHost(t testing.TB, n *fx.Node) string {
	t.Helper()
	var d struct {
		Hosts []struct{ Name, Kind string } `json:"hosts"`
	}
	n.MustOpJSON(t, &d, "node", "ls", "--json")
	for _, h := range d.Hosts {
		if h.Kind == "local" {
			return h.Name
		}
	}
	t.Fatalf("op node ls lists no local host: %+v", d.Hosts)
	return ""
}

// OpenPane opens a fresh tab on op1's page with node/name restored as the open pane, zooms into it
// on the phone, waits until its state mark renders, and returns the tab and pane CSS selector.
func (v *View) OpenPane(t *testing.T, node *fx.Node, name string) (*Tab, string) {
	t.Helper()
	return v.OpenPaneWith(t, node, name, v.Open)
}

// OpenPaneWith is OpenPane using open to create the tab (for example, v.OpenClocked).
func (v *View) OpenPaneWith(t *testing.T, node *fx.Node, name string, open func(*testing.T) *Tab) (*Tab, string) {
	t.Helper()
	id := LocalHost(t, node) + "/" + name
	tab := open(t)
	return tab, tab.OpenPane(t, id)
}
