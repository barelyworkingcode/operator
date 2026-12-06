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

const appID = "0123456789abcdef"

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
	var res struct {
		Apps []struct {
			ID     string `json:"id"`
			NodeID string `json:"node_id"`
		} `json:"apps"`
	}
	n.MustOp(t, "page", "apps", "--json").JSON(t, &res)
	if len(res.Apps) != 1 || res.Apps[0].ID != appID || res.Apps[0].NodeID != "nSEED" {
		t.Fatalf("apps = %+v", res.Apps)
	}
}
