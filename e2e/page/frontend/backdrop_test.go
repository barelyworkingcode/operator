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

// TestBackdropMatrix: Matrix in Settings puts one fixed, click-through canvas under the app that runs, pauses for Reduce motion and goes
// off under High contrast (panes opaque); Glass makes panes opaque at minimum Tint, with or without a backdrop; the power path (localStorage) and the
// tint floor behave the same. Pane opacity falls as Tint increases; role colour is independent of the surface alpha.
//
// Hidden-tab pause and the OS reduced-motion setting have no headless door: owner pass on a real browser.
// A session stand-in is opened because .pane exists only with one; the contract's "no session" would leave nothing to read alpha from.
func TestBackdropMatrix(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		tab, id := openTranscript(t, v)
		if n := tab.Count(t, `#backdrop`); n != 0 {
			t.Fatalf("fresh page with empty storage draws %d backdrops, want none", n)
		}
		openSettings(t, tab)

		choose(t, tab, "backdrop", "matrix")
		waitState(t, tab, "running")
		var c struct {
			Position, Events string
			First            bool
		}
		tab.Eval(t, `(() => { const c = document.getElementById("backdrop"), cs = getComputedStyle(c);
			return {Position: cs.position, Events: cs.pointerEvents, First: document.body.firstChild === c}; })()`, &c)
		if c.Position != "fixed" || c.Events != "none" || !c.First {
			t.Fatalf("backdrop canvas: position %q, pointer-events %q, first child of body %v", c.Position, c.Events, c.First)
		}
		var saved string
		tab.Eval(t, `localStorage.getItem('op-page-prefs') || ""`, &saved)
		if saved != `{"backdrop":"matrix"}` {
			t.Fatalf("op-page-prefs after choosing Matrix is %q", saved)
		}
		tab.Shot(t, "matrix-running")

		choose(t, tab, "theme", "dark")
		wantAlpha(t, tab, 0.69, "Matrix and Dark, Glass on")
		choose(t, tab, "glass", "off")
		wantAlpha(t, tab, 1, "Glass off")
		choose(t, tab, "glass", "on")
		wantAlpha(t, tab, 0.69, "Glass on again")

		var minimum string
		tab.Eval(t, `document.querySelector('[data-pref-range="tint"]').min`, &minimum)
		if minimum != "0" {
			t.Fatalf("Tint slider minimum %q, want 0", minimum)
		}
		tab.Fill(t, `[data-pref-range="tint"]`, "0")
		tab.Fill(t, `[data-pref-range="blur"]`, "0")
		wantAlpha(t, tab, 1, "minimum Tint and Blur")
		tab.Fill(t, `[data-pref-range="tint"]`, "1")
		wantAlpha(t, tab, 0.5, "Tint 1")
		tab.Fill(t, `[data-pref-range="tint"]`, "1.8")
		wantAlpha(t, tab, 0.1, "maximum Tint")
		tab.Shot(t, "maximum-tint")
		tab.Fill(t, `[data-pref-range="tint"]`, "0.62")
		tab.Fill(t, `[data-pref-range="blur"]`, "30")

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
		if stored != "matrix" {
			t.Fatalf("backdrop in storage after High contrast and back is %q, want matrix", stored)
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
		if controls.TintDisabled || controls.BlurDisabled || controls.Max != "1.8" || !strings.Contains(controls.Label, "no backdrop") {
			t.Fatalf("Backdrop None controls: %+v", controls)
		}
		tab.Fill(t, `[data-pref-range="tint"]`, "0")
		wantAlpha(t, tab, 1, "Backdrop None, minimum Tint")
		tab.Fill(t, `[data-pref-range="tint"]`, "1.8")
		wantAlpha(t, tab, 0.1, "Backdrop None, maximum Tint")
		tab.Shot(t, "none-maximum-tint")

		var ok struct{ Low, Floor, Top, Above, Holiday bool }
		tab.Eval(t, `({Low: opPrefs.set("tint", -0.01), Floor: opPrefs.set("tint", 0), Top: opPrefs.set("tint", 1.8), Above: opPrefs.set("tint", 1.81), Holiday: opPrefs.set("backdrop", "holiday")})`, &ok)
		if ok.Low || !ok.Floor || !ok.Top || ok.Above || !ok.Holiday {
			t.Fatalf("opPrefs.set accepted bounds: %+v", ok)
		}
		var holiday struct {
			Tag    string
			Canvas int
		}
		tab.Eval(t, `({Tag: document.getElementById("backdrop")?.tagName || "", Canvas: document.querySelectorAll("canvas#backdrop").length})`, &holiday)
		if holiday.Tag != "DIV" || holiday.Canvas != 0 {
			t.Fatalf("backdrop holiday draws element %q and %d canvases, want one div and no canvas", holiday.Tag, holiday.Canvas)
		}

		tab.Eval(t, `(localStorage.setItem('op-page-prefs', '{"backdrop":"matrix","tint":1.8}'), true)`, new(bool))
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

		wantTerminalOpaque(t, v, tab, "Matrix")
	})
}

