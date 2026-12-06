// Package page holds the verb tests of internal/cli/page and internal/page.
package page

// verb: page link
// owns: internal/cli/page/, internal/page/

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// pageNode is a fourth node, off the mesh so it can run the chief, that serves the page; page focus needs a chief.
func pageNode(t *testing.T) *fx.Node {
	t.Helper()
	n := fx.Load(t).StartNode(t, "page", fx.NoJoin())
	n.MustOp(t, "node", "up", "--page")
	return n
}

func startChief(t *testing.T, n *fx.Node) {
	t.Helper()
	dir := filepath.Join(n.Home, "chief")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	n.MustOp(t, "chief", "set", "--tool", "claude", "--dir", dir)
	n.MustOp(t, "start", "chief")
	t.Cleanup(func() { n.Op(t, "kill", "chief") })
	n.WaitState(t, "chief", "idle")
}

func TestPageLinkOK(t *testing.T) {
	t.Parallel()
	n := pageNode(t)
	var res struct {
		URL string `json:"url"`
	}
	n.MustOpJSON(t, &res, "page", "link", "--json")
	u, err := url.Parse(res.URL)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		t.Fatalf("url %q is not http://127.0.0.1:<port>/...", res.URL)
	}
	// The key is exchanged for a cookie and a redirect, so the client keeps cookies.
	jar, _ := cookiejar.New(nil)
	c := http.Client{Timeout: 10 * time.Second, Jar: jar}
	resp, err := c.Get(res.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET %s: status %d, want 200", res.URL, resp.StatusCode)
	}
	// --open: the box has no browser, so op prints the link and says no opener was found.
	o := n.MustOp(t, "page", "link", "--open")
	if !strings.Contains(o.Stdout, "http://127.0.0.1:") {
		t.Fatalf("page link --open: no page URL printed: %s%s", o.Stdout, o.Stderr)
	}
}
