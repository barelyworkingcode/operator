// feature: C06
// cli: start

package frontend

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// paneAlphaJS reads the alpha of the first pane's background and the root's glass state. Computed colours come back as rgb(), rgba() or
// color(srgb r g b / a), so the alpha is the last number after a slash or the fourth channel.
const paneAlphaJS = `(() => {
  const s = getComputedStyle(document.querySelector('#ws .pane')).backgroundColor;
  const m = s.match(/\/\s*([\d.]+)/) || (s.startsWith("rgba") && s.match(/,\s*([\d.]+)\s*\)$/));
  return m ? parseFloat(m[1]) : 1;
})()`

func paneAlpha(t *testing.T, tab *page.Tab) float64 {
	t.Helper()
	var a float64
	tab.Eval(t, paneAlphaJS, &a)
	return a
}

func wantAlpha(t *testing.T, tab *page.Tab, want float64, what string) {
	t.Helper()
	if a := paneAlpha(t, tab); math.Abs(a-want) > 0.01 {
		t.Fatalf("%s: pane background alpha %.3f, want %.2f", what, a, want)
	}
}

func waitState(t *testing.T, tab *page.Tab, state string) {
	t.Helper()
	tab.WaitSel(t, `#backdrop[data-state="`+state+`"]`)
}

// TestBackdropGlass: Image in Settings puts one fixed, click-through div under the app that runs, pauses for Reduce motion and goes
// off under High contrast (panes opaque); Glass makes panes opaque at minimum Tint, with or without a backdrop; the power path (localStorage) and the
// tint floor behave the same. Pane opacity falls as Tint increases; role colour is independent of the surface alpha.
//
// Hidden-tab pause and the OS reduced-motion setting have no headless door: owner pass on a real browser.
// A session stand-in is opened because .pane exists only with one; the contract's "no session" would leave nothing to read alpha from.
func TestBackdropGlass(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		tab, id := openTranscript(t, v)
		if n := tab.Count(t, `#backdrop`); n != 0 {
			t.Fatalf("fresh page with empty storage draws %d backdrops, want none", n)
		}
		openSettings(t, tab)

		choose(t, tab, "backdrop", "custom")
		tab.FileInput(t, `[data-backdrop-file]`, pngFile(t, "pic.png"))
		waitState(t, tab, "running")
		tab.Shot(t, "image-running")
		choose(t, tab, "theme", "dark")
		wantAlpha(t, tab, 0.69, "Image and Dark, Glass on")
		choose(t, tab, "glass", "off")
		wantAlpha(t, tab, 1, "Glass off")
		if shown(t, tab, `[data-pref-range="tint"]`) || shown(t, tab, `[data-pref-range="blur"]`) {
			t.Fatalf("Glass off still shows the Tint or Blur slider")
		}
		choose(t, tab, "glass", "on")
		wantAlpha(t, tab, 0.69, "Glass on again")

		var minimum string
		tab.Eval(t, `document.querySelector('[data-pref-range="tint"]').min`, &minimum)
		if minimum != "0" {
			t.Fatalf("Tint slider minimum %q, want 0", minimum)
		}
		slide(t, tab, "tint", "0")
		slide(t, tab, "blur", "0")
		wantAlpha(t, tab, 1, "minimum Tint and Blur")
		slide(t, tab, "tint", "1")
		wantAlpha(t, tab, 0.5, "Tint 1")
		slide(t, tab, "tint", "1.8")
		wantAlpha(t, tab, 0.1, "maximum Tint")
		tab.Shot(t, "maximum-tint")
		slide(t, tab, "tint", "0.62")
		slide(t, tab, "blur", "30")
		tab.WaitText(t, `[data-range-value="tint"]`, "34%")
		tab.WaitText(t, `[data-range-value="blur"]`, "75%")

		choose(t, tab, "motion", "reduce")
		waitState(t, tab, "paused")
		choose(t, tab, "motion", "system")
		waitState(t, tab, "running")

		choose(t, tab, "theme", "contrast")
		waitState(t, tab, "off")
		var shown string
		tab.Eval(t, `getComputedStyle(document.getElementById("backdrop")).display`, &shown)
		if shown != "none" {
			t.Fatalf("High contrast leaves the backdrop display %q, want none", shown)
		}
		wantAlpha(t, tab, 1, "High contrast")
		tab.Shot(t, "contrast-off")

		choose(t, tab, "theme", "light")
		waitState(t, tab, "running")
		var stored string
		tab.Eval(t, `JSON.parse(localStorage.getItem('op-page-prefs')).backdrop || ""`, &stored)
		if stored != "custom" {
			t.Fatalf("backdrop in storage after High contrast and back is %q, want custom", stored)
		}

		choose(t, tab, "backdrop", "none")
		tab.WaitGone(t, `#backdrop`)
		wantAlpha(t, tab, 0.69, "Backdrop none")
		var controls struct {
			TintDisabled, BlurDisabled bool
			Max, Label                 string
		}
		tab.Eval(t, `(() => { const tint = document.querySelector('[data-pref-range="tint"]'), blur = document.querySelector('[data-pref-range="blur"]');
			return {TintDisabled: tint.disabled, BlurDisabled: blur.disabled, Max: tint.max, Label: blur.getAttribute('aria-label')}; })()`, &controls)
		if controls.TintDisabled || !controls.BlurDisabled || controls.Max != "1.8" || !strings.Contains(controls.Label, "no backdrop") {
			t.Fatalf("Backdrop None controls: %+v", controls)
		}
		slide(t, tab, "tint", "0")
		wantAlpha(t, tab, 1, "Backdrop None, minimum Tint")
		slide(t, tab, "tint", "1.8")
		wantAlpha(t, tab, 0.1, "Backdrop None, maximum Tint")
		tab.Shot(t, "none-maximum-tint")

		var ok struct{ Low, Floor, Top, Above bool }
		tab.Eval(t, `({Low: opPrefs.set("tint", -0.01), Floor: opPrefs.set("tint", 0), Top: opPrefs.set("tint", 1.8), Above: opPrefs.set("tint", 1.81)})`, &ok)
		if ok.Low || !ok.Floor || !ok.Top || ok.Above {
			t.Fatalf("opPrefs.set accepted bounds: %+v", ok)
		}

		tab.SetStorage(t, "op-page-prefs", `{"backdrop":"custom","tint":1.8}`)
		tab.Reload(t)
		if v.IsTablet() {
			tab.WaitSel(t, `#ws .pane[data-id="p:`+id+`"]`)
		} else {
			tab.WaitSel(t, `.card[data-sid="`+id+`"]`)
			tab.Tap(t, `.card[data-sid="`+id+`"]`)
			tab.WaitSel(t, `#ws .pane[data-id="p:`+id+`"]`)
		}
		waitState(t, tab, "running")
		wantAlpha(t, tab, 0.1, "seeded maximum Tint")

		wantTerminalOpaque(t, v, tab, "Image")
	})
}

