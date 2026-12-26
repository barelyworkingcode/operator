// Package release holds the verb tests of internal/cli/release.
package release

// verb: release add
// owns: internal/cli/release/, internal/release/

import (
	"bufio"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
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
	var d struct {
		Releases []row `json:"releases"`
	}
	n.MustOpJSON(t, &d, "release", "ls", "--json")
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

// cleanMainRepo makes a bare origin with one pushed commit on main and returns its clone and the stamp for that commit.
func cleanMainRepo(t *testing.T, dir, name string) (string, string) {
	t.Helper()
	noErr(t, os.MkdirAll(filepath.Join(dir, name), 0o755))
	origin, repo := filepath.Join(dir, name, "origin.git"), filepath.Join(dir, name, "repo")
	for _, a := range [][]string{{"init", "--bare", "-b", "main", origin}, {"clone", origin, repo}, {"-C", repo, "commit", "--allow-empty", "-m", "m1"}, {"-C", repo, "push", "origin", "main"}} {
		gitCmd(t, dir, a...)
	}
	return repo, "v0.1.0-1-g" + gitCmd(t, repo, "rev-parse", "main")
}

func writeReleaseFetch(t *testing.T, n *fx.Node, repo string) {
	t.Helper()
	noErr(t, os.WriteFile(filepath.Join(n.Home, ".op", "release-fetch.json"), []byte(fmt.Sprintf(`{"repo":%q}`, repo)), 0o600))
}

// signedBuild writes a minimal 64-bit Mach-O carrying an LC_CODE_SIGNATURE to a SuperBlob, plus the stamp bytes.
// A proper build carries a CMS blob and a non-adhoc CodeDirectory; an adhoc build carries only a CodeDirectory
// with CS_ADHOC set, as the Go linker signs darwin builds.
func signedBuild(t *testing.T, dir, name, ver string, adhoc bool) string {
	t.Helper()
	p := filepath.Join(dir, name, "op-"+foreign)
	noErr(t, os.MkdirAll(filepath.Dir(p), 0o755))
	var blob []byte
	putBE := func(v uint32) {
		var tmp [4]byte
		binary.BigEndian.PutUint32(tmp[:], v)
		blob = append(blob, tmp[:]...)
	}
	flags := uint32(0x20000)
	count := uint32(2)
	if adhoc {
		flags, count = 0x20002, 1
	}
	cdOff := 12 + 8*int(count)
	total := cdOff + 44
	if !adhoc {
		total += 24
	}
	putBE(0xfade0cc0) // SuperBlob
	putBE(uint32(total))
	putBE(count)
	putBE(0) // CodeDirectory
	putBE(uint32(cdOff))
	if !adhoc {
		putBE(0x10000) // CMS
		putBE(uint32(cdOff + 44))
	}
	putBE(0xfade0c02) // CodeDirectory
	putBE(44)
	putBE(0x20000) // version
	putBE(flags)
	putBE(44)                       // hashOffset
	putBE(44)                       // identOffset
	putBE(0)                        // nSpecialSlots
	putBE(0)                        // nCodeSlots
	putBE(0)                        // codeLimit
	blob = append(blob, 0, 0, 0, 0) // hashSize, hashType, platform, pageSize
	putBE(0)                        // spare2
	if !adhoc {
		putBE(0xfade0b01) // CMS
		putBE(24)
		blob = append(blob, 0x30, 0x10, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16)
	}
	var b []byte
	put := func(v uint32) {
		var tmp [4]byte
		binary.LittleEndian.PutUint32(tmp[:], v)
		b = append(b, tmp[:]...)
	}
	put(0xFEEDFACF)        // MH_MAGIC_64
	put(0x0100000C)        // CPU_TYPE_ARM64
	put(0)                 // CPU subtype
	put(2)                 // MH_EXECUTE
	put(1)                 // ncmds
	put(16)                // sizeofcmds
	put(0)                 // flags
	put(0)                 // reserved
	put(0x1D)              // LC_CODE_SIGNATURE
	put(16)                // cmdsize
	put(48)                // dataoff
	put(uint32(len(blob))) // datasize
	b = append(b, blob...)
	b = append(b, []byte("\nopstamp["+ver+"]\n")...)
	noErr(t, os.WriteFile(p, b, 0o755))
	return p
}

// signRelease makes the folder of file an intact release: the other builds, build-id.txt, SHA256SUMS and its
// signature by key. It returns file.
func signRelease(t *testing.T, file string, key *rsa.PrivateKey) string {
	t.Helper()
	dir := filepath.Dir(file)
	var sums []byte
	for _, name := range []string{"op-darwin-arm64", "op-linux-amd64", "op-linux-arm64", "op-windows-amd64.exe", "op-windows-arm64.exe", "build-id.txt"} {
		p := filepath.Join(dir, name)
		if p != file {
			noErr(t, os.WriteFile(p, []byte(name), 0o755))
		}
		b, err := os.ReadFile(p)
		noErr(t, err)
		sums = fmt.Appendf(sums, "%x  %s\n", sha256.Sum256(b), name)
	}
	noErr(t, os.WriteFile(filepath.Join(dir, "SHA256SUMS"), sums, 0o644))
	sum := sha256.Sum256(sums)
	sig, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, sum[:])
	noErr(t, err)
	noErr(t, os.WriteFile(filepath.Join(dir, "SHA256SUMS.sig"), sig, 0o644))
	return file
}

