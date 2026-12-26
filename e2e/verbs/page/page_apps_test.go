package page

// verb: page apps
// owns: internal/cli/page/, internal/page/

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

const (
	appID  = "0123456789abcdef"
	tok    = "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"
	pushID = "fedcba9876543210"
)

// seedApp writes one paired-app record where the node reads it.
func seedApp(t *testing.T, n *fx.Node) {
	t.Helper()
	dir := filepath.Join(n.Home, ".op", "authz")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := `{"devices":[{"id":"` + appID + `","label":"iphone","device":"human-iphone","node_id":"nSEED","created_at":"2026-12-05T10:00:00Z","key_hash":"x"}]}`
	if err := os.WriteFile(filepath.Join(dir, "app-devices.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
}

// seedPush writes one push registration where the node reads it.
func seedPush(t *testing.T, n *fx.Node) {
	t.Helper()
	rec := `{"push":[{"id":"` + pushID + `","label":"iphone","device":"human-iphone","node_id":"nSEED","env":"sandbox","token":"` + tok + `","created_at":"2026-12-05T10:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(n.Home, ".op", "authz", "app-push.json"), []byte(rec), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPageAppsOK(t *testing.T) {
	t.Parallel()
	n := pageNode(t)
	startChief(t, n)
	if out := n.MustOp(t, "page", "apps").Stdout; !strings.Contains(out, "no paired apps") {
		t.Fatalf("op page apps = %q, want no paired apps", out)
	}
	seedApp(t, n)
	want := appID + "  iphone  human-iphone  created 2026-12-05"
	if out := n.MustOp(t, "page", "apps").Stdout; !strings.Contains(out, want) {
		t.Fatalf("op page apps = %q, want %q", out, want)
	}
	seedPush(t, n)
	wantPush := pushID + "  iphone  human-iphone  push sandbox  registered 2026-12-05"
	if out := n.MustOp(t, "page", "apps").Stdout; !strings.Contains(out, wantPush) || strings.Contains(out, tok) {
		t.Fatalf("op page apps = %q, want %q and no token", out, wantPush)
	}
	var res struct {
		Apps []struct {
			ID     string `json:"id"`
			NodeID string `json:"node_id"`
		} `json:"apps"`
		Push []struct {
			ID  string `json:"id"`
			Env string `json:"env"`
		} `json:"push"`
	}
	n.MustOp(t, "page", "apps", "--json").JSON(t, &res)
	if len(res.Apps) != 1 || res.Apps[0].ID != appID || res.Apps[0].NodeID != "nSEED" {
		t.Fatalf("apps = %+v", res.Apps)
	}
	if len(res.Push) != 1 || res.Push[0].ID != pushID || res.Push[0].Env != "sandbox" {
		t.Fatalf("push = %+v", res.Push)
	}
	if out := n.MustOp(t, "page", "apps", "rm", pushID).Stdout; !strings.Contains(out, "removed "+pushID) {
		t.Fatalf("op page apps rm <push id> = %q", out)
	}
	n.MustOp(t, "page", "apps", "--json").JSON(t, &res)
	if len(res.Push) != 0 {
		t.Fatalf("push after rm = %+v", res.Push)
	}
}
