package smoke

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type fixture struct {
	Nodes []struct {
		Name       string `json:"name"`
		Home       string `json:"home"`
		Credential string `json:"credential"`
	} `json:"nodes"`
	Chief string `json:"chief"`
}

func opAt(t *testing.T, home, cred string, args ...string) string {
	t.Helper()
	c := exec.Command("op", args...)
	c.Env = append(os.Environ(), "HOME="+home, "OP_CREDENTIAL="+cred, "OP_SESSION=")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("op %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func TestFixture(t *testing.T) {
	path := os.Getenv("OPTEST_FIXTURE")
	if path == "" {
		t.Fatal("OPTEST_FIXTURE is not set: run through optest run")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Nodes) != 3 {
		t.Fatalf("want 3 nodes, got %d", len(f.Nodes))
	}
	for _, n := range f.Nodes {
		cred, err := os.ReadFile(n.Credential)
		if err != nil {
			t.Fatal(err)
		}
		opAt(t, n.Home, strings.TrimSpace(string(cred)), "whoami")
	}
	n := f.Nodes[0]
	cred, _ := os.ReadFile(n.Credential)
	if out := opAt(t, n.Home, strings.TrimSpace(string(cred)), "ps", "--json"); !strings.Contains(out, `"chief"`) {
		t.Fatalf("op1 ps has no chief: %s", out)
	}
}

// TestFixturePage: op1 serves the page when the run selected page tests, and PageURL says so when it did not.
func TestFixturePage(t *testing.T) {
	n := fx.Load(t).Node(0)
	u, err := n.PageURLErr(t)
	if err != nil {
		if !strings.Contains(err.Error(), "op1 does not serve the page: the run did not select page tests") {
			t.Fatalf("PageURL error %q", err)
		}
		return
	}
	pu, perr := url.Parse(u)
	if perr != nil || pu.Scheme != "http" || pu.Hostname() != "127.0.0.1" || pu.Port() == "" {
		t.Fatalf("PageURL %q is not http://127.0.0.1:<port>/...", u)
	}
	jar, _ := cookiejar.New(nil)
	c := http.Client{Timeout: 10 * time.Second, Jar: jar}
	get := func(target string) int {
		resp, err := c.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := get(u); code != 200 {
		t.Fatalf("GET with the key: status %d, want 200", code)
	}
	if code := get(pu.Scheme + "://" + pu.Host + "/"); code != 200 {
		t.Fatalf("GET / with the cookie and no key: status %d, want 200", code)
	}
}
