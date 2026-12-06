package auth

// verb: owner login
// owns: internal/cli/auth/login.go, internal/owner/login.go, internal/owner/loginweb.go, internal/owner/webauthn.go

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/fx/passkey"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func flowURL(outs ...*lockedBuf) string {
	for _, o := range outs {
		for _, l := range strings.Split(o.String(), "\n") {
			if strings.HasPrefix(l, "url: ") {
				return strings.TrimPrefix(l, "url: ")
			}
		}
	}
	return ""
}

// flow runs `op owner login --no-browser flags...` on the node as no one, lets ceremony act on the url the
// command prints, and returns its exit and stdout. Stdout may hold a token: callers never print it.
func flow(t *testing.T, n *fx.Node, ceremony func(url string) error, flags ...string) (int, string) {
	t.Helper()
	c := exec.Command(fx.Bin("op"), append([]string{"owner", "login", "--no-browser"}, flags...)...)
	c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL=", "OP_SESSION=")
	var out, errb lockedBuf
	c.Stdout, c.Stderr = &out, &errb
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Process.Kill() })
	var url string
	fx.Eventually(t, 30*time.Second, func() bool { url = flowURL(&out, &errb); return url != "" })
	if err := ceremony(url); err != nil {
		t.Fatalf("ceremony: %v", err)
	}
	exit := 0
	if err := c.Wait(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		exit = ee.ExitCode()
	}
	return exit, out.String()
}

// bareNode is a fourth node, joined to no chief, that holds no passkey: StartNode enrols one, so its file is removed (the node reads it at each call).
func bareNode(t *testing.T, name string) *fx.Node {
	t.Helper()
	n := fx.Load(t).StartNode(t, name, fx.NoJoin())
	if err := os.Remove(filepath.Join(n.Home, ".op", "authz", "passkeys.json")); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestOwnerLoginOK(t *testing.T) {
	t.Parallel()
	n := bareNode(t, "login")
	key, id, err := passkey.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	enrol := func(url string) error { return passkey.Enroll(url, key, id) }
	if exit, out := flow(t, n, enrol, "--enroll"); exit != 0 || !strings.Contains(out, "passkey enrolled") {
		t.Fatalf("enroll: exit %d", exit)
	}
	counter := uint32(0)
	login := func(url string) error { counter++; return passkey.Login(url, key, id, counter) }
	if exit, out := flow(t, n, login); exit != 0 || !strings.Contains(out, "Logged in until") {
		t.Fatalf("login: exit %d", exit)
	}
	exit, tok := flow(t, n, login, "--print-token")
	if exit != 0 || strings.TrimSpace(tok) == "" {
		t.Fatalf("login --print-token: exit %d", exit)
	}
	cred := filepath.Join(t.TempDir(), "credential")
	if err := os.WriteFile(cred, []byte(strings.TrimSpace(tok)), 0o600); err != nil {
		t.Fatal(err)
	}
	held := *n
	held.Credential = cred
	var st struct {
		LoggedIn bool `json:"logged_in"`
	}
	held.MustOpJSON(t, &st, "owner", "status", "--json")
	if !st.LoggedIn {
		t.Fatal("status: logged_in is false after a login")
	}

	t.Run("worker", func(t *testing.T) {
		w := n.Session(t)
		if r := n.AsClaim(t, w, "owner", "login", "--no-browser"); r.Exit != 1 || strings.Contains(r.Stdout+r.Stderr, "http://localhost") || !strings.Contains(r.Stderr, "op node up --page --tls") {
			t.Fatalf("worker login without tailnet TLS: exit %d, out=%q err=%q", r.Exit, r.Stdout, r.Stderr)
		}
		r := n.AsClaim(t, w, "owner", "status", "--json")
		st.LoggedIn = true
		r.JSON(t, &st)
		if r.Exit != 0 || st.LoggedIn {
			t.Fatalf("worker owner status: exit %d logged_in=%v", r.Exit, st.LoggedIn)
		}
	})

	// A node pinned to the chief runs no passkey ceremony and asks no login, whatever passkeys.json it still holds.
	t.Run("pinned", func(t *testing.T) {
		f := fx.Load(t)
		p := f.StartNode(t, "pinned")
		fx.Eventually(t, 30*time.Second, func() bool { // pinned once the first pull lands
			var d struct {
				Chief struct {
					SyncedAt time.Time `json:"synced_at"`
				}
			}
			return json.Unmarshal([]byte(p.OpNoLogin(t, "node", "top", "--json").Stdout), &d) == nil && !d.Chief.SyncedAt.IsZero()
		})
		stale := `{"passkeys":[{"id":"x","rp_id":"localhost","public_key":"x"}]}`
		if err := os.WriteFile(filepath.Join(p.Home, ".op", "authz", "passkeys.json"), []byte(stale), 0o600); err != nil {
			t.Fatal(err)
		}
		if r := p.OpNoLogin(t, "owner", "login", "--no-browser"); r.Exit != 13 || !strings.Contains(r.Stderr, f.Node(0).Name) || strings.Contains(r.Stdout, "url:") {
			t.Fatalf("owner login on a pinned node: exit %d, out=%q err=%q", r.Exit, r.Stdout, r.Stderr)
		}
		if r := p.OpNoLogin(t, "node", "leave"); r.Exit != 0 {
			t.Fatalf("node leave with no login on a pinned node: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
}
