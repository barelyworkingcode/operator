// feature: C06
// cli: start

package frontend

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// packZip builds a .optheme: a dark pack with a description that sets --bg, --accent and the pane radius, carries one font and draws a backdrop that reports ready.
func packZip(t *testing.T, id string) page.File {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"theme.json": `{"id":"` + id + `","name":"Pack ` + id + `","base":"dark","description":"Green rain","tokens":{"--bg":"#102030","--accent":"#ff6600","--pane-radius":"3px"},` +
			`"fonts":[{"family":"Acme Sans","file":"fonts/acme.woff2"}],"backdrop":"backdrop.html"}`,
		"backdrop.html":    `<!doctype html><script>addEventListener("message", (e) => { if (e.data && e.data.op === "theme") parent.postMessage({op: "ready", state: e.data.state}, "*"); })</script>`,
		"fonts/acme.woff2": "wOF2" + strings.Repeat("\x00", 60),
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return page.File{Name: id + ".optheme", Type: "application/zip", Data: buf.Bytes()}
}

// waitVar waits until the root's computed custom property has the value.
func waitVar(t *testing.T, tab *page.Tab, name, want string) {
	t.Helper()
	tab.Wait(t, `(a) => getComputedStyle(document.documentElement).getPropertyValue(a[0]).trim() === a[1]`, []string{name, want})
}

