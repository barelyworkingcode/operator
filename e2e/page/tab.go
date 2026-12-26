package page

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// Tab is one page in its own context.
type Tab struct {
	id   string
	view *View
}

func (b *Tab) cmd(t testing.TB, c map[string]any) reply {
	t.Helper()
	c["tab"] = b.id
	r, err := drv.do(c)
	if err != nil {
		t.Fatalf("%v", err)
	}
	if !r.OK {
		if r.Artifact != "" {
			t.Fatalf("%v: %s (screenshot and DOM in %s)", c["cmd"], r.Error, r.Artifact)
		}
		t.Fatalf("%v: %s", c["cmd"], r.Error)
	}
	return r
}

// Tap is a touch tap on the phone and a click on the tablet.
func (b *Tab) Tap(t testing.TB, sel string) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "tap", "sel": sel})
}

// Click is a mouse click.
func (b *Tab) Click(t testing.TB, sel string) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "click", "sel": sel})
}

// DblClick is a mouse double click. Tablet only.
func (b *Tab) DblClick(t testing.TB, sel string) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "dblclick", "sel": sel})
}

func (b *Tab) Fill(t testing.TB, sel, text string) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "fill", "sel": sel, "text": text})
}

// Press presses a key on sel ("" is the body).
func (b *Tab) Press(t testing.TB, sel, key string) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "press", "sel": sel, "key": key})
}

func (b *Tab) Text(t testing.TB, sel string) string {
	t.Helper()
	var s string
	json.Unmarshal(b.cmd(t, map[string]any{"cmd": "text", "sel": sel}).Value, &s)
	return s
}

func (b *Tab) Count(t testing.TB, sel string) int {
	t.Helper()
	var n int
	json.Unmarshal(b.cmd(t, map[string]any{"cmd": "count", "sel": sel}).Value, &n)
	return n
}

// Wait polls the JS expression in the page until it is truthy. With an arg, expr is a function of it: "(a) => ...".
func (b *Tab) Wait(t testing.TB, expr string, arg any) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "wait", "expr": expr, "arg": arg})
}

// WaitTimer is Wait polling on a timer instead of animation frames, for a predicate a page with no frames must still reach.
func (b *Tab) WaitTimer(t testing.TB, expr string, arg any) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "wait", "expr": expr, "arg": arg, "polling": 50})
}

// Settled waits until the page's layout has settled: the last layout pass ran and neither the resize nor the mode timer is pending
// (window.opLayoutSettled, #ws data-layout). Call it after anything that lays out, before reading geometry.
func (b *Tab) Settled(t testing.TB) {
	t.Helper()
	// Poll on a timer: a layout settles on a timer fallback when no animation frame comes, so the wait must
	// re-read the predicate without one. Other waits keep frame polling, which sees what was painted.
	b.cmd(t, map[string]any{"cmd": "wait", "expr": "(_) => !!window.opLayoutSettled && window.opLayoutSettled()", "arg": true, "polling": 50})
}

// WaitSel waits until sel matches an element. Presence is DOM state, so poll on a timer: a page with no
// animation frames still gains elements, and frame polling would never re-read the predicate.
func (b *Tab) WaitSel(t testing.TB, sel string) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "wait", "expr": "(s) => !!document.querySelector(s)", "arg": sel, "polling": 50})
}

// WaitText waits until an element matching sel has text containing want.
func (b *Tab) WaitText(t testing.TB, sel, want string) {
	t.Helper()
	b.Wait(t, "(a) => [...document.querySelectorAll(a[0])].some((e) => e.innerText.includes(a[1]))", []string{sel, want})
}

// File is one file for FileInput.
type File struct {
	Name, Type string
	Data       []byte
}

// FileInput sets the files of the <input type=file> at sel, as a pick in the file chooser does (no dialog).
func (b *Tab) FileInput(t testing.TB, sel string, files ...File) {
	t.Helper()
	var fs []map[string]string
	for _, f := range files {
		fs = append(fs, map[string]string{"name": f.Name, "type": f.Type, "data": base64.StdEncoding.EncodeToString(f.Data)})
	}
	b.cmd(t, map[string]any{"cmd": "fileinput", "sel": sel, "files": fs})
}