// wantTerminalOpaque starts a terminal session and checks its live terminal keeps opacity 1 and an opaque background under the
// backdrop and Glass (it once took the pane's .92 opacity).
func wantTerminalOpaque(t *testing.T, v *page.View, tab *page.Tab, kind string) {
	t.Helper()
	op1 := fx.Load(t).Node(0)
	tool := "bd-" + v.Name + "-" + strings.ToLower(kind)
	keysToolMu.Lock()
	op1.AddTool(t, "local", tool, "--adapter", "terminal", "--path", fx.Load(t).Standin, "--arg", "term")
	keysToolMu.Unlock()
	name := fx.Name(t, "bdterm")
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name)
	tid := page.LocalHost(t, op1) + "/" + name
	tab.OpenPane(t, tid)
	tab.WaitSel(t, `.term[data-term="live"]`)
	var term struct {
		Op, Bg float64
	}
	tab.Eval(t, `(() => { const cs = getComputedStyle(document.querySelector('.term[data-term="live"]')), s = cs.backgroundColor;
		const m = s.match(/\/\s*([\d.]+)/) || (s.startsWith("rgba") && s.match(/,\s*([\d.]+)\s*\)$/));
		return {Op: parseFloat(cs.opacity), Bg: m ? parseFloat(m[1]) : 1}; })()`, &term)
	if term.Op != 1 || term.Bg != 1 {
		t.Fatalf("live terminal under %s and Glass: opacity %v, background alpha %v, want 1 and 1", kind, term.Op, term.Bg)
	}
}

// backdropValues reads the Backdrop choices Settings offers, in order.
func backdropValues(t *testing.T, tab *page.Tab) string {
	t.Helper()
	var vals []string
	tab.Eval(t, `[...document.querySelectorAll('#settingsPanel [data-pref="backdrop"] [data-value]')].map((b) => b.dataset.value)`, &vals)
	return strings.Join(vals, ",")
}

// backdropDisplay reads the computed display of #backdrop.
func backdropDisplay(t *testing.T, tab *page.Tab) string {
	t.Helper()
	var d string
	tab.Eval(t, `getComputedStyle(document.getElementById("backdrop")).display`, &d)
	return d
}

// pngFile is a small opaque PNG, built here so the test holds no binary.
func pngFile(t *testing.T, name string) page.File {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 4), uint8(y * 4), 160, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return page.File{Name: name, Type: "image/png", Data: buf.Bytes()}
}

// storedBackdropImage reads the IndexedDB value op-page/backdrop/image, "" when absent.
const storedBackdropImageJS = `new Promise((res) => {
  const r = indexedDB.open("op-page");
  r.onerror = () => res("");
  r.onsuccess = () => {
    const db = r.result;
    if (!db.objectStoreNames.contains("backdrop")) { db.close(); res(""); return; }
    const g = db.transaction("backdrop").objectStore("backdrop").get("image");
    g.onsuccess = () => { db.close(); res(typeof g.result === "string" ? g.result : ""); };
    g.onerror = () => { db.close(); res(""); };
  };
})`

