// Package auth holds the verb tests of internal/cli/auth (login, passkey, approve).
package auth

// verb: owner passkey
// owns: internal/cli/auth/passkey.go, internal/owner/device.go, internal/page/device.go

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// pageNode is a fourth node, off the mesh so the chief can run on it, that serves the page, which passkey add needs: the node is restarted to take the role.
func pageNode(t *testing.T, name string) *fx.Node {
	t.Helper()
	n := fx.Load(t).StartNode(t, name, fx.NoJoin())
	for _, args := range [][]string{{"node", "up", "--page"}, {"node", "restart"}} {
		r := n.Lifecycle(t, args...)
		if r.Exit != 0 {
			t.Fatalf("op %s: exit %d: %s%s", strings.Join(args, " "), r.Exit, r.Stdout, r.Stderr)
		}
	}
	// A restart ends the login in memory, so the fixture logs in again with the key it kept.
	c := exec.Command(fx.Bin("fixture"), "login", "--home", n.Home, "--key", filepath.Join(n.Home, ".optest", "passkey.json"))
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("login: %v: %s", err, out)
	}
	return n
}

func TestOwnerPasskeyOK(t *testing.T) {
	t.Parallel()
	n := pageNode(t, "pkadd")
	b, err := os.ReadFile(filepath.Join(n.Home, ".op", "page.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pg struct {
		Port int `json:"port"`
	}
	if err := json.Unmarshal(b, &pg); err != nil || pg.Port == 0 {
		t.Fatalf("page.json has no port: %v", err)
	}
	base := fmt.Sprintf("http://localhost:%d", pg.Port)
	r := n.Op(t, "owner", "passkey", "--base", base, "--json")
	if r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		URL       string `json:"url"`
		ExpiresAt string `json:"expires_at"`
	}
	r.JSON(t, &doc)
	if doc.URL == "" || doc.ExpiresAt == "" {
		t.Fatalf("missing fields: %+v", doc)
	}
	t.Run("chief", func(t *testing.T) {
		n.StartChief(t)
		p := n.AsSessionStart(t, "chief", "owner", "passkey", "--base", base, "--json")
		id := n.WaitAsk(t, "chief", "op owner passkey")
		if r := n.Op(t, "owner", "approve", id); r.Exit != 0 {
			t.Fatalf("owner approve %s: exit %d: %s%s", id, r.Exit, r.Stdout, r.Stderr)
		}
		if r := p.Wait(t); r.Exit != 0 {
			t.Fatalf("the chief's passkey add after the owner's yes: exit %d, want 0: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
}
