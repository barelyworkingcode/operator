// feature: C06
// cli: start

package frontend

import (
	"math"
	"regexp"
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
    NoteShown: !!note && !note.hidden,
    Theme: a("theme"), Size: a("size"), Font: a("font"), Density: a("density"), Bg: getComputedStyle(document.body).backgroundColor,
    FontPx: parseFloat(cs.fontSize), Family: cs.fontFamily, Pad: parseFloat(getComputedStyle(log).paddingTop), Ratio: (hi + 0.05) / (lo + 0.05)};
})`

// openSettings opens the Settings sheet (phone) or panel (tablet); it always opens on the home page.
func openSettings(t *testing.T, tab *page.Tab) {
	t.Helper()
	tab.Tap(t, `#gearBtn`)
	tab.WaitSel(t, `#settingsPanel[data-page="home"] [data-pref="theme"]`)
}

// prefPage is the Settings page each control lives on.
var prefPage = map[string]string{"theme": "home", "pack": "packs", "style": "style", "accent": "style", "backdrop": "surface", "glass": "surface",
	"size": "reading", "font": "reading", "width": "reading", "density": "reading", "motion": "reading"}

// showPage goes to one Settings page: back to home if another page shows, then the page's nav row.
func showPage(t *testing.T, tab *page.Tab, name string) {
	t.Helper()
	var cur string
	tab.Eval(t, `document.getElementById("settingsPanel").dataset.page`, &cur)
	if cur == name {
		return
	}
	if cur != "home" {
		tab.Tap(t, `#settingsPanel .ph button[data-nav="home"]`)
		tab.WaitSel(t, `#settingsPanel[data-page="home"]`)
	}
	if name != "home" {
		tab.Tap(t, `#settingsPanel button[data-nav="`+name+`"]`)
		tab.WaitSel(t, `#settingsPanel[data-page="`+name+`"]`)
	}
}

// slide sets one range slider (tint or blur) on the Surface page.
func slide(t *testing.T, tab *page.Tab, name, value string) {
	t.Helper()
	showPage(t, tab, "surface")
	tab.Fill(t, `[data-pref-range="`+name+`"]`, value)
}

// shown reports whether the first match of sel takes up space on the page.
func shown(t *testing.T, tab *page.Tab, sel string) bool {
	t.Helper()
	var ok bool
	tab.Eval(t, `(() => { const e = document.querySelector(`+page.JS(sel)+`); return !!e && e.getClientRects().length > 0; })()`, &ok)
	return ok
}