// wantTerminalOpaque starts a terminal session and checks its live terminal keeps opacity 1 and an opaque background under the
// backdrop and Glass (it once took the pane's .92 opacity).
func wantTerminalOpaque(t *testing.T, v *page.View, tab *page.Tab, kind string) {
	t.Helper()
	op1 := fx.Load(t).Node(0)
	tool := "bd-" + v.Name + "-" + strings.ToLower(kind)
	keysToolMu.Lock()
	r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "terminal", "--path", fx.Load(t).Standin, "--arg", "term")
	keysToolMu.Unlock()
	if r.Exit != 0 {
		t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	name := fx.Name(t, "bdterm")
	t.Cleanup(func() { op1.Op(t, "kill", name) })
	if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", name); r.Exit != 0 {
		t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	tid := localHost(t, op1) + "/" + name
	if v.IsTablet() {
		openPanes(t, tab, tid)
	} else {
		openCards(t, tab, tid)
		tab.Tap(t, `.card[data-sid="`+tid+`"] .chead`)
	}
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

// TestBackdropHoliday: Holiday in Settings puts one fixed, click-through div (no canvas) under the app, running; it pauses for Reduce motion,
// goes off with High contrast (panes opaque) and returns with another theme; pane frames take the Glass tint and the xterm view stays opaque.
// The power path (localStorage, Reload) draws the same. Hidden-tab pause and the OS reduced-motion setting: owner pass (see TestBackdropMatrix).
func TestBackdropHoliday(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		tab, id := openTranscript(t, v)
		openSettings(t, tab)
		if got := backdropValues(t, tab); got != "none,matrix,holiday,custom" {
			t.Fatalf("Backdrop offers %q, want none,matrix,holiday,custom", got)
		}
		var strips struct {
			N      int
			Images map[string]string
		}
		tab.Eval(t, `(() => { const s = [...document.querySelectorAll('#settingsPanel [data-pref="backdrop"] .ttile [data-preview]')], m = {};
			for (const e of s) m[e.closest('[data-value]').dataset.value] = getComputedStyle(e).backgroundImage;
			return {N: s.length, Images: m}; })()`, &strips)
		if strips.N != 4 {
			t.Fatalf("Backdrop shows %d preview strips, want 4", strips.N)
		}
		for _, k := range []string{"matrix", "holiday"} {
			if img := strips.Images[k]; img == "" || img == "none" {
				t.Fatalf("%s preview strip has background-image %q, want a drawn one", k, img)
			}
		}

		choose(t, tab, "backdrop", "holiday")
		waitState(t, tab, "running")
		var d struct {
			Tag, Position, Events, Kind string
			Canvas                      int
			First                       bool
		}
		tab.Eval(t, `(() => { const e = document.getElementById("backdrop"), cs = getComputedStyle(e);
			return {Tag: e.tagName, Position: cs.position, Events: cs.pointerEvents, Kind: e.dataset.kind, First: document.body.firstChild === e,
				Canvas: document.querySelectorAll("canvas#backdrop").length}; })()`, &d)
		if d.Tag != "DIV" || d.Kind != "holiday" || d.Position != "fixed" || d.Events != "none" || !d.First || d.Canvas != 0 {
			t.Fatalf("holiday backdrop: %+v, want a fixed, click-through div of kind holiday, first in body, no canvas", d)
		}

		choose(t, tab, "theme", "light")
		waitState(t, tab, "running")
		tab.Shot(t, v.Name+"-holiday-light")
		choose(t, tab, "theme", "dark")
		waitState(t, tab, "running")
		wantAlpha(t, tab, 0.69, "Holiday and Dark, Glass on")
		tab.Shot(t, v.Name+"-holiday-dark")

		choose(t, tab, "motion", "reduce")
		waitState(t, tab, "paused")
		choose(t, tab, "motion", "system")
		waitState(t, tab, "running")

		choose(t, tab, "theme", "contrast")
		waitState(t, tab, "off")
		if shown := backdropDisplay(t, tab); shown != "none" {
			t.Fatalf("High contrast leaves the holiday backdrop display %q, want none", shown)
		}
		wantAlpha(t, tab, 1, "High contrast")
		tab.Shot(t, v.Name+"-holiday-contrast")
		choose(t, tab, "theme", "dark")
		waitState(t, tab, "running")
		if shown := backdropDisplay(t, tab); shown == "none" {
			t.Fatalf("holiday backdrop stays hidden after leaving High contrast")
		}

		tab.Eval(t, `(localStorage.setItem('op-page-prefs', '{"backdrop":"holiday","tint":0.7}'), true)`, new(bool))
		tab.Reload(t)
		if v.IsTablet() {
			tab.WaitSel(t, `#ws .pane[data-id="p:`+id+`"]`)
		} else {
			tab.WaitSel(t, `.card[data-sid="`+id+`"]`)
			tab.Tap(t, `.card[data-sid="`+id+`"]`)
			tab.WaitSel(t, `#ws .pane[data-id="p:`+id+`"]`)
		}
		waitState(t, tab, "running")
		if n := tab.Count(t, `div#backdrop[data-kind="holiday"]`); n != 1 {
			t.Fatalf("seeded holiday draws %d holiday divs, want 1", n)
		}
		wantAlpha(t, tab, 0.65, "seeded Holiday, tint 0.7")
		wantTerminalOpaque(t, v, tab, "Holiday")
	})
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
	})
}
