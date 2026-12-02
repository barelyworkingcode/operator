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
	if r := n.Op(t, "node", "up", "--page"); r.Exit != 0 {
		t.Fatalf("node up --page: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	return n
}

func startChief(t *testing.T, n *fx.Node) {
	t.Helper()
	dir := filepath.Join(n.Home, "chief")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if r := n.Op(t, "chief", "set", "--tool", "claude", "--dir", dir); r.Exit != 0 {
		t.Fatalf("chief set: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.Op(t, "start", "chief"); r.Exit != 0 {
		t.Fatalf("start chief: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "kill", "chief") })
	n.WaitState(t, "chief", "idle")
}

func TestPageLinkOK(t *testing.T) {
	t.Parallel()
	n := pageNode(t)
	r := n.Op(t, "page", "link", "--json")
	if r.Exit != 0 {
		t.Fatalf("page link: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var res struct {
		URL string `json:"url"`
	}
	r.JSON(t, &res)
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
	o := n.Op(t, "page", "link", "--open")
	if o.Exit != 0 || !strings.Contains(o.Stdout, "http://127.0.0.1:") {
		t.Fatalf("page link --open: exit %d, no page URL printed: %s%s", o.Exit, o.Stdout, o.Stderr)
	}
}