// TestBackdropCustom: Image in Settings takes a picture from the file picker, shows it as a fixed div under the app, keeps it in IndexedDB
// as a downscaled JPEG data URL (it survives Reload) and makes no request for it; Remove image deletes it while the pref stays custom;
// High contrast hides it. The power path (seeded pref plus Reload) shows the stored image.
func TestBackdropCustom(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		tab, _ := openTranscript(t, v)
		openSettings(t, tab)
		if got := backdropValues(t, tab); got != "none,custom" {
			t.Fatalf("Backdrop offers %q, want none,custom", got)
		}
		choose(t, tab, "backdrop", "custom")
		tab.WaitSel(t, `#settingsPanel input[type=file][data-backdrop-file]`)
		tab.WaitSel(t, `#settingsPanel button[data-backdrop-clear]`)
		if n := tab.Count(t, `#backdrop`); n != 0 {
			t.Fatalf("Image with no picture draws %d backdrops, want none", n)
		}

		var origin string
		tab.Eval(t, `location.origin`, &origin)
		before := len(tab.Requests(t))
		tab.FileInput(t, `[data-backdrop-file]`, pngFile(t, "pic.png"))
		tab.WaitSel(t, `div#backdrop[data-kind="custom"]`)
		var c struct {
			Image, Position, Events string
			First                   bool
		}
		tab.Eval(t, `(() => { const e = document.getElementById("backdrop"), cs = getComputedStyle(e);
			return {Image: cs.backgroundImage, Position: cs.position, Events: cs.pointerEvents, First: document.body.firstChild === e}; })()`, &c)
		if !strings.HasPrefix(c.Image, `url("data:image/jpeg`) || c.Position != "fixed" || c.Events != "none" || !c.First {
			t.Fatalf("custom backdrop: background-image starts %.30q, position %q, pointer-events %q, first in body %v", c.Image, c.Position, c.Events, c.First)
		}
		var stored string
		tab.Eval(t, storedBackdropImageJS, &stored)
		if !strings.HasPrefix(stored, "data:image/jpeg") {
			t.Fatalf("IndexedDB op-page/backdrop/image starts %.30q, want a data:image/jpeg URL", stored)
		}
		for _, u := range tab.Requests(t)[before:] {
			if !strings.HasPrefix(u, origin) && !strings.HasPrefix(u, "data:") {
				t.Fatalf("choosing Image asked for %q, outside the page's origin %s", u, origin)
			}
		}

		for _, theme := range []string{"light", "dark", "contrast"} {
			choose(t, tab, "theme", theme)
			if theme == "contrast" {
				waitState(t, tab, "off")
				if shown := backdropDisplay(t, tab); shown != "none" {
					t.Fatalf("High contrast leaves the image backdrop display %q, want none", shown)
				}
				wantAlpha(t, tab, 1, "High contrast")
			} else {
				waitState(t, tab, "running")
			}
			tab.Shot(t, v.Name+"-custom-"+theme)
		}
		choose(t, tab, "theme", "dark")
		waitState(t, tab, "running")
		if shown := backdropDisplay(t, tab); shown == "none" {
			t.Fatalf("image backdrop stays hidden after leaving High contrast")
		}

		// Reload: the choice and the image come back with no new pick.
		tab.Reload(t)
		tab.WaitSel(t, `div#backdrop[data-kind="custom"]`)

		// Remove image: the picture and its stored copy go; the pref stays custom.
		tab.Reload(t)
		tab.WaitSel(t, `div#backdrop[data-kind="custom"]`)
		openSettings(t, tab)
		showPage(t, tab, "surface")
		tab.Tap(t, `[data-backdrop-clear]`)
		tab.WaitGone(t, `#backdrop`)
		tab.Eval(t, storedBackdropImageJS, &stored)
		var pref string
		tab.Eval(t, `JSON.parse(localStorage.getItem('op-page-prefs')).backdrop || ""`, &pref)
		if stored != "" || pref != "custom" {
			t.Fatalf("after Remove image: stored image %.30q (want none), backdrop pref %q (want custom)", stored, pref)
		}

		// Power path: seeded custom with no stored image draws nothing.
		tab.Reload(t)
		tab.WaitSel(t, `#ws`)
		if n := tab.Count(t, `#backdrop`); n != 0 {
			t.Fatalf("seeded custom with no stored image draws %d backdrops, want none", n)
		}

		// A removed preset name in storage reads as None.
		tab.SetStorage(t, "op-page-prefs", `{"backdrop":"holiday"}`)
		tab.Reload(t)
		tab.WaitSel(t, `#ws`)
		if tab.Count(t, `html[data-backdrop]`) != 0 {
			t.Fatalf("<html> carries data-backdrop after a removed preset name")
		}
		if n := tab.Count(t, `#backdrop`); n != 0 {
			t.Fatalf("seeded holiday draws %d backdrops, want none", n)
		}
	})
}

// chooseImage picks Image in Settings and gives it a picture, so a backdrop is drawn.
func chooseImage(t *testing.T, tab *page.Tab) {
	t.Helper()
	choose(t, tab, "backdrop", "custom")
	tab.FileInput(t, `[data-backdrop-file]`, pngFile(t, "pic.png"))
	tab.WaitSel(t, `div#backdrop[data-kind="custom"]`)
}