// TestThemePack: Settings → Theme pack imports a .optheme and shows its tile; choosing it applies its tokens and pane radius, stores
// the pack in op-page-prefs, sets the theme to the pack's base, serves its font, and draws its backdrop in a sandboxed frame that
// follows Motion and High contrast and takes over the Backdrop row. A reload with the pref keeps it; Reset to defaults and Remove drop it;
// a pref naming a pack that is not installed reads as none; a page that is not signed in cannot import.
func TestThemePack(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		id := strings.ToLower(fx.Name(t, "t"))
		tab, _ := openTranscript(t, v)
		openSettings(t, tab)
		tile := `#settingsPanel [data-pref="pack"] [data-value="` + id + `"]`
		listed := func() bool {
			var ids []string
			tab.Eval(t, `fetch("/themes/").then((r) => r.json()).then((j) => j.themes.map((x) => x.id))`, &ids)
			return strings.Contains(","+strings.Join(ids, ",")+",", ","+id+",")
		}

		choose(t, tab, "theme", "dark")
		var darkBg string
		tab.Eval(t, `getComputedStyle(document.documentElement).getPropertyValue("--bg").trim()`, &darkBg)
		choose(t, tab, "theme", "light")
		chooseImage(t, tab)

		// the gallery thumbnail is told to start paused: its ready replies echo the state of the theme message it got
		tab.Eval(t, `(window.__thumb = [], addEventListener("message", (e) => { if ([...document.querySelectorAll('[data-pack-thumb] iframe')].some((f) => f.contentWindow === e.source) && e.data?.state) window.__thumb.push(e.data.state); }), true)`, new(bool))
		showPage(t, tab, "packs")
		tab.FileInput(t, `[data-theme-file]`, packZip(t, id))
		tab.WaitSel(t, tile)
		var card struct{ Name, Desc, Tag, Sandbox, Src string }
		tab.Eval(t, `(() => { const c = document.querySelector('`+tile+`'), f = c.querySelector('[data-pack-thumb] iframe'), q = (s) => c.querySelector(s).textContent.trim();
			return {Name: q('[data-pack-name]'), Desc: q('[data-pack-desc]'), Tag: q('[data-pack-tag]'), Sandbox: f ? f.getAttribute('sandbox') : '', Src: f ? f.getAttribute('src') : ''}; })()`, &card)
		if card.Name != "Pack "+id || card.Desc != "Green rain" || card.Tag != "Backdrop" || card.Sandbox != "allow-scripts" || !strings.Contains(card.Src, "/themes/"+id+"/backdrop.html") || !listed() {
			t.Fatalf("card %+v (want name %q, description Green rain, tag Backdrop, sandboxed thumbnail of its backdrop), listed %v", card, "Pack "+id, listed())
		}
		tab.WaitSel(t, tile+` [data-pack-thumb] iframe[data-ready]`)
		var thumb []string
		tab.Eval(t, `window.__thumb`, &thumb)
		if len(thumb) == 0 || strings.Trim(strings.Join(thumb, ","), "paused,") != "" {
			t.Fatalf("thumbnail frame received states %v, want paused only", thumb)
		}

		// a valid pack under a new id, posted without the sign-in cookie
		fresh := id + "z"
		var status int
		tab.Eval(t, `fetch("/themes/", {method: "POST", credentials: "omit", body: Uint8Array.from(atob("`+base64.StdEncoding.EncodeToString(packZip(t, fresh).Data)+`"), (c) => c.charCodeAt(0))}).then((r) => r.status)`, &status)
		var ids []string
		tab.Eval(t, `fetch("/themes/").then((r) => r.json()).then((j) => j.themes.map((x) => x.id))`, &ids)
		if status != 401 || strings.Contains(","+strings.Join(ids, ",")+",", ","+fresh+",") {
			t.Fatalf("import without the sign-in cookie answers %d (want 401), list %v", status, ids)
		}

		// what the frame was told: its ready replies echo the state each theme message carried
		tab.Eval(t, `(window.__states = [], addEventListener("message", (e) => { if (e.source === document.getElementById("backdrop")?.contentWindow && e.data?.state) window.__states.push(e.data.state); }), true)`, new(bool))
		choose(t, tab, "pack", id)
		tab.WaitSel(t, `style#op-pack`)
		waitVar(t, tab, "--bg", "#102030")
		var look struct {
			Radius, Prefs string
			Fonts, Dark   bool
		}
		tab.Eval(t, `({Radius: getComputedStyle(document.querySelector('#ws .pane')).borderRadius, Prefs: localStorage.getItem('op-page-prefs') || "",
			Fonts: [...document.fonts].some((f) => f.family.includes("Acme Sans")), Dark: document.documentElement.hasAttribute("data-dark")})`, &look)
		if look.Radius != "3px" || !strings.Contains(look.Prefs, `"pack":"`+id+`"`) || !look.Fonts || !look.Dark {
			t.Fatalf("chosen pack: pane radius %q, prefs %s, font family added %v, data-dark %v", look.Radius, look.Prefs, look.Fonts, look.Dark)
		}
		tab.WaitSel(t, `#settingsPanel [data-pref="theme"] [data-value="dark"][aria-pressed="true"]`)
		choose(t, tab, "style", "terminal")
		tab.Wait(t, `(s) => { const e = document.querySelector(s); return !!e && !e.hidden && e.textContent.includes("Pack "+"`+id+`"+" sets the accent"); }`, `[data-note="pack-accent"]`)
		tab.Eval(t, `getComputedStyle(document.querySelector('#ws .pane')).borderRadius`, &look.Radius)
		if look.Radius != "3px" {
			t.Fatalf("pane radius %q under Terminal style, want 3px", look.Radius)
		}
		choose(t, tab, "style", "chat")

		var font struct{ Type string }
		tab.Eval(t, `fetch("/themes/`+id+`/fonts/acme.woff2").then((r) => ({Type: r.headers.get("content-type")}))`, &font)
		if font.Type != "font/woff2" {
			t.Fatalf("pack font served as %q, want font/woff2", font.Type)
		}

		// the backdrop: a sandboxed frame under the app that waits for the theme message before it says ready, with the row taken over
		waitState(t, tab, "running")
		tab.WaitSel(t, `iframe#backdrop[data-ready]`)
		showPage(t, tab, "surface")
		tab.WaitSel(t, `#settingsPanel [data-pref="backdrop"] [data-value="pack"][aria-pressed="true"]`)
		var frame struct {
			Sandbox, Kind, CSP, Type, Src, Position, Events string
			First                                           bool
		}
		tab.Eval(t, `fetch("/themes/`+id+`/backdrop.html").then((r) => [r.headers.get("content-security-policy") || "", r.headers.get("content-type") || ""]).then(([csp, type]) => {
			const e = document.getElementById("backdrop");
			return {Sandbox: e.getAttribute("sandbox"), Kind: e.dataset.kind, CSP: csp, Type: type, Src: e.getAttribute("src") || "",
				Position: getComputedStyle(e).position, Events: getComputedStyle(e).pointerEvents, First: document.body.firstChild === e,
		};
		})`, &frame)
		if frame.Sandbox != "allow-scripts" || frame.Kind != "pack" || !frame.First || frame.Position != "fixed" || frame.Events != "none" ||
			!strings.HasSuffix(strings.Split(frame.Src, "?")[0], "/themes/"+id+"/backdrop.html") || !strings.Contains(frame.Type, "text/html") ||
			!strings.HasPrefix(frame.CSP, "sandbox allow-scripts;") || !strings.Contains(frame.CSP, "default-src 'none'") || !strings.Contains(frame.CSP, "connect-src 'none'") {
			t.Fatalf("pack backdrop: %+v", frame)
		}
		tab.WaitSel(t, `#settingsPanel [data-note="pack-backdrop"]`)
		tab.Wait(t, `(s) => document.querySelector(s).getClientRects().length > 0`, `#settingsPanel [data-note="pack-backdrop"]`)
		var note string
		tab.Eval(t, `document.querySelector('[data-note="pack-backdrop"]').textContent`, &note)
		if !strings.Contains(note, "The theme pack draws the backdrop") {
			t.Fatalf("Backdrop row note %q", note)
		}
		choose(t, tab, "motion", "reduce")
		waitState(t, tab, "paused")
		choose(t, tab, "motion", "system")
		waitState(t, tab, "running")

		choose(t, tab, "theme", "contrast")
		waitState(t, tab, "off")
		waitVar(t, tab, "--bg", "#000000")
		if d := backdropDisplay(t, tab); d != "none" {
			t.Fatalf("pack backdrop display %q under High contrast, want none", d)
		}
		choose(t, tab, "theme", "dark")
		waitVar(t, tab, "--bg", "#102030")
		waitState(t, tab, "running")
		tab.Wait(t, `() => window.__states.at(-1) === "running" && window.__states.includes("off")`, true)
		var states []string
		tab.Eval(t, `window.__states`, &states)
		seq := strings.Join(states, ",")
		if !strings.Contains(seq, "paused") || !strings.Contains(seq[strings.Index(seq, "paused"):], "off") || !strings.HasSuffix(seq, "running") || !strings.Contains(seq[strings.Index(seq, "off"):], "running") {
			t.Fatalf("states the frame received: %s, want paused, then off, then running", seq)
		}

		// Pack None leaves no backdrop; Image brings the stored picture back; choosing the pack selects Pack; Backdrop None removes the frame and Pack draws it again
		choose(t, tab, "pack", "")
		tab.WaitGone(t, `#backdrop`)
		choose(t, tab, "backdrop", "custom")
		tab.WaitSel(t, `div#backdrop[data-kind="custom"]`)
		choose(t, tab, "pack", id)
		waitVar(t, tab, "--bg", "#102030")
		choose(t, tab, "backdrop", "none")
		tab.WaitGone(t, `#backdrop`)
		choose(t, tab, "backdrop", "pack")
		tab.WaitSel(t, `iframe#backdrop[data-kind="pack"]`)

		// the power path: the pref in storage, then a reload
		tab.SetStorage(t, "op-page-prefs", `{"pack":"`+id+`"}`)
		tab.Reload(t)
		tab.WaitSel(t, `style#op-pack`)
		waitVar(t, tab, "--bg", "#102030")

		// Reset to defaults drops the pack; the pack stays installed
		openSettings(t, tab)
		tab.Tap(t, `#prefsReset`)
		tab.WaitGone(t, `style#op-pack:not(:empty)`)
		waitVar(t, tab, "--bg", "#eef0f2")
		var absent bool
		tab.Eval(t, `localStorage.getItem("op-page-prefs") === null`, &absent)
		if !absent || !listed() {
			t.Fatalf("after Reset to defaults prefs absent %v, pack still installed %v", absent, listed())
		}

		// Remove deletes it from the node; the theme stays dark
		choose(t, tab, "pack", id)
		waitVar(t, tab, "--bg", "#102030")
		if rm := tab.Text(t, `[data-theme-remove]`); !strings.Contains(rm, "Remove Pack "+id) {
			t.Fatalf("remove button reads %q, want Remove Pack %s", rm, id)
		}
		tab.Tap(t, `[data-theme-remove]`)
		tab.WaitGone(t, tile)
		waitVar(t, tab, "--bg", darkBg)
		var prefs string
		tab.Eval(t, `localStorage.getItem('op-page-prefs') || ""`, &prefs)
		if listed() || strings.Contains(prefs, `"pack"`) {
			t.Fatalf("after Remove the list still has the pack (%v) or prefs %q name one", listed(), prefs)
		}

		tab.SetStorage(t, "op-page-prefs", `{"pack":"gone"}`)
		tab.Reload(t)
		tab.WaitSel(t, `#ws`)
		waitVar(t, tab, "--bg", "#eef0f2")
	})
}
