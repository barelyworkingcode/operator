// feature: B21, B23
// cli: send, assets, peek

package pane

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

func smallPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSendImage(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		tab, pane := openPane(t, v, op1, name)

		tab.WaitSel(t, pane+` textarea[name="message"]:not([disabled])`)
		tab.FileInput(t, pane+" form.compose input.imgfile", page.File{Name: "shot.png", Type: "image/png", Data: smallPNG(t)})
		tab.WaitSel(t, pane+` form.compose .thumb[data-state="ready"]`)

		caption := "page-image-" + strings.ReplaceAll(name, "/", "-")
		tab.Fill(t, pane+` textarea[name="message"]`, caption)
		tab.Tap(t, pane+` form.compose button[type="submit"]`)

		tab.Wait(t, `(a) => { const m=[...document.querySelectorAll(a.p+" .msg.op")].filter(x=>x.textContent.includes(a.t));
			return m.length===1 && !m[0].classList.contains("pending") && !!m[0].querySelector('img.entry-img[data-state="ready"]') }`,
			map[string]string{"p": pane, "t": caption})
		if n := tab.Count(t, pane+" form.compose .thumb"); n != 0 {
			t.Fatalf("%d compose thumbnails remain after the send", n)
		}

		if got := peekCount(t, op1, name, caption); got != 1 {
			t.Fatalf("peek holds the caption %d times, want once", got)
		}
	})
}

// TestAssetsInPane: an image and a file a session names show as a thumbnail and a chip; the chip's download is the bytes op assets -o writes.
func TestAssetsInPane(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "chart.png"), smallPNG(t), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "report.csv"), []byte("a,b\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		name := op1.Session(t, fx.Dir(dir), fx.Message("standin sh printf '![c](chart.png) [r](report.csv)'"))
		if r := op1.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 0 {
			t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		tab, pane := openPane(t, v, op1, name)
		_ = 0

		tab.WaitSel(t, pane+` .assets img.asset-img[data-state="ready"][data-name="chart.png"]`)
		chip := pane + ` .assets .asset-chip[data-state="ok"][data-name="report.csv"]`
		tab.WaitSel(t, chip)

		out := filepath.Join(t.TempDir(), "report.csv")
		if r := op1.Op(t, "assets", name, "report.csv", "-o", out); r.Exit != 0 {
			t.Fatalf("asset: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		file, sha := tab.Download(t, chip+" .chip-dl")
		if sha != hex.EncodeToString(sum[:]) {
			t.Fatalf("the chip's download %s (%s) differs from op assets -o %x", file, sha, sum)
		}
		if file != "report.csv" {
			t.Fatalf("download named %q, want report.csv", file)
		}
	})
}