// Download taps or clicks sel, waits for the download it starts and returns its file name and the sha-256 of its bytes (hex).
func (b *Tab) Download(t testing.TB, sel string) (name, sha string) {
	t.Helper()
	var v struct{ Name, Sha string }
	if err := json.Unmarshal(b.cmd(t, map[string]any{"cmd": "download", "sel": sel}).Value, &v); err != nil {
		t.Fatalf("download %s: %v", sel, err)
	}
	return v.Name, v.Sha
}

// Eval evaluates a JS expression in the page and decodes its JSON result into v.
func (b *Tab) Eval(t testing.TB, expr string, v any) {
	t.Helper()
	if err := json.Unmarshal(b.cmd(t, map[string]any{"cmd": "eval", "expr": expr}).Value, v); err != nil {
		t.Fatalf("eval %s: %v", expr, err)
	}
}

func (b *Tab) Title(t testing.TB) string {
	t.Helper()
	var s string
	b.Eval(t, "document.title", &s)
	return strings.TrimSpace(s)
}

func (b *Tab) Reload(t testing.TB) { t.Helper(); b.cmd(t, map[string]any{"cmd": "reload"}) }

// ConsoleErrors are the console errors and uncaught page errors logged so far.
func (b *Tab) ConsoleErrors(t testing.TB) []string {
	t.Helper()
	var s []string
	json.Unmarshal(b.cmd(t, map[string]any{"cmd": "errors"}).Value, &s)
	return s
}

// DragStart presses the mouse on the middle of sel. DragMove moves it to dx, dy from the press point in steps, one animation frame each.
// DragEnd releases it. The three are one drag, so a test can act between the moves. Mouse only: use it on the tablet.
func (b *Tab) DragStart(t testing.TB, sel string) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "dragstart", "sel": sel})
}

func (b *Tab) DragMove(t testing.TB, dx, dy int) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "dragmove", "dx": dx, "dy": dy})
}

func (b *Tab) DragEnd(t testing.TB) { t.Helper(); b.cmd(t, map[string]any{"cmd": "dragend"}) }

// Swipe is a touch swipe on the middle of sel, dx pixels sideways (negative is left), sent as touchstart and touchend events. Phone only.
func (b *Tab) Swipe(t testing.TB, sel string, dx int) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "swipe", "sel": sel, "dx": dx})
}

// Clock moves the tab's clock forward by d, as a jump: the page's timers due in it fire once. Only a tab from OpenClocked or OpenURLClocked has one.
func (b *Tab) Clock(t testing.TB, d time.Duration) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "clock", "ms": d.Milliseconds()})
}

// FrameEval evaluates a JS expression in the first frame whose URL contains match (a sandboxed mockup frame) and decodes the result into v.
func (b *Tab) FrameEval(t testing.TB, match, expr string, v any) {
	t.Helper()
	if err := json.Unmarshal(b.cmd(t, map[string]any{"cmd": "frameeval", "match": match, "expr": expr}).Value, v); err != nil {
		t.Fatalf("frame eval %s: %v", expr, err)
	}
}

// Scheme sets the system colour scheme, "light" or "dark", of the page and its frames.
func (b *Tab) Scheme(t testing.TB, scheme string) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "scheme", "scheme": scheme})
}

// Open loads url in this tab; the context, its cookies and its virtual authenticator stay.
func (b *Tab) Open(t testing.TB, url string) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "open", "url": url})
}

// WebAuthn gives the tab a virtual authenticator that approves every passkey ceremony. Chromium only: page.Main(m, page.Chromium).
func (b *Tab) WebAuthn(t testing.TB) { t.Helper(); b.cmd(t, map[string]any{"cmd": "webauthn"}) }

// InitScript adds a script that runs before the page's own scripts on every load from now on; call Reload for it to take effect.
func (b *Tab) InitScript(t testing.TB, script string) {
	t.Helper()
	b.cmd(t, map[string]any{"cmd": "initscript", "script": script})
}