// TestReleaseAddOK: the owner adds a build and a second one for the same platform replaces it; the chief's add
// waits for the owner's Allow.
func TestReleaseAddOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "opr", fx.NoJoin(), fx.Env("OP_CONTAINER", ""))
	dir := t.TempDir()
	var prev, repo string
	// The fixture op trusts the public half of this key for releases.
	der, err := os.ReadFile(fx.Bin("release-signer.key"))
	noErr(t, err)
	key, err := x509.ParsePKCS1PrivateKey(der)
	noErr(t, err)

	t.Run("owner", func(t *testing.T) {
		r := n.MustOp(t, "release", "add", build(t, dir, "a"))
		if len(r.Stdout) < len(foreign) || r.Stdout[:len(foreign)] != foreign {
			t.Fatalf("release add: %s%s", r.Stdout, r.Stderr)
		}
		rows := list(t, n)
		if len(rows) != 1 {
			t.Fatalf("release ls after the first add: %+v", rows)
		}
		old := rows[0].SHA256
		n.MustOp(t, "release", "add", build(t, dir, "b"))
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
		n.MustOp(t, "owner", "approve", id)
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("chief release add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		if rows := list(t, n); len(rows) != 1 || rows[0].SHA256 == prev {
			t.Fatalf("release ls after the chief's add: %+v, want one row with the chief's build", rows)
		}
	})

	t.Run("chief_clean_main", func(t *testing.T) {
		repo, ver := cleanMainRepo(t, dir, "clean-main")
		writeReleaseFetch(t, n, repo)
		before := list(t, n)
		if r := n.AsSessionStart(t, "chief", "release", "add", signRelease(t, signedBuild(t, dir, "clean-main", ver, false), key)).Wait(t); r.Exit != 0 {
			t.Fatalf("chief clean-main release add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		if asks, used := grantStatus(t, n); asks != 0 || used != -1 {
			t.Fatalf("chief clean-main release add: asks=%d used=%d, want 0 and no grant", asks, used)
		}
		if rows := list(t, n); len(rows) != 1 || len(before) != 1 || rows[0].SHA256 == before[0].SHA256 {
			t.Fatalf("release ls after clean-main add: %+v, want one new row", rows)
		}
	})

	t.Run("adhoc_signed_asks", func(t *testing.T) {
		repo, ver := cleanMainRepo(t, dir, "adhoc")
		writeReleaseFetch(t, n, repo)
		before := list(t, n)
		expectAsk(t, n, "op release add op-"+foreign, "release", "add", signRelease(t, signedBuild(t, dir, "adhoc", ver, true), key))
		if rows := list(t, n); len(rows) != 1 || len(before) != 1 || rows[0].SHA256 != before[0].SHA256 {
			t.Fatalf("release ls after adhoc add: %+v, want the previous row unchanged", rows)
		}
	})

	t.Run("bad_signature_asks", func(t *testing.T) {
		repo, ver := cleanMainRepo(t, dir, "bad-sig")
		writeReleaseFetch(t, n, repo)
		other, err := rsa.GenerateKey(rand.Reader, 2048)
		noErr(t, err)
		double := func(p string) {
			b, err := os.ReadFile(p)
			noErr(t, err)
			noErr(t, os.WriteFile(p, append(b, b...), 0o644))
		}
		for name, spoil := range map[string]func(file string){
			"missing signature":    func(f string) { noErr(t, os.Remove(filepath.Join(filepath.Dir(f), "SHA256SUMS.sig"))) },
			"altered SHA256SUMS":   func(f string) { double(filepath.Join(filepath.Dir(f), "SHA256SUMS")) },
			"another key":          func(f string) { signRelease(t, f, other) },
			"altered build-id.txt": func(f string) { double(filepath.Join(filepath.Dir(f), "build-id.txt")) },
		} {
			t.Log(name)
			file := signRelease(t, signedBuild(t, dir, "bad-sig", ver, false), key)
			spoil(file)
			expectAsk(t, n, "op release add op-"+foreign, "release", "add", file)
		}
	})

	t.Run("worker_refused", func(t *testing.T) {
		repo, ver := cleanMainRepo(t, dir, "worker")
		writeReleaseFetch(t, n, repo)
		w := n.Session(t)
		if r := n.AsClaim(t, w, "release", "add", signedBuild(t, dir, "worker", ver, false)); r.Exit != 13 {
			t.Fatalf("worker release add: exit %d, want 13", r.Exit)
		}
		if asks, _ := grantStatus(t, n); asks != 0 {
			t.Fatalf("worker release add: asks=%d, want 0", asks)
		}
	})

	t.Run("branch_refused", func(t *testing.T) {
		repo, _ := cleanMainRepo(t, dir, "branch")
		writeReleaseFetch(t, n, repo)
		gitCmd(t, repo, "commit", "--allow-empty", "-m", "m2")
		ver := "v0.1.0-2-g" + gitCmd(t, repo, "rev-parse", "HEAD")
		before := list(t, n)
		expectAsk(t, n, "op release add op-"+foreign, "release", "add", signRelease(t, signedBuild(t, dir, "branch", ver, false), key))
		if rows := list(t, n); len(rows) != 1 || len(before) != 1 || rows[0].SHA256 != before[0].SHA256 {
			t.Fatalf("release ls after branch add: %+v, want the previous row unchanged", rows)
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
		n.MustOpStdin(t, "tok", "secret", "add", "pushover-token")
		n.MustOpStdin(t, "usr", "secret", "add", "pushover-user")
		noErr(t, os.WriteFile(filepath.Join(n.Home, ".op", "notify.json"), []byte(fmt.Sprintf(`{"kind":"pushover","quiet":"0s","pushover_url":%q}`, srv.URL)), 0o600))
		n.MustOp(t, "node", "up", "--notify")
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
		add := func(ver string) {
			if r := n.AsSessionStart(t, "chief", "release", "add", writeBin(ver)).Wait(t); r.Exit != 0 {
				t.Fatalf("chief release add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
		}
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
		n.MustOpJSON(t, &jobs, "node", "jobs", "ls", "--json")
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
		n.MustOp(t, "owner", "approve", "--release-grant", "--no")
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
	n.MustOpJSON(t, &doc, "owner", "approve", "--json")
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
