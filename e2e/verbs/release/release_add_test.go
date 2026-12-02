// Package release holds the verb tests of internal/cli/release.
package release

// verb: release add
// owns: internal/cli/release/, internal/release/

import (
	"bufio"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/fx/passkey"
)

// foreign is a platform that is not the fixture's own: a store node swaps to a build for its own platform, so the
// tests here never add one.
const foreign = "darwin-arm64"

type row struct {
	Platform string `json:"platform"`
	Version  string `json:"version"`
	SHA256   string `json:"sha256"`
}

func list(t *testing.T, n *fx.Node) []row {
	t.Helper()
	r := n.Op(t, "release", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("release ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d struct {
		Releases []row `json:"releases"`
	}
	r.JSON(t, &d)
	return d.Releases
}

// build writes a copy of the fixture's op, plus the tag bytes, named for the foreign platform in a folder of its own.
func build(t *testing.T, dir, tag string) string {
	t.Helper()
	b, err := os.ReadFile(fx.Bin("op"))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, tag, "op-"+foreign)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(b, []byte("\n"+tag)...), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestReleaseAddOK: the owner adds a build and a second one for the same platform replaces it; the chief's add
// waits for the owner's Allow.
func TestReleaseAddOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "opr", fx.NoJoin(), fx.Env("OP_CONTAINER", ""))
	dir := t.TempDir()
	var prev, repo string

	t.Run("owner", func(t *testing.T) {
		r := n.Op(t, "release", "add", build(t, dir, "a"))
		if r.Exit != 0 || len(r.Stdout) < len(foreign) || r.Stdout[:len(foreign)] != foreign {
			t.Fatalf("release add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		rows := list(t, n)
		if len(rows) != 1 {
			t.Fatalf("release ls after the first add: %+v", rows)
		}
		old := rows[0].SHA256
		if r := n.Op(t, "release", "add", build(t, dir, "b")); r.Exit != 0 {
			t.Fatalf("second release add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		rows = list(t, n)
		if len(rows) != 1 || rows[0].SHA256 == old {
			t.Fatalf("release ls after the second add: %+v, want one row with the second build's sha", rows)
		}
		prev = rows[0].SHA256
	})

	t.Run("chief", func(t *testing.T) {
		n.StartChief(t)
		file := build(t, dir, "c")
		p := n.AsSessionStart(t, "chief", "release", "add", file)
		id := n.WaitAsk(t, "chief", "op release add op-"+foreign)
		if r := n.Op(t, "owner", "approve", id); r.Exit != 0 {
			t.Fatalf("owner approve %s: exit %d: %s%s", id, r.Exit, r.Stdout, r.Stderr)
		}
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("chief release add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		if rows := list(t, n); len(rows) != 1 || rows[0].SHA256 == prev {
			t.Fatalf("release ls after the chief's add: %+v, want one row with the chief's build", rows)
		}
	})

	t.Run("standing_grant", func(t *testing.T) {
		var pushes atomic.Int64
		var failPush atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _ = r.ParseForm(); r.FormValue("priority") == "0" {
				if failPush.Swap(false) {
					http.Error(w, "down", 500)
					return
				}
				pushes.Add(1)
			}
			_, _ = w.Write([]byte(`{"status":1}`))
		}))
		defer srv.Close()
		must := func(r fx.Result) {
			if r.Exit != 0 {
				t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
		}
		must(n.OpStdin(t, "tok", "secret", "add", "pushover-token"))
		must(n.OpStdin(t, "usr", "secret", "add", "pushover-user"))
		noErr(t, os.WriteFile(filepath.Join(n.Home, ".op", "notify.json"), []byte(fmt.Sprintf(`{"kind":"pushover","quiet":"0s","pushover_url":%q}`, srv.URL)), 0o600))
		must(n.Op(t, "node", "up", "--notify"))
		w := n.Session(t)
		origin, r := filepath.Join(dir, "origin.git"), filepath.Join(dir, "repo")
		repo = r
		for _, a := range [][]string{{"init", "--bare", "-b", "main", origin}, {"clone", origin, repo}, {"-C", repo, "commit", "--allow-empty", "-m", "m1"}, {"-C", repo, "push", "origin", "main"}} {
			gitCmd(t, dir, a...)
		}
		vMain := "v0.1.0-1-g" + gitCmd(t, repo, "rev-parse", "main")
		gp := n.AsSessionStart(t, "chief", "owner", "approve", "--release-grant", "--repo", repo, "--no-browser")
		gid := n.WaitAsk(t, "chief", "op owner approve --release-grant")
		if r := n.AsClaim(t, "chief", "owner", "approve", gid); r.Exit != 13 {
			t.Fatalf("chief approve %s: exit %d, want 13", gid, r.Exit)
		}
		if r := n.Op(t, "owner", "approve", gid, "--no"); r.Exit != 0 || gp.Wait(t).Exit != 13 {
			t.Fatalf("withdraw grant ask %s: exit %d", gid, r.Exit)
		}
		if asks, used := grantStatus(t, n); asks != 0 || used != -1 {
			t.Fatalf("after withdrawn grant ask: asks=%d used=%d, want 0 and no grant", asks, used)
		}
		for _, a := range [][]string{{w, "--repo", repo, "--no-browser"}, {"chief", "--no"}} {
			if r := n.AsClaim(t, a[0], append([]string{"owner", "approve", "--release-grant"}, a[1:]...)...); r.Exit != 13 {
				t.Fatalf("%v: exit %d, want 13", a, r.Exit)
			}
		}
		bin := filepath.Join(dir, "op-"+foreign)
		writeBin := func(ver string) string {
			noErr(t, os.WriteFile(bin, []byte("opstamp["+ver+"]\n"), 0o755))
			return bin
		}
		add := func(ver string) { must(n.AsSessionStart(t, "chief", "release", "add", writeBin(ver)).Wait(t)) }
		ask := func(ver string) { expectAsk(t, n, "op release add op-"+foreign, "release", "add", writeBin(ver)) }
		want := func(used int, push int64) {
			if asks, got := grantStatus(t, n); asks != 0 || got != used || pushes.Load() != push {
				t.Fatalf("asks=%d used=%d (want %d) pushes=%d (want %d)", asks, got, used, pushes.Load(), push)
			}
		}
		signGrant(t, n, repo, 2)
		failPush.Store(true)
		ask(vMain)
		want(0, 0)
		add(vMain)
		want(1, 1)
		pusher := filepath.Join(dir, "p")
		for _, a := range [][]string{{"clone", origin, pusher}, {"-C", pusher, "commit", "--allow-empty", "-m", "m2"}, {"-C", pusher, "push", "origin", "main"}} {
			gitCmd(t, dir, a...)
		}
		vNew := "v0.1.0-2-g" + gitCmd(t, pusher, "rev-parse", "HEAD")
		ask(vNew)
		want(1, 1)
		noErr(t, os.WriteFile(filepath.Join(n.Home, ".op", "release-fetch.json"), []byte(fmt.Sprintf(`{"repo":%q}`, repo)), 0o600))
		var jobs struct{ Jobs []struct{ Name string } }
		jr := n.Op(t, "node", "jobs", "ls", "--json")
		must(jr)
		jr.JSON(t, &jobs)
		for _, j := range jobs.Jobs {
			if j.Name == "release-fetch" {
				t.Fatalf("release-fetch job still listed: %+v", jobs.Jobs)
			}
		}
		add(vNew)
		want(2, 2)
		expectAsk(t, n, "op secret rm", "secret", "rm", "pushover-user", "--yes")
		ask(vMain + "-dirty")
		want(2, 2)
		for range 4 {
			add(vMain)
		}
		ask(vMain)
		signGrant(t, n, repo, 3)
		must(n.Op(t, "owner", "approve", "--release-grant", "--no"))
		ask(vMain)
	})
	t.Run("standing_grant_expired", func(t *testing.T) {
		nx := fx.Load(t).StartNode(t, "oprgx", fx.NoJoin(), fx.Env("OP_RELEASE_GRANT_TTL", "500ms"))
		nx.StartChief(t)
		signGrant(t, nx, repo, 2)
		fx.Eventually(t, 10*time.Second, func() bool { _, used := grantStatus(t, nx); return used < 0 })
		expectAsk(t, nx, "op release add op-"+foreign, "release", "add", filepath.Join(dir, "op-"+foreign))
	})
}

func gitCmd(t *testing.T, dir string, args ...string) string {
	c := exec.Command("git", append([]string{"-C", dir}, args...)...)
	c.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_AUTHOR_NAME=op", "GIT_AUTHOR_EMAIL=op@example.com", "GIT_COMMITTER_NAME=op", "GIT_COMMITTER_EMAIL=op@example.com"}
	out, err := c.CombinedOutput()
	noErr(t, err)
	return strings.TrimSpace(string(out))
}

func noErr(t *testing.T, err error) {
	if err != nil {
		t.Fatal(err)
	}
}

func grantStatus(t *testing.T, n *fx.Node) (int, int) {
	var doc struct {
		Asks         []any
		ReleaseGrant *struct{ Used int } `json:"release_grant"`
	}
	n.Op(t, "owner", "approve", "--json").JSON(t, &doc)
	if doc.ReleaseGrant == nil {
		return len(doc.Asks), -1
	}
	return len(doc.Asks), doc.ReleaseGrant.Used
}

func expectAsk(t *testing.T, n *fx.Node, prefix string, args ...string) {
	p := n.AsSessionStart(t, "chief", args...)
	id := n.WaitAsk(t, "chief", prefix)
	if r := n.Op(t, "owner", "approve", id, "--no"); r.Exit != 0 || p.Wait(t).Exit != 13 {
		t.Fatalf("withdraw %s (%v): exit %d: %s%s", id, args, r.Exit, r.Stdout, r.Stderr)
	}
}

func signGrant(t *testing.T, n *fx.Node, repo string, ctr uint32) {
	var st struct {
		Key    []byte
		CredID string `json:"credential_id"`
	}
	b, _ := os.ReadFile(filepath.Join(n.Home, ".optest", "passkey.json"))
	noErr(t, json.Unmarshal(b, &st))
	key, err := x509.ParseECPrivateKey(st.Key)
	noErr(t, err)
	c := exec.Command(fx.Bin("op"), "owner", "approve", "--release-grant", "--repo", repo, "--no-browser")
	c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL=", "OP_SESSION=")
	pr, _ := c.StdoutPipe()
	noErr(t, c.Start())
	t.Cleanup(func() { _ = c.Process.Kill() })
	for sc := bufio.NewScanner(pr); sc.Scan(); {
		if u, ok := strings.CutPrefix(sc.Text(), "url: "); ok {
			noErr(t, passkey.Login(u, key, st.CredID, ctr))
			noErr(t, c.Wait())
			return
		}
	}
	t.Fatal("owner approve --release-grant printed no url")
}