// Requests is every URL the browser asked for since the tab opened, the page's own included.
func (b *Tab) Requests(t testing.TB) []string {
	t.Helper()
	var urls []string
	r := b.cmd(t, map[string]any{"cmd": "requests"})
	if err := json.Unmarshal(r.Value, &urls); err != nil {
		t.Fatalf("requests: %v", err)
	}
	return urls
}

// Shot saves a PNG under /t/page-artifacts/<test>/<name>.png in the box when OPTEST_SHOTS=1.
func (b *Tab) Shot(t testing.TB, name string) {
	t.Helper()
	if os.Getenv("OPTEST_SHOTS") != "1" {
		return
	}
	b.cmd(t, map[string]any{"cmd": "shot", "name": name})
}

// WaitGone waits until no element matches sel.
func (b *Tab) WaitGone(t testing.TB, sel string) {
	t.Helper()
	b.Wait(t, "(s) => !document.querySelector(s)", sel)
}

// JS encodes v as a JSON literal for embedding in a JS expression.
func JS(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// SetStorage sets localStorage[key] = val in the tab.
func (b *Tab) SetStorage(t testing.TB, key, val string) {
	t.Helper()
	b.Eval(t, "(localStorage.setItem("+JS(key)+", "+JS(val)+"), true)", new(bool))
}

// OpenPane sets op-page-open to [id], reloads, taps the card head on the phone, waits for the
// pane's .mark element, and returns the pane CSS selector.
func (b *Tab) OpenPane(t testing.TB, id string) string {
	t.Helper()
	b.OpenPanes(t, id)
	pane := `.pane[data-sid="` + id + `"]`
	if b.view.Touch {
		b.Tap(t, `.card[data-sid="`+id+`"] .chead`)
		pane = ".pane"
	}
	b.WaitSel(t, pane+" .mark")
	return pane
}

// OpenPanes saves ids as op-page-open in localStorage, reloads, waits for each pane (tablet) or
// card (phone), and waits until layout settles.
func (b *Tab) OpenPanes(t testing.TB, ids ...string) {
	t.Helper()
	b.SetStorage(t, "op-page-open", JS(ids))
	b.Reload(t)
	sel := ".pane"
	if b.view.Touch {
		sel = ".card"
	}
	for _, id := range ids {
		b.WaitSel(t, sel+`[data-sid="`+id+`"]`)
	}
	b.Settled(t)
}

// Close ends the tab's browser context now. A test that reopens the page several times closes the old tab first: each context is a
// web process with dozens of threads, and a worker container allows 2048 processes and threads in all. A second close, at cleanup, is harmless.
func (b *Tab) Close() { drv.do(map[string]any{"cmd": "close", "tab": b.id}) }

// MacHost installs the macOS host stub for the next load and records posts in window.__hostPosts.
// A solo ref makes it the host of a single-session window.
func (b *Tab) MacHost(t testing.TB, solo ...string) {
	t.Helper()
	soloJS := ""
	if len(solo) > 0 {
		soloJS = "window.opHost.solo = " + JS(solo[0]) + ";"
	}
	b.InitScript(t, `
		window.opHost = {platform: "macos", version: 4};`+soloJS+`
		window.webkit = {messageHandlers: {opHost: {
			postMessage: m => (window.__hostPosts = window.__hostPosts || []).push(m)
		}}};`)
}

// IOSHost installs the iOS host stub for the next load and records posts in window.__hostPosts. voice true adds the host's voice flag.
func (b *Tab) IOSHost(t testing.TB, voice ...bool) {
	t.Helper()
	voiceFlag := ""
	if len(voice) > 0 && voice[0] {
		voiceFlag = ", voice: true"
	}
	b.InitScript(t, `
		Object.defineProperty(window, "opHost", {value: Object.freeze({platform: "ios", version: 1`+voiceFlag+`})});
		window.webkit = {messageHandlers: {opHost: {
			postMessage: m => (window.__hostPosts = window.__hostPosts || []).push(m)
		}}};`)
}