// choose goes to the page holding a setting, presses one option and waits until the page reports it pressed.
func choose(t *testing.T, tab *page.Tab, pref, value string) {
	t.Helper()
	showPage(t, tab, prefPage[pref])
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

// calloutDecl finds the touch-callout property as page.css declares it on the pane heads; the iOS-only block must query that same property.
var calloutDecl = regexp.MustCompile(`;(-[a-z-]+-touch-callout):none\}`)

// dynamicTypeJS turns the served block with this condition on where it stands in the cascade, once, and forces the root font size as iOS Text Size does.
const dynamicTypeJS = `((cond, px) => {
  for (const s of document.styleSheets) [...s.cssRules].forEach((g, i) => {
    if (!(g instanceof CSSSupportsRule) || g.conditionText !== cond) return;
    s.deleteRule(i);
    s.insertRule("@media all{" + [...g.cssRules].map((r) => r.cssText).join("") + "}", i);
  });
  document.documentElement.style.fontSize = px + "px";
  return true;
})`

// cutJS lists the controls whose box, or whose own text, a clipping ancestor or the window cuts off. A scrolling ancestor is scrolled to
// the control first, as a finger would; a hidden one is not.
const cutJS = `((sel) => [...document.querySelectorAll(sel)].filter((e) => {
  if (!e.getClientRects().length || e.scrollWidth > e.clientWidth + 1) return true;
  for (let a = e.parentElement; a; a = a.parentElement) {
    const cs = getComputedStyle(a);
    if (cs.overflowX === "visible") continue;
    let r = e.getBoundingClientRect(), b = a.getBoundingClientRect();
    if (cs.overflowX === "auto") a.scrollLeft += r.right > b.right ? r.right - b.right + 4 : Math.min(0, r.left - b.left - 4);
    if (cs.overflowY === "auto") a.scrollTop += r.bottom > b.bottom ? r.bottom - b.bottom + 4 : Math.min(0, r.top - b.top - 4);
    r = e.getBoundingClientRect();
    if (r.left < b.left - 1 || r.right > b.right + 1 || r.top < b.top - 1 || r.bottom > b.bottom + 1) return true;
  }
  const r = e.getBoundingClientRect();
  return r.left < -1 || r.right > innerWidth + 1;
}).map((e) => e.id || e.textContent))`

// slackJS is the width a switcher leaves empty after its last button.
const slackJS = `((sel) => { const e = document.querySelector(sel); return e.getBoundingClientRect().right - e.lastElementChild.getBoundingClientRect().right; })`

// dynamicType: with the iOS block on, the default Text Size changes nothing and the largest scales the chat in proportion, on top of the
// page's own largest size, with every switcher button still reachable and the gear in the mode row.
func dynamicType(t *testing.T, v *page.View, id, cond string) {
	t.Helper()
	tab := v.Open(t)
	tab.OpenPane(t, id)
	tab.WaitSel(t, `#ws .pane[data-id="p:`+id+`"] .log .msg`)
	openSettings(t, tab)
	showPage(t, tab, "reading")
	for _, sel := range []string{"#modes", "#settingsPanel .sizes"} {
		var slack float64
		tab.Eval(t, slackJS+"("+page.JS(sel)+")", &slack)
		if slack > 6 {
			t.Fatalf("default size: %s has %vpx empty after its last button, want it as wide as its buttons", sel, slack)
		}
	}
	choose(t, tab, "size", "xlarge")
	base := read(t, tab, id)
	var ok bool
	root := func(px string) { tab.Eval(t, dynamicTypeJS+"("+page.JS(cond)+", "+px+")", &ok) }
	root("17")
	if at := read(t, tab, id); at.FontPx != base.FontPx {
		t.Fatalf("17px root: transcript font %vpx, want %vpx as with the block off", at.FontPx, base.FontPx)
	}
	root("53")
	if big, want := read(t, tab, id), base.FontPx*53/17; math.Abs(big.FontPx-want) > 0.1 {
		t.Fatalf("53px root: transcript font %vpx, want %vpx", big.FontPx, want)
	}
	reachable := func(sel string) {
		t.Helper()
		var cut []string
		tab.Eval(t, cutJS+"("+page.JS(sel)+")", &cut)
		if tab.Count(t, sel) == 0 || len(cut) > 0 {
			t.Fatalf("53px root: %s: cut off: %q", sel, cut)
		}
	}
	reachable(`#settingsPanel .ph .back, #settingsPanel .ph h2, #settingsPanel [data-page-id="reading"] .seg button`)
	showPage(t, tab, "home")
	reachable(`#settingsPanel .seg.mode button`)
	gearBeside := func(row string) {
		t.Helper()
		tab.Eval(t, `(() => { const m = document.querySelector(`+page.JS(row)+`).getBoundingClientRect(), g = document.getElementById("gearBtn").getBoundingClientRect();
			return g.top < m.bottom && g.bottom > m.top && g.left >= m.right; })()`, &ok)
		if !ok {
			t.Fatalf("53px root: the gear is not beside %s in one row", row)
		}
	}
	// in a session the phone's gear sits in the back row; on the list it shares the mode row
	if !v.IsTablet() {
		reachable(`#crumbs .back, #crumbs .pg, #gearBtn`)
		gearBeside("#crumbs")
	}
	tab.Eval(t, `(document.querySelector("#crumbs .back")?.click(), true)`, &ok)
	reachable(`#modes button, #gearBtn`)
	gearBeside("#modes")
	tab.Eval(t, `(document.querySelector('#modes [data-mode="pulse"]').click(), true)`, &ok)
	tab.WaitSel(t, `#modeview [data-act="pulse-new"]`)
	reachable(`#modeview .pvsw button, #modeview [data-act="pulse-new"]`)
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
		if n := tab.Count(t, `#settingsPanel #hostSettings`); n != 0 {
			t.Fatalf("desktop web Settings drawer shows %d iOS App Settings buttons, want none", n)
		}
		var navs map[string]string
		tab.Eval(t, `Object.fromEntries([...document.querySelectorAll('#settingsPanel [data-nav] [data-nav-value]')].map((e) => [e.closest('[data-nav]').dataset.nav, e.textContent.trim()]))`, &navs)
		for nav, want := range map[string]string{"packs": "None", "style": "Chat · Teal", "surface": "Glass on · No backdrop", "reading": "Default · System", "fold": "0 of 4 open"} {
			if navs[nav] != want {
				t.Fatalf("home nav row %s reads %q, want %q", nav, navs[nav], want)
			}
		}
		// the preview card and the footer Reset show on every page but the card not on Auto-expand Rows
		for _, p := range []string{"packs", "style", "surface", "reading", "fold", "home"} {
			showPage(t, tab, p)
			if card := shown(t, tab, `[data-preview-card]`); card != (p != "fold") || !shown(t, tab, `#prefsReset`) {
				t.Fatalf("page %s: preview card shown %v, Reset shown %v", p, card, shown(t, tab, `#prefsReset`))
			}
		}
		showPage(t, tab, "reading")
		if back := tab.Text(t, `#settingsPanel .ph button[data-nav="home"]`); !strings.Contains(back, "Settings") {
			t.Fatalf("back button reads %q, want ‹ Settings", back)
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
		// evidence: the browser here has no iPhone Text Size, so the system font behind the gate is checked in the served text.
		decl := calloutDecl.FindStringSubmatch(css)
		if decl == nil {
			t.Fatal("small: page.css does not declare the touch-callout property on the pane heads")
		}
		cond := "(" + decl[1] + ": none)"
		if gate := "@supports " + cond + "{\n  html{font:-apple-system-body;font-family:var(--sans);font-weight:400;line-height:normal}"; !strings.Contains(css, gate) {
			t.Fatalf("small: page.css has no Dynamic Type block starting %q", gate)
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
				slide(t, tab, "tint", tint)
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
		slide(t, tab, "tint", "0.62")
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
		tab.Close()
		dynamicType(t, v, id, cond)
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
		chooseImage(t, tab)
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
		if bd.Backdrop != "custom" || bd.Glass != "off" || tab.Count(t, `#backdrop`) != 1 {
			t.Fatalf("after reload data-backdrop %q data-glass %q, backdrops %d", bd.Backdrop, bd.Glass, tab.Count(t, `#backdrop`))
		}

		openSettings(t, tab)
		showPage(t, tab, "fold")
		tab.Tap(t, `button[data-fold="inbound"]`)
		tab.WaitSel(t, `button[data-fold="inbound"][aria-pressed="true"]`)
		var fold string
		tab.Eval(t, `localStorage.getItem('op-page-fold') || ""`, &fold)
		if fold != `{"expand":["inbound"]}` {
			t.Fatalf("op-page-fold after Inbound messages is %q, want {\"expand\":[\"inbound\"]}", fold)
		}
		tab.Tap(t, `#prefsReset`)
		tab.WaitGone(t, `#backdrop`)
		tab.Eval(t, `localStorage.getItem('op-page-fold') || ""`, &fold)
		if fold != "" {
			t.Fatalf("op-page-fold after Reset to defaults is %q, want cleared", fold)
		}
		if r := read(t, tab, id); r.Style != "" {
			t.Fatalf("after Reset to defaults data-style is %q, want none", r.Style)
		}
	})
}
