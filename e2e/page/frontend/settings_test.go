// feature: C06
// cli: start

package frontend

import (
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// minContrast is the least text/background contrast ratio High contrast must reach. The page states none, so this is the WCAG AAA
// figure for body text (7:1), which is what "High contrast" promises; the default light theme is below it.
const minContrast = 7.0

type look struct {
	Theme, Size, Font, Density string
	Style, Radius, BrandFamily string
	NoteShown                  bool
	Bg                         string
	FontPx                     float64
	Family                     string
	Pad                        float64
	Ratio                      float64
}

// lookJS reads what the settings change: the root's data-* attributes, the body background, and the transcript message's font size,
// family and the log's padding. Ratio is the WCAG contrast of the message text over the first opaque background above it.
const lookJS = `((id) => {
  const root = document.documentElement, a = (n) => root.getAttribute("data-" + n) || "";
  const m = document.querySelector('#ws .pane[data-id="p:' + id + '"] .log .msg'), log = m.closest('.log'), cs = getComputedStyle(m);
  const rgb = (s) => { const x = s.match(/[\d.]+/g).map(Number); return {r: x[0], g: x[1], b: x[2], a: x.length > 3 ? x[3] : 1}; };
  const lum = (c) => { const f = (v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); }; return 0.2126 * f(c.r) + 0.7152 * f(c.g) + 0.0722 * f(c.b); };
  let bg = {r: 255, g: 255, b: 255, a: 1};
  for (let e = m; e; e = e.parentElement) { const c = rgb(getComputedStyle(e).backgroundColor); if (c.a > 0.99) { bg = c; break; } }
  const l1 = lum(rgb(cs.color)), l2 = lum(bg), hi = Math.max(l1, l2), lo = Math.min(l1, l2);
  const pane = document.querySelector('#ws .pane[data-id="p:' + id + '"]'), note = document.querySelector('#settingsPanel .pnote[data-note="font"]');
  return {Style: a("style"), Radius: getComputedStyle(pane).borderRadius, BrandFamily: getComputedStyle(document.querySelector('.brand')).fontFamily,
    NoteShown: !!note && getComputedStyle(note).display !== "none" && note.getClientRects().length > 0,
    Theme: a("theme"), Size: a("size"), Font: a("font"), Density: a("density"), Bg: getComputedStyle(document.body).backgroundColor,
    FontPx: parseFloat(cs.fontSize), Family: cs.fontFamily, Pad: parseFloat(getComputedStyle(log).paddingTop), Ratio: (hi + 0.05) / (lo + 0.05)};
})`

// openSettings opens the Settings sheet (phone) or panel (tablet) with one lookup of the gear and one of the panel.
func openSettings(t *testing.T, tab *page.Tab) {
	t.Helper()
	tab.Tap(t, `#gearBtn`)
	tab.WaitSel(t, `#settingsPanel [data-pref="theme"]`)
}

// choose presses one option of one setting and waits until the page reports it pressed.
func choose(t *testing.T, tab *page.Tab, pref, value string) {
	t.Helper()
	sel := `#settingsPanel [data-pref="` + pref + `"] [data-value="` + value + `"]`
	tab.Tap(t, sel)
	tab.WaitSel(t, sel+`[aria-pressed="true"]`)
}

// openTranscript puts one stand-in session with a message in front: on the phone its card is tapped to zoom to the pane.
func openTranscript(t *testing.T, v *page.View) (*page.Tab, string) {
	t.Helper()
	op1 := fx.Load(t).Node(0)
	sess := op1.Session(t, fx.Message(fx.Name(t, "settings")))
	op1.WaitState(t, sess, "idle")
	id := page.LocalHost(t, op1) + "/" + sess
	tab := v.Open(t)
	tab.OpenPane(t, id)
	tab.WaitSel(t, `#ws .pane[data-id="p:`+id+`"] .log .msg`)
	return tab, id
}

func read(t *testing.T, tab *page.Tab, id string) look {
	t.Helper()
	var l look
	tab.Eval(t, "("+lookJS+")("+page.JS(id)+")", &l)
	return l
}

// TestSettingsApply: each choice in Settings changes the page the way its name says: the theme changes the root's theme attribute and
// the body background, a bigger size gives the transcript a larger computed font size, the serif font changes its family, compact density
// shrinks the log's padding, and High contrast takes the text over the page minimum.
//
// Relations only: larger after bigger, never a pixel size (the image pins the fonts).
func TestSettingsApply(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		tab, id := openTranscript(t, v)
		base := read(t, tab, id)
		openSettings(t, tab)

		if base.Style != "" || base.NoteShown {
			t.Fatalf("fresh page: data-style %q, font note shown %v, want chat and hidden", base.Style, base.NoteShown)
		}
		if tab.Count(t, `#settingsPanel [data-pref="style"] [data-value="chat"][aria-pressed="true"]`) != 1 {
			t.Fatalf("Style row: Chat is not pressed on a fresh page")
		}

		choose(t, tab, "theme", "dark")
		dark := read(t, tab, id)
		if dark.Theme != "dark" || dark.Bg == base.Bg {
			t.Fatalf("dark theme: attribute %q, body background %s (was %s)", dark.Theme, dark.Bg, base.Bg)
		}

		choose(t, tab, "size", "xlarge")
		if big := read(t, tab, id); big.FontPx <= base.FontPx || big.Size != "xlarge" {
			t.Fatalf("xlarge: transcript font %vpx, was %vpx, attribute %q", big.FontPx, base.FontPx, big.Size)
		}
		choose(t, tab, "size", "small")
		if sm := read(t, tab, id); sm.FontPx >= base.FontPx {
			t.Fatalf("small: transcript font %vpx, want under %vpx", sm.FontPx, base.FontPx)
		}
		// evidence: on an unfolded phone in landscape Safari, Small left the chat about twice the sidebar's size; headless WebKit neither
		// autosizes text nor keeps text-size-adjust in the CSSOM, so the served stylesheet must hold the opt-out.
		var css string
		tab.Eval(t, `fetch("/static/page.css").then(r => r.text())`, &css)
		if !strings.Contains(css, "text-size-adjust:100%") {
			t.Fatalf("small: page.css has no text-size-adjust:100%%, so iOS Safari can enlarge the chat past the Text size setting")
		}

		choose(t, tab, "font", "serif")
		if f := read(t, tab, id); f.Font != "serif" || f.Family == base.Family {
			t.Fatalf("serif: attribute %q, family %q (was %q)", f.Font, f.Family, base.Family)
		}

		choose(t, tab, "style", "terminal")
		term := read(t, tab, id)
		if term.Style != "terminal" || term.Radius != "0px" || term.Radius == base.Radius || term.Family != term.BrandFamily || !term.NoteShown {
			t.Fatalf("terminal: attribute %q, pane radius %q (was %q), message family %q vs brand %q, font note shown %v", term.Style, term.Radius, base.Radius, term.Family, term.BrandFamily, term.NoteShown)
		}
		choose(t, tab, "style", "chat")
		if c := read(t, tab, id); c.Style != "" || c.Radius != base.Radius || c.NoteShown || c.Font != "serif" || c.Family == c.BrandFamily {
			t.Fatalf("chat again: attribute %q, pane radius %q (want %q), font note shown %v, font %q, message family %q vs brand %q", c.Style, c.Radius, base.Radius, c.NoteShown, c.Font, c.Family, c.BrandFamily)
		}

		choose(t, tab, "density", "compact")
		if d := read(t, tab, id); d.Density != "compact" || d.Pad >= base.Pad {
			t.Fatalf("compact: attribute %q, log padding %v (was %v)", d.Density, d.Pad, base.Pad)
		}

		choose(t, tab, "style", "terminal")
		// With Backdrop None, the canvas composites the actual ancestor surfaces and
		// the uniform role-wash gradient in paint order, including translucent glass.
		for _, theme := range []string{"light", "dark"} {
			choose(t, tab, "theme", theme)
			for _, tint := range []string{"0.62", "1.8"} {
				tab.Fill(t, `[data-pref-range="tint"]`, tint)
				var ratios []float64
				tab.Eval(t, `((id) => {
				  const canvas = document.createElement('canvas'); canvas.width = canvas.height = 1;
				  const ctx = canvas.getContext('2d', {willReadFrequently:true});
				  const lum = (c) => { const f = (v) => { v /= 255; return v <= 0.04045 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); }; return .2126*f(c[0]) + .7152*f(c[1]) + .0722*f(c[2]); };
				  return [...document.querySelectorAll('#ws .pane[data-id="p:' + id + '"] .log .msg')].map(m => {
				    ctx.clearRect(0,0,1,1); ctx.fillStyle = 'white'; ctx.fillRect(0,0,1,1);
				    const ancestors = []; for (let e = m; e; e = e.parentElement) ancestors.unshift(e);
				    for (const e of ancestors) {
				      const cs = getComputedStyle(e);
				      ctx.fillStyle = cs.backgroundColor; ctx.fillRect(0,0,1,1);
				      if (cs.backgroundImage !== 'none') {
				        const wash = cs.backgroundImage.match(/color\([^)]*\)|rgba?\([^)]*\)/);
				        if (!wash || !cs.backgroundImage.startsWith('linear-gradient')) throw Error('unsupported background: ' + cs.backgroundImage);
				        ctx.fillStyle = wash[0]; ctx.fillRect(0,0,1,1);
				      }
				    }
				    const bg = lum(ctx.getImageData(0,0,1,1).data);
				    ctx.fillStyle = getComputedStyle(m).color; ctx.fillRect(0,0,1,1);
				    const fg = lum(ctx.getImageData(0,0,1,1).data);
				    return (Math.max(bg,fg)+.05)/(Math.min(bg,fg)+.05);
				  });
				})(`+page.JS(id)+`)`, &ratios)
				if len(ratios) == 0 {
					t.Fatal("Terminal contrast: no messages measured")
				}
				t.Logf("Terminal %s Tint %s composited message contrast ratios: %v", theme, tint, ratios)
				for _, ratio := range ratios {
					if ratio < 4.5 {
						t.Fatalf("Terminal %s Tint %s composited contrast ratio %.3f, want >= 4.5", theme, tint, ratio)
					}
				}
			}
		}
		tab.Fill(t, `[data-pref-range="tint"]`, "0.62")
		choose(t, tab, "theme", "light")
		light := read(t, tab, id)
		choose(t, tab, "theme", "contrast")
		hc := read(t, tab, id)
		if hc.Theme != "contrast" || hc.Bg == light.Bg {
			t.Fatalf("contrast: attribute %q, body background %s (light %s)", hc.Theme, hc.Bg, light.Bg)
		}
		if hc.Ratio < minContrast || hc.Ratio <= light.Ratio {
			t.Fatalf("contrast ratio %.2f, want at least %.1f and above light's %.2f", hc.Ratio, minContrast, light.Ratio)
		}
	})
}

