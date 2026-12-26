# e2e/page: the page test library

Page tests run in the box only: `go run ./e2e/cmd/optest run --pkg ./e2e/page/<pkg>`. `go test` on the host fails in `Main`.

```go
func TestMain(m *testing.M) { page.Main(m) }            // needs OPTEST_BROWSER; starts the one driver

page.Views(t, func(t *testing.T, v *page.View) {         // subtests phone and tablet, parallel
    tab := v.Open(t)                                     // fresh context at the view, op1's page loaded, #ws present
    tab.WaitText(t, ".nodes", "op1")                      // Wait, WaitSel, WaitText: DOM predicates, never a sleep
    tab.Tap(sel) / Click / Fill / Press                  // Tap is touch on the phone, click on the tablet
    tab.Text(sel) / Count(sel) / Eval(expr, &v) / Title() / Reload() / ConsoleErrors()
})
```

Waits and frames: `tab.Wait` polls on animation frames, so it sees what was painted. `tab.WaitSel` (element presence)
and `tab.Settled` poll on a timer instead (50 ms), because presence and layout settle are DOM state a page with no
frames must still reach. `tab.WaitTimer` is `Wait` with timer polling, for a predicate that must be read without a
frame. `tab.Tap`/`Click`/`Press` are plain Playwright actionability: no forced retry. The page mirrors this split:
`layout()` marks a pass painted on the second frame, but a 1 s timer fallback runs the same paint work and marks it
painted when no frame comes, only after the work succeeds; the store flushes subscribers on a frame, with the same
1 s timer fallback. A headless page under load produces no frames, so a test that needs frames must not rely on
`Wait` alone.

A failed command fails the test with the path of a screenshot and the DOM, under `/t/page-artifacts/<test>/` in the box.

Guide: [docs/testing-page.md](../../docs/testing-page.md). Rules: the state is set and confirmed with CLI verbs through `fx`; the display is read from the DOM; unique names
from `fx.Name`; no viewport literal, no browser launch, no sleep and no skip in a test; the views are in `views.go` only. A command a test needs
goes at the end of `driver.js` and `tab.go`, with a line here.

Phone and panes (story 09): a saved open pane is set with `Eval` on `localStorage` key `op-page-open` (a JSON array of `node/name`) then `Reload`. On the phone the session shows as a card (`.card[data-sid]`); tap it to zoom to its pane, which has no `data-sid`. Cancel is `[data-act="cancel"]` in the action slot (the head on the phone, the bar on the tablet), not in the pane menu. The state indicator is `.mark[data-state]`. No new driver command was needed: Playwright's touch `tap` reached everything.

Drag (story 11, tablet only): `tab.DragStart(sel)`, `tab.DragMove(dx, dy)`, `tab.DragEnd()` are one mouse drag in three calls, reading the box again each frame; act between the moves. A test that needs a mouse returns on the phone with `if !v.IsTablet() { return }` and a comment saying why.

Swipe (story 15, phone only): `tab.Swipe(sel, dx)` dispatches touchstart and touchend on the element (Playwright has no touch drag); negative dx swipes left.

Double click (story 37, tablet only): `tab.DblClick(sel)` is a mouse double click. `tab.Press(sel, "Alt+ArrowDown")` focuses sel and sends the chord.

Mockup frames (story 31): `tab.FrameEval(match, expr, &v)` evaluates in the first frame whose URL contains match (the mockup frame is sandboxed and cross-site, so only the driver reads it). `tab.Scheme("dark")` sets the system colour scheme of the page and its frames; a mockup follows it, not the page's own theme setting.

Init script (story 32): `tab.InitScript(script)` adds JS that runs before the page's scripts on every later load; follow it with `Reload`. Used to stand in for the microphone (`getUserMedia`) that headless WebKit lacks.
`tab.MacHost(t)` installs the macOS host stub for the next `Reload` and records messages in `window.__hostPosts`.
`tab.IOSHost(t)` does the same for the iOS host; `tab.IOSHost(t, true)` adds `voice: true` to `window.opHost`.

Chromium (story 34): `page.Main(m, page.Chromium)` launches Chromium instead of WebKit, and the runner builds the Chromium image for it. Only `e2e/page/serial/passkey` may use it (lint fails the identifier `Chromium` anywhere else). `tab.WebAuthn(t)` adds a virtual authenticator over CDP that approves every ceremony. `v.OpenURL(t, url)` is a fresh context at the view that loads url and does not wait for `#ws` (a device link); `v.OpenURLClocked` is the same with the browser clock installed for `tab.Clock`. A passkey's relying-party id must be a domain: open the link as `http://localhost:<page port>` (`op owner passkey --base`).
Requests (story 42): `tab.Requests()` is every URL the tab asked for since it opened, to count requests to a host that must not be reached.

Screenshots: `tab.Shot(t, name)` is a no-op unless `OPTEST_SHOTS=1` is set (in-place runs only; box mode does not forward `OPTEST_SHOTS`); when enabled, it saves `<OPTEST_ROOT>/page-artifacts/<test>/<name>.png` without an assertion.
`tab.WaitGone(t, sel)` waits until no element matches the selector.
