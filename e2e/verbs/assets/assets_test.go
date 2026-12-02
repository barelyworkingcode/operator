// Package assets holds the verb tests of internal/cli/assets (assets).
package assets

// verb: assets
// owns: internal/cli/assets/, internal/session/asset.go, internal/session/assetfile.go, internal/session/asset_open_unix.go, internal/session/image.go

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// session runs a turn whose output names chart.png, a PNG written into the session's folder, and
// returns the session and the PNG's bytes.
func session(t *testing.T, n *fx.Node) (string, []byte) {
	t.Helper()
	dir := t.TempDir()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chart.png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	name := n.Session(t, fx.Dir(dir), fx.Message("standin sh printf '![c](chart.png)'"))
	if r := n.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	return name, buf.Bytes()
}

func TestAssetsOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	name, want := session(t, op1)
	r := op1.Op(t, "assets", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("assets: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Assets []struct {
			Name  string `json:"name"`
			State string `json:"state"`
			Type  string `json:"type"`
		} `json:"assets"`
	}
	r.JSON(t, &doc)
	if len(doc.Assets) != 1 || doc.Assets[0].Name != "chart.png" || doc.Assets[0].State != "ok" || doc.Assets[0].Type != "image/png" {
		t.Fatalf("assets: %s", r.Stdout)
	}
	got := filepath.Join(t.TempDir(), "got.png")
	w := op1.Op(t, "assets", name, "chart.png", "-o", got, "--json")
	if w.Exit != 0 {
		t.Fatalf("assets -o: exit %d: %s%s", w.Exit, w.Stdout, w.Stderr)
	}
	b, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, want) {
		t.Fatalf("assets -o wrote %d bytes, want the PNG's %d", len(b), len(want))
	}
	if fi, err := os.Stat(got); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600 (%v)", fi.Mode().Perm(), err)
	}
}
