# How the page is tested

The page suite proves that the page drives op correctly, shows op's state correctly, and that its pure-frontend behaviour works. It never
tests functionality: the CLI suite does ([`testing.md`](testing.md)).

## 1. What a page test is

A user story in a real browser against real op. The CLI sets the state (`fx`, unique names from `fx.Unique`), the browser checks the display and
performs the UI action, and a CLI verb confirms the result. No canned frames, no stub node, no private API, no assertion on reply text (the
stand-in is the model). `op1` of the fixture runs `--page`, plain HTTP on loopback.

## 2. The two views

`e2e/page/views.go` is the only place with a viewport: **phone** 466x678, touch, DPR 3 (a small phone viewport, unverified against hardware) and
**tablet** 1280x800, mouse. `page.Views(t, fn)` runs the body as subtests `phone` and `tablet`, in parallel. A mouse-only test returns early on the
phone with `if !v.IsTablet() { return }` and a comment. No test runs at the 640 px boundary.

## 3. The library and its rules

`e2e/page` (`Main`, `Views`, `Open`, `Tab` commands, `driver.js`); reference: [`e2e/page/README.md`](../e2e/page/README.md). Rules, checked by
`go run ./e2e/lint`: header `// feature: <id>` (the repo keeps no separate id list) and `// cli:`, no `t.Skip`, no sleep over 100 ms (use `fx.Eventually` or wait on a DOM condition), no viewport literal, no `os/exec` import, no browser launch in a
test, no `Chromium` outside `serial/passkey`, and fewer page tests than CLI tests. A command a test needs goes at the end of `driver.js` and `tab.go` with a line in the README.

## 4. Running

```
go run ./e2e/cmd/optest run --pkg ./e2e/page/...            # the whole page set
go run ./e2e/cmd/optest run --pkg ./e2e/page/pane --run TestPaneCancel
```

`go test ./e2e/page/...` on the host refuses: page tests run in the box only. Packages: `shell` (tree, nodes, topics, threads), `pane` (head, menu,
send, transcript, terminal, start, mockup, voice), `frontend` (layout, keys, settings, help, markdown, compose), `serial/ops`, `serial/passkey`.

## 5. The serial phase

`--full` includes every page package (in place, unless [the page rule](testing.md#2-how-to-run) leaves them out). In box mode (and in-place sequential fallback), order is CLI packages, then page packages
(at most 2 at once in the box), then files headed `// order: last` alone, then `e2e/page/serial/*` one at a time. In place with `--lanes >= 2` and `MemAvailable >= 5.0 GiB`, CLI and parallel page packages run concurrently on separate lanes capped at 2 CLI + 2 page (4 lanes total, each its own fixture, see [testing.md](testing.md#2-how-to-run)), followed by `// order: last` and `e2e/page/serial/*` on Lane 1. Destructive tests (Clear ended, node-wide
counts, adding a passkey, sign-out) live under `serial/`; elsewhere assert on your own rows only and never take `op2`/`op3` down or restart `op1`.

## 6. The box and the images

One box per run (in place, a worker uses the browsers of its image instead: `PLAYWRIGHT_BROWSERS_PATH`, default `/opt/pw-browsers`). A run that selects a page package builds `optest-box-browser` (the box plus Node, `playwright-core`, WebKit and pinned fonts,
`e2e/image/Browser.Containerfile`); a CLI-only run never does. One WebKit per package, a fresh context per test, at most 2 browsers at once in the box; in place, parallel page packages run concurrently with CLI on up to 2 page + 2 CLI lanes (4 lanes max to stay inside the worker container's 1024 `pids.max` thread limit; 5.0 GiB available is required for 2+2, 2.0 GiB per page lane for page-only; `--lanes 1`, `--kvm` or less memory fall back to sequential execution, see [testing.md](testing.md#2-how-to-run)).
`box smoke --browser --place apple` works, but its peak memory is about 4x docker's: run page packages on docker.

## 7. Chromium and the three passkey tests

WebKit headless cannot do WebAuthn, so `serial/passkey` (`TestAddDevice`, `TestPasskeySignIn`, `TestAskCard`) calls `page.Main(m, page.Chromium)` and uses a CDP
virtual authenticator (`tab.WebAuthn`). The runner builds the extra image `optest-box-browser-chromium` only for a run that selects a `passkey`
package. The page must be reached as `localhost` (a relying-party id cannot be an IP).

## 8. Page-only features

- The `changes` stream, mockup renew and close, and voice provider choice are not built as CLI verbs; tests assert the display only.
- The browser **Allow** on an ask card verifies the passkey assertion in the page server and calls `AnswerAsk` directly (`internal/page/asks.go`); a CLI verb confirms the result.
- The CSS (`max-width:640px`) and JS (`clientWidth < 640`) disagree about the phone boundary; this boundary is untested.

## 9. Not tested

Real mobile devices: safe areas, the on-screen keyboard, real zoom and hardware viewports. Emulated touch proves the layout, not the device. Real microphone
audio (a `getUserMedia` stub stands in). The Tailscale HTTPS page (the wire set covers the channel).

## 10. How to add a page test

1. Copy a neighbour in the right package (`shell`, `pane`, `frontend`, or `serial/` if it is destructive). Start with `// feature: <ids>` and `// cli: <verbs>`.
2. `page.Views(t, func(t *testing.T, v *page.View) { ... })`: set state with `n.Op(...)` and a `fx.Unique` name, `tab := v.Open(t)`, wait on the DOM,
   act, then confirm with a CLI verb.
3. `go run ./e2e/lint`.
4. **See it fail once**: flip one CLI-side assertion, run `go run ./e2e/cmd/optest run --pkg ./e2e/page/<pkg> --run TestXxx`, see `FAIL`, revert, see pass.
5. A flake is a bug in the test, never retried to green: rerun a red test by name three times, and review it for timer waits, fixed sleeps and races.