// TestSettingsPersist: the choices are in localStorage under op-page-prefs and a reload applies them again, before any panel opens.
func TestSettingsPersist(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		tab, id := openTranscript(t, v)
		base := read(t, tab, id)
		openSettings(t, tab)
		choose(t, tab, "theme", "dark")
		choose(t, tab, "size", "xlarge")
		choose(t, tab, "font", "serif")
		choose(t, tab, "density", "compact")
		choose(t, tab, "backdrop", "matrix")
		choose(t, tab, "glass", "off")
		choose(t, tab, "style", "terminal")
		set := read(t, tab, id)

		var saved string
		tab.Eval(t, `localStorage.getItem('op-page-prefs') || ""`, &saved)
		if saved == "" {
			t.Fatalf("op-page-prefs is empty after four choices")
		}

		tab.Reload(t)
		if v.IsTablet() {
			tab.WaitSel(t, `#ws .pane[data-id="p:`+id+`"] .log .msg`)
		} else {
			tab.WaitSel(t, `.card[data-sid="`+id+`"]`)
			tab.Tap(t, `.card[data-sid="`+id+`"]`)
			tab.WaitSel(t, `#ws .pane[data-id="p:`+id+`"] .log .msg`)
		}
		after := read(t, tab, id)
		if after.Theme != "dark" || after.Size != "xlarge" || after.Font != "serif" || after.Density != "compact" {
			t.Fatalf("after reload the root carries theme %q size %q font %q density %q", after.Theme, after.Size, after.Font, after.Density)
		}
		if after.Bg != set.Bg || after.FontPx != set.FontPx || after.Family != set.Family || after.Pad != set.Pad || after.Bg == base.Bg {
			t.Fatalf("after reload the look differs: %+v, before the reload %+v, defaults %+v", after, set, base)
		}
		var bd struct{ Backdrop, Glass string }
		tab.Eval(t, `({Backdrop: document.documentElement.getAttribute("data-backdrop") || "", Glass: document.documentElement.getAttribute("data-glass") || ""})`, &bd)
		if after.Style != "terminal" || !strings.Contains(saved, `"style":"terminal"`) {
			t.Fatalf("after reload data-style %q, op-page-prefs %s; want terminal stored and applied", after.Style, saved)
		}
		if bd.Backdrop != "matrix" || bd.Glass != "off" || tab.Count(t, `#backdrop`) != 1 {
			t.Fatalf("after reload data-backdrop %q data-glass %q, canvases %d", bd.Backdrop, bd.Glass, tab.Count(t, `#backdrop`))
		}

		openSettings(t, tab)
		tab.Tap(t, `#prefsReset`)
		tab.WaitGone(t, `#backdrop`)
		if r := read(t, tab, id); r.Style != "" {
			t.Fatalf("after Reset to defaults data-style is %q, want none", r.Style)
		}
	})
}
