# Native operator app for macOS and iOS: design

Status: lab experiment on branch `experiment/native-macos-ios-app`. Not for merge. Prototype in `apps/native/`.

## 0. Scope, in one paragraph

The app is a **client only**: the owner's control surface for the mesh, the page in native form: the chief's own page in a `WKWebView`, with native extras around it (terminal, notifications, Live Activities, menu bar, lock). It joins the tailnet so it can reach a node, then speaks that node's **page API** (HTTP sign-in, then `/ws` frames, contract `docs/app-api.json`). With it the owner sees sessions, reads output, sends messages, answers questions, denies asks (and, once §1.5 is built, allows them), and attaches terminals. It runs no jobs, starts no workers and hosts no sessions. It holds no node role and never speaks the node wire (port 7180), though its device may reach it (D4, §1.3).

This departs from DESIGN.md §11 on purpose. That section's "future native app" is a web view around the page compiled with `gomobile`. The owner first asked for a green-field native design, and the app now shows the chief's page in a web view with native extras; this document drops the Go-on-device and keeps the one thing that section got right: the app is its own tailnet device of the owner.

Cut to the bone, the order is:
- **MVP**: §5.1.
- **Then**: identity and approvals, §1.4 to §1.6.
- **Then**: extras, §5.3.

---

## 1. Tailnet identity

### 1.1 What is true today (read from the code)

| Fact | Where | Consequence for a phone |
|---|---|---|
| Tags are `tag:op` (nodes), `tag:op-chief` (chief node), `tag:op-worker` (worker containers and VMs). The suggested policy lets `autogroup:admin` reach `tag:op*:*`. | `internal/cli/setup/setup.go`, `INSTALL-PROMPT.md` | A phone that runs the Tailscale app as the owner (untagged, admin) reaches every op port today, 7180 included. |
| On 7180, a hello from an **untagged** device is believed for `chief`, `operator`, `lead` and `chief_node`. | `internal/authz/message.go` `ApplyPeerClaim` | Any client on that phone that speaks the node wire is a peer chief: it gets `project.put`, `container.run rm destroy`, `grant.put` and `service.put` with no login (SECURITY-MODEL.md, accepted risk). With `chief_node` it can open a shell on a container node. **The app must never be an untagged device that can reach 7180.** The owner's own untagged phone reaching it is accepted, with no change: the passkey is the lock (F3, §5.4). |
| A host or chief node caps a `chief` stamp from any tagged device except `tag:op-chief`. A **container node** caps only `tag:op-worker`: it believes `chief` from *any* other tag. The docs say "from a `tag:op` device"; the code says `len(c.Tags) > 0 && !onContainer`. | `message.go` line `capped && !onContainer` | A new tag is capped on host and chief nodes for free. On container nodes it is not capped until the check becomes an exact `tag:op` match (D5, §1.8, item 1). Under D4's full reach nothing else guards it until then (F1, §5.4). |
| op rates any tagged device that is neither `tag:op-worker` nor `tag:op-chief` as a pinned host node (`Caller.HostNode`). A host node's own calls with no session reach `config.pull`, `credential.get`, `credential.put`, `mcp.relay.*`, `topic.record`, `topic.audit.record` and `login.begin` kind `peer`. The chief answers `config.pull` with the configuration bundle, secret values included. | `internal/protocol/protocol.go` `HostNode`, `internal/authz/roles.go`, `internal/fleet/service.go` `pull` | Until `HostNode` is an exact `tag:op` match (D5), a client on a `tag:op-human` device that speaks 7180 to the chief gets its secrets (F1, §5.4). |
| op treats every `op-*` device as a node (`mesh.DevicePrefix`). | `internal/mesh/config.go`, `stamp.go`, `forward.go` | The app's hostname **must not** start with `op-`. |
| Page tailnet sign-in, `require` mode, admits only an *untagged*, not-shared-in device whose login is the owner login and whose name is listed. | `internal/authz/tailnetpage.go` | A tagged app device is refused (403) until the rule learns the new tag. |
| The passkey cookie `op_page_s` is `HMAC(page-session-key, label)`: **one value for every signed-in browser**, valid a year, and revocable only by deleting the store secret, which signs out every device. | `internal/page/signin.go` | Copying it to a phone gives a credential that cannot be revoked per device and leaks the same value as every other browser. The app needs its own credential. Per-browser revocable cookies are filed for later (F2). |
| A WebAuthn passkey binds to the rpID `<node>.<tailnet>.ts.net` and an origin with port `:8443`. | `internal/page/hostpolicy.go`, `owner/webauthn.go` | Native `ASAuthorization` passkeys need associated domains (`apple-app-site-association` served on the rpID and fetched by Apple's CDN, which cannot reach a tailnet name) and send an origin with no port. **An in-app passkey ceremony against today's page does not work.** The tap stays in a browser (§1.4). |
| A host node without the owner's proof gets it by `login.begin` kind `peer`: the chief serves a flow at `/login/<code>` on the page's tailnet HTTPS address, the owner opens it in a browser and taps the passkey, and `login.wait` hands the credential only to the device that began the flow. | `internal/owner/flow.go` `BeginPeerLogin`, `WaitPeerFlow`; SECURITY-MODEL.md, the owner relay | The established browser flow. The app's pairing reuses it (§1.4, D1). |
| The page relays a fixed list of methods and terminal controls, rebuilds every frame from its own params type, and checks `Origin` on `/ws`. | `internal/page/relay.go`, `docs/app-api.json` | This is a good door for the app: the page already decides what a browser may do, and the app inherits it unchanged. |

### 1.2 How the app reaches the tailnet

| Option | What it is | For | Against |
|---|---|---|---|
| **A. The Tailscale app** (system VPN) | The owner runs Tailscale for iOS or macOS. The op app uses plain `URLSession` to `https://<chief>.<tailnet>.ts.net:8443`. | No code; works today; background-friendly. | The device is the owner's *untagged admin device*, which reaches 7180 as a believed chief (§1.1), and it fails page `require` mode only if not listed. iOS has one VPN at a time. The identity is "the owner's phone", not "the operator app". |
| **B. Embedded userspace tailnet** (`apps/native/tsnet-bridge` → `OperatorTSNet.xcframework`) | The app links a small Go `c-archive` around `tailscale.com/tsnet` (already in repo `go.mod`) and runs its own `human-<label>` node in-process. It dials through an authenticated `127.0.0.1:0` HTTP CONNECT proxy (per-launch random 32-byte Basic credentials, 407 on unauthenticated requests) that `TailnetURLSessionFactory` wires into `URLSessionConfiguration` (`Network.ProxyConfiguration` + `URLSessionTaskDelegate` 407 handler). | The app is its **own device** with its own `tag:op-human` tag, ACL and revocation. No VPN profile, no system Tailscale required, and no conflict with the owner's other VPN. The app's reach is the app, not the phone. | Larger binary and +30 to 50 MB memory. Cold start takes 1 to 3 s to come up. It works only while the app runs: there is no background socket. Requires running `apps/native/scripts/build-tsnet.sh --apple` on macOS before Xcode builds. |
| C. Own Network Extension | A packet tunnel provider embedding Tailscale. | Runs in the background. | The VPN slot conflict again, a NE entitlement, App Review weight, and the 50 MB NE memory cap. It buys nothing over A for a foreground client. |

**Decision:** **A for the MVP** (zero code, dev and lab), **B as the target**. The app is a foreground tool: the owner opens it, acts and leaves. Nothing runs in the background: no socket; only the chief's Apple push reaches a closed app (D6, §3.5). Option C is rejected.

The transport seam (§4.2) makes A and B the same to the app. Both are a `URLSession`; B's session is built from the embedded node's proxy configuration.

**The web workspace.** On Mac, iPhone and iPad the main window shows the chief's own page in one `WKWebView`; there is no other workspace unless **Use new native UI** is on (iPhone and iPad only, §3.7). It is signed in already: on the tailnet the web view's data store uses the bridge's chief-pinned CONNECT proxy, so the chief admits the app's own node as it admits `MeshStore`'s `/ws`; a dev page gets the app's `op_page` cookie. Navigation is locked to the chief's origin: other `http(s)` links and `target=_blank` open in the default browser, anything else is refused. The page sees only `window.opHost = {platform:"macos", version:4}` and may post three messages (a solo window also gets `solo:"<node>/<session>"`, or `solo:"mockup:<id>"` / `solo:"file:<id>"` for a preview), `themeChanged`, `openWindow` and `terminalSlots`, honoured only from the chief's main frame; the host exposes no shell, file or secret access. Of capture it grants only the microphone, only to the chief's main frame, for the page's voice button (Mac, iPhone and iPad); the camera and other origins are refused, and a spoken reply plays without a second tap. In the host, a live terminal pane is an empty slot: the page posts each slot's rect (`terminalSlots`, with `occluded` while a menu, panel or zoom is up, and a slot under the ask bar posted at 0×0), and a SwiftUI overlay draws the §2 SwiftTerm view over it. A slot whose session the app has not read yet shows the connection state and Retry, never an empty box. On iPhone and iPad the same page fills the main window edge to edge, with no navigation bar, and ends at the on-screen keyboard so the composer stays above it; the web view drops WebKit's form bar (‹ › Done) over the keyboard, and a tap outside the box closes it. The app's Settings sheet opens from the "iOS App Settings" row at the top of the page's own gear drawer, which posts `openSettings`; on a phone in landscape, or with a trailing safe-area strip at least 44 pt wide (a foldable in portrait), a rail in that strip holds, centred in it (at its bottom, right above the on-screen keyboard while it shows), Settings while the page says no usable message box shows (it dispatches `op-host-compose` `"settings"`, which opens the page's Settings drawer; the page hides its own gear under `data-rail`), else a primary button above Attach, with Back on top while a pane is zoomed and the on-screen keyboard is down (it sits at the top of the rail, 180 pt down in a portrait strip to clear the clock and Wi-Fi; it dispatches `"back"`, and the page zooms out as Esc does), and the app marks the page `<html data-rail>` so its message boxes drop all their own buttons. The primary button is the microphone while the box is empty and offers dictation, or while dictation records (crimson, amber halo, pulsing) or transcribes (dimmed); else Send. With the on-screen keyboard up the rail drops the microphone while idle, so the rail stays short. At 640 px wide or less the page keeps only its top bar's back row, with the gear on it in a session. The page sees `window.opHost = {platform:"ios", version:1, voice:true, pulse:true}` (`pulse` is a capability flag: `version` 2 and up means a host that draws terminals), so it draws its own terminal and chat; of its posts the app acts only on `composer` (sent while the rail is up), `voice` (dictation and read-aloud on the device) and `openSettings` (the drawer's "iOS App Settings" row), all documented in docs/APPS.md, honoured only from the chief's main frame; Send, Attach, the microphone, Settings and Back reach it one way only, as the document event `op-host-compose` (`detail` `"send"`, `"attach"`, `"dictate"`, `"settings"` or `"back"`, or a mode: `"pulse"`, `"workspace"`, `"triage"` or `"mesh"`, from the cover-screen capsule of Pulse, Workspace, Triage and Mesh above Settings in portrait, which marks the mode the last `composer` post named); the first three act on the composer in use (docs/APPS.md). Navigation follows the same rule (other links open in Safari), a notification tap or `opapp://` link sets the page's `#s=` route once it has loaded, and a locked app unmounts the web view. Until the page has loaded, the iPhone and iPad window shows a startup screen: ◆ Operator on the dark Atelier backdrop and the stage ("Connecting to tailnet…", "Starting local proxy…", "Loading workspace…"). A pending Tailscale sign-in says "Sign in to Tailscale" with **Open Settings**; a proxy that cannot be had shows its reason with **Open Settings** and moves on when the tailnet does; a failed page load shows its reason with **Retry**, which loads the page again, and **Open Settings**. Once the page has loaded, Settings opens from its gear drawer (on the rail, the drawer opens from the rail's Settings). While the on-screen keyboard is down, an iPhone button, **Switch to Native UI**, turns **Use new native UI** (§3.7) on in one tap: at the top of the rail's centred buttons while the rail shows, else alone at the trailing edge, centred, over the page, the startup screen or "No page to load from".

### 1.3 The identity: `tag:op-human` (decided, D4)

A new tag, `tag:op-human`, for the owner's devices. The name is the one the chief proposed. It says what it is and stays out of the `op` role names (`operator` is already a role). Properties:

- **Full reach (D4).** The owner's devices reach every op node on every port, not only the chief's page. 7180 is included.
- **Not a role, once D5 lands.** op must rate it as nothing more than a peer `worker` on 7180: never `chief`, `lead`, `chief_node` or a host node. Today's code does not do that yet (§1.1). That is D5 (§1.8, item 1), and the D4 rule should be applied only after D5 ships.
- **Not an op node.** Its hostname is `human-<label>` (for example `human-iphone`), never `op-…`. `mesh.peers`, the `nodes` list and Protocol Zero never see it.
- **Owned by the admin.** `tagOwners` makes only `autogroup:admin` able to apply it, so the tag itself attests the owner's consent. op mints no tailnet key for it (§1.4).

Policy file additions (the owner applies them; op never writes the policy):

```jsonc
"tagOwners": {
  // existing entries unchanged
  "tag:op-human": ["autogroup:admin"]
},
"acls": [
  // existing entries unchanged
  // D4: the owner's devices reach every op node, every port.
  {"action": "accept", "src": ["tag:op-human"], "dst": ["tag:op-chief:*", "tag:op:*", "tag:op-worker:*"]}
],
"tests": [
  {"src": "tag:op-human", "accept": ["tag:op-chief:8443", "tag:op-chief:7180", "tag:op:7180", "tag:op-worker:7180"]}
]
```

No rule lets nodes reach `tag:op-human`: the app listens on nothing.

**ACL implications.**
- Nodes are untouched.
- The reach is the device's, not the app's. The app still speaks only the chief's page (8443), and the page relays to peers through `forward` as it does for a browser. With option B (§1.2) only the app's process holds the embedded node, so only the app's code has the reach. With option A (the Tailscale app) every app and process on the device has it.
- The device reaches worker containers and every node's 7180 directly. What a client there gets is §1.1: until D5, the host-node calls on any node (on the chief, `config.pull`, whose bundle carries secret values) and a believed `chief` or `lead` on container nodes. After D5, a peer `worker` and nothing more.

### 1.4 Direct tailnet admission (simplified owner direction)

The browser passkey pairing ceremony (`/app/pair`, `Op-Device` key, Secure Enclave `approve` key, signed ask-yes, and signed terminal `take`) has been **dropped** from the native app in favor of a simpler, direct model:

1. **Join once with embedded `tsnet`.** The owner mints a one-time, pre-authorized, non-ephemeral Tailscale auth key tagged `tag:op-human` in the Tailscale admin console. The app joins in-process as `human-<label>` (never `op-*`), persists `tsnet` state locally in a `0700` directory (excluded from iCloud backup), and immediately drops the auth key (never stored).
2. **Connect straight to `/ws`.** The app connects directly to `https://<chief>.<tailnet>.ts.net:8443/ws` (`PageCredential.tailnetDirect`) through its embedded `tsnet` loopback HTTP CONNECT proxy with no `Op-Device` header or cookie. The chief's tailnet HTTPS listener admits `tag:op-human` directly.
3. **Revocation is one step.** Removing `human-<label>` in the Tailscale admin console cuts off network reach immediately.

No Apple account setting is needed beyond installing the app.

### 1.5 Local App Lock

- **App lock (Face ID / Touch ID / passcode):** off by default; the device lock guards the app. Settings, Lock, **Require Touch ID / Face ID** turns it on in any build: the app then locks on open and after idle (15 minutes default, configurable in Settings). `OP_APP_LOCK=1` forces it on for testing. The app switcher always shows a blur.
- **No per-device pairing or Secure Enclave signing keys:** The app stores only its local `tsnet` node state, the chief's URL, preferences, and (for local dev nodes only) the optional `op_page` dev cookie in the Keychain (`ThisDeviceOnly`).

### 1.6 Worst case: a lost or stolen phone

| Phone state | What the attacker can do | What stops more |
|---|---|---|
| Locked | Nothing. The device key needs the device unlocked (WhenUnlocked) and, with App Lock on, the app shows nothing behind its own Face ID lock (§3.4). | The Secure Enclave, the passcode, and the app lock when on. |
| Unlocked and taken (snatched in hand), app unlocked | Read transcripts, send messages to sessions (they arrive as `op-directive` from the operator), answer and dismiss questions, cancel and stop sessions. Also answer asks yes and take and type into a terminal, with no further prompt (D2, D3). | With App Lock on, the app re-locks when it is closed or idle for the set time (15 minutes by default, configurable); then nothing works without Face ID again. With it off (the default), nothing more until the device locks. On a direct `human-<label>` device, Allow also approves a release-grant ask: at most 6 releases of clean `origin/main` builds in 12 hours, revoked with `op owner approve --release-grant --no`. |
| Anything, device lost (D4) | It cannot enrol a passkey or make a recovery code. Unlocked, a direct `human-<label>` device can approve a release grant a chief asks for (row above). Its device reaches every port of every op node, worker containers included. Until D5 ships, a 7180 client on it is a host node to every node (on the chief, `config.pull` hands over the configuration bundle with secret values) and a believed `chief` or `lead` on container nodes. With option A any app or process on the device can be that client; with option B only the app's own process holds the tailnet, and the app speaks only the page. | D5 (§1.8, item 1): after it, a 7180 client there is a peer `worker` and nothing more. The page relay's allowlist. Revocation below, step 1 first. |

**Revocation**, in the order the owner would do it:
1. Tailscale admin console: remove the `human-iphone` device. The network path is gone at once, to every node and every port, and the device cannot reconnect. Under D4's full reach this is the step that matters: do it first.
2. `op page apps rm <id>` on the chief. The device key and the `approve` key are refused even if the device came back.
3. Find My: erase the device.

4. If the device could have spoken 7180 before D5 shipped (option A, or a Mac), rotate the secrets the chief's `config.pull` bundle carries (`op secret`).
Tagged devices have key expiry off by default. The owner should turn key expiry **on** for `human-*` devices (in the admin console, per device), so a forgotten phone falls off the tailnet by itself.

Compare with the status quo. Today, the owner's phone with the Tailscale app is an untagged admin device that can reach every op port and is believed as `chief` everywhere, and the page cookie it holds is the same value as every browser's. D4 gives `tag:op-human` the same network reach. It is narrower in what nodes believe, but only once D5 ships: then a 7180 client there is a peer `worker` on every node. Until then it is no narrower than today. The op credentials (§1.5) are per device and revocable in every case.

### 1.7 The MVP, before any op change

- **Dev and lab:** option A (the Tailscale app, or a LAN dev node). Sign in with the **key link** (`op page link` → `?key=` → cookie `op_page`). This works on a node without HTTPS, or without a passkey. Built and tested in the prototype (`PageSignIn`).
- **The owner's live chief** (HTTPS and a passkey): the key is refused there, and the passkey cookie cannot be obtained natively (§1.1). So the live chief needs the pairing in §1.4 before the app can use it. That is the first op change to make (D1, decided).

### 1.8 Changes op would need (Go side; not in this experiment)

1. **Exact `tag:op` for node rights (D5, decided).** In `ApplyPeerClaim`, believe `chief`/`lead` on a container node only from `tag:op`, as the comment and SECURITY-MODEL.md already say. Make `Caller.HostNode` an exact `tag:op` match too, so no other tag gets the host-node calls (`config.pull` with secret values). `tag:op-human` and unknown tags are then a peer `worker` everywhere. It must ship before the D4 ACL is applied. The fix lands on `main` through that issue, not on this branch.
2. **Tag constant, page admission and pairing eligibility.** Add `tag:op-human`. `TailnetAdmit` admits a listed `tag:op-human` device as well as the untagged owner login. `AppPairAdmit` decides who may pair: a `tag:op-human` device named `human-<label>`, or (decision B) the owner'"'"'s untagged, listed device.
3. **Pairing on the peer-login flow:** `/app/pair` (begin, as `login.begin` kind `peer`, from a caller `AppPairAdmit` admits) and `/app/pair/<flow>` (wait, as `login.wait`), a finish that issues a device key in place of a login, the `/ws` upgrade by device key, `app-devices.json`, `op page apps [rm]`. The passkey ceremony and the flow screen are the existing ones.
4. **`/app/asks/<id>`:** an ask's yes by the `approve` key (D2, decided), except a release-grant ask.
5. **Terminal `take` by a paired device carries an `approve` signature** (D3, decided), made under the app's session unlock with no prompt per take. Enforced in the relay, not in the app.
6. **APNs notifier** (D6): the chief pushes the notification title and body text to Apple with the `.p8` kept as the secret `apns-key`; the app registers its token over the tailnet.
7. **`docs/app-api.json`** gains nothing: the relayed methods are unchanged. The new routes are HTTP, beside `/signin`.

---

## 2. Terminal rendering

The page draws terminals with xterm.js. The app needs a native emulator that draws the node's `terminal` byte stream, sends keys, and follows the node's grid size.

| | SwiftTerm | libghostty | xterm.js in a `WKWebView` | Write one |
|---|---|---|---|---|
| Platforms | iOS, macOS (UIKit and AppKit views), plus headless on Linux | macOS solid (the Ghostty app); iOS and the embedding API less settled | all | – |
| Integration | SwiftPM, pure Swift. `TerminalView` plus `TerminalViewDelegate`: `feed(byteArray:)` in, `send(source:data:)` out | C API from a Zig build. Needs the Zig toolchain in the app build and a Swift wrapper | a web view, a JS bridge and base64 both ways | – |
| Rendering | CoreGraphics, or optional Metal | Metal, best in class | DOM or WebGL in a web process | – |
| VT coverage | Broad: xterm, 256 and true colour, mouse, bracketed paste, Kitty keyboard and graphics, sixel | Broadest and most exact | Broad | – |
| iOS input | Built-in accessory bar (esc, ctrl, tab, arrows), hardware keyboard, IME | Up to the host | Web text input, weak on iOS | – |
| Accessibility | `UIAccessibilityReadingContent` and a macOS accessibility service | Host's job | DOM, partial | – |
| Licence | MIT | MIT | MIT | – |
| Risk | API moving: 1.99.x is the 2.0 API (no `getTerminal()`) | Embedding maturity, a build-chain cost, iOS readiness | Two runtimes, the web's input on iOS, and it is what we are replacing | Years |

**Pick: SwiftTerm, pinned to an exact version** (`1.99.5`, the version whose source the prototype was written against). It is the only one that is native on both platforms today with one dependency and no second toolchain. It is used in shipping SSH clients, and its delegate maps onto the page's terminal frames one to one.

In the Mac web workspace (§1.2) the same view sits over the page's terminal slot, behind `NativeTerminalSurface`. Keep the door open for **libghostty**. `TerminalPane` is the only file that imports SwiftTerm. Its controller speaks `TerminalChannel` (bytes, `attached`, `size`, `input`, exit), so a `GhosttySurface` view can replace `TerminalHost` without touching the core. Revisit when libghostty ships a stable embedding API and iOS support.

How the pane keeps the page's rules (`TerminalPane.swift`):
- **The node owns the grid.** The pane measures what fits its slot and sends `resize`: the first size at once, then one resize when a window or divider drag pauses for 100 ms, never one per frame. While the slot shrinks, the view keeps the node's grid, drawn from the top left and clipped, until the node answers the new size. A font size change (Terminal text, or a page zoom) resizes at once. It sends `unsize` when the slot is too small to count (under 20×5, a tile). It draws the grid the node's `size` event names, **centred**, by sizing the SwiftTerm view to that many cells. It never calls `resize(cols:rows:)` on the view, because that does a soft reset.
- **Input.** On `attached` the pane sends `take`, and keys flow only while the node says `input: on`. `take` carries an `approve` signature made under the app's session unlock (D3), with no prompt.
- **Output policy, as on the page.** It never sets a title from the output, has no OSC 52 clipboard, ignores OSC 8 (explicit) links, and opens only plain http(s) URLs.
- **Exit.** `Exited (code n)` or `Exited (reason)` from the stream's result. `Detached` when the stream ends without one.
- **Leaving.** In native views only Chat sends `detach`, which returns a chat session to its headless harness. In the web workspace the page dropping the pane (Chat, closing it) does too. Closing a window or a split-workspace pane, opening another session into the focused pane, changing the sidebar selection, a quit or a remount ends the stream without it: the session stays `attached` with its tool running, and the next Terminal view rejoins it.

---

## 3. Native UI

### 3.1 Principles
- **The inbox is the product.** Most visits are "something needs me": a question, an ask, a stall. The first screen is that list, each item answerable in place.
- **The thumb owns the bottom.** Primary actions sit in the thumb's reach: on the iOS rail, centred on the right edge with the microphone first. The composer and a pinned question sit at the bottom of a session. Destructive actions are never the default and never under the thumb.
- **No polling.** The app follows `nodes` and one `changes` stream per online node, as the page does, and reads `ps` or `transcript` only when a change names them.

### 3.2 The page, with native extras

Unless **Use new native UI** is on (§3.7), every screen is the chief's own page (Inbox, Sessions, Workspace, chat, Quick Jump), so a change to the page reaches the app with no app release. The app adds only what a web view cannot do:
- **Terminal:** a live terminal pane is a native SwiftTerm view over the page's slot (§2).
- **Notifications, badge and haptics** (§3.5), and the **Live Activity and Dynamic Island** on iOS (§5.3): the inbox count and the oldest item, and a pinned session.
- **Lock:** Touch ID or Face ID at open and after idle (§1.5); a locked app unmounts the web view.
- **Settings, Connection and Pairing, Onboarding sheets:** the "iOS App Settings" row in the page's gear drawer, the startup screen's Open Settings on iOS, ⌘, on a Mac, or View › Connection… (⇧⌘K).
- **Not connected:** the window says "No page to load from"; Settings › Connection connects. On iPhone and iPad, a page that is not up yet shows the startup screen (§1.2).

### 3.3 iPad, Mac and wide windows

- **iPhone and iPad:** unless **Use new native UI** is on (§3.7), the page fills the main window edge to edge, with the app's Settings reached from the "iOS App Settings" row in the page's gear drawer, plus a trailing rail of Settings (opens the page's drawer) on the session list, or the microphone or Send above Attach in a session, with Back on top while a pane is zoomed and the keyboard is down, which zooms the page out as Esc does (phone landscape, or a trailing safe-area strip such as a foldable in portrait), centred in the rail with Back at its top, and at its bottom right above the keyboard while it shows (§1.2). Notification taps and `opapp://` links reach the page through `#s=`.
- **Mac:** the window's title bar is transparent above the page, and the page sends its background colour to the window. Terminal panes are native (SwiftTerm over the page's slot, hidden while a page overlay is up). A pane's ⋯ menu has **Open in window**, which opens that session alone in its own window (the page without Overview or top bar, a native terminal where it applies) with a native **Dock Back** button that returns it to the workspace through the same `#s=` route and closes the popup once the page has opened the pane. Dragging a pane header more than 24 px outside the window does the same and closes that pane in the workspace, placing the window at the drop point on its display. A mockup or file preview dragged out the same way (`openWindow` with `preview`) opens alone in its own window and leaves only this workspace; its **Dock Back**, or closing its window, returns it through the page's `#p=<preview id>` route. Native doors (notification tap, menu bar extra, ⌘1–⌘9, `opapp://`, Go › Next and Previous Session) set the selection, which the host turns into the page's `#s=<node>/<session>` route once the page has loaded (a link that arrives before then, or while locked, waits). There is no iPad session window.
- **Mac menu commands:** View › Reload Page (⌘R, the page in the window in front), Connection… (⇧⌘K) and Zoom In (⌘+ or ⌘=), Zoom Out (⌘-) and Actual Size (⌘0), which zoom the page in every workspace window from 70% to 200% in 10% steps, kept across launches, with the native terminals scaled to match; Session › Take or Release Terminal Keys (⇧⌘T); Go › ⌘1–⌘9 (topic order), Next Session (⌃.) and Previous Session (⌃,). ⌘K and ⌘N are the page's own (Quick Jump), not the app's. While a live, focused terminal has the keys it takes every ⌃ key (⌃L, ⌃C, ⌃R…) for its program. On a Mac, the terminal has Option-as-Meta.
- **Mac menu bar extra (§5.3):** the needs-you count and the first questions and asks with Open and **Go with it**, the usage windows, **Open Operator**, **Settings…** and **Quit Operator**. It is the most useful Mac extra, because questions arrive while the owner works elsewhere.

### 3.4 Window sizes

The page lays itself out by its own width, so the app has no size-class layouts, unless **Use new native UI** is on (§3.7). The Mac window has a 860×560 minimum.

**App lock (D3):** off by default; with Settings, Lock, **Require Touch ID / Face ID** on, the app asks for Face ID when it opens, and again after it has been closed or idle for a set time (15 minutes by default, configurable in Settings); until then it shows nothing. That one unlock also unlocks the `approve` key for the session (§1.5): answering asks and taking or typing in a terminal need no further prompt. The screen shows a blur in the app switcher.

### 3.5 Notifications and haptics

- **Haptics** (`.sensoryFeedback`, iOS 17 and macOS 14):

  | Moment | Feedback |
  |---|---|
  | An answer or a deny succeeds | `.success` |
  | The node refused | `.error` |
  | Send | `.impact(.light)` |
  | A new question arrives while the app is open | `.warning`, once per question |

- **While the app is closed:** **Pushover** stays op's notifier. Its links carry `<base>/#s=<node>/<session>` and open the page in the browser. `AppModel.open` already reads both that fragment and `opapp://s/<node>/<session>`. One small notify setting, an app link base, would send the tap to the app instead. Universal links are out: they need `apple-app-site-association` on a public domain.
- **In the app (D6): local notifications while it is open, and an Apple push when it is closed.** The push comes from the chief (`apns-key` secret) with the notification title and body text; in front, the app shows only its own local notification.
  - While open, the app stays current from its live streams (`nodes{follow}`, `changes`) and reads everything again on each reconnect (§4.2). It needs no server push for that.
  - A new question or ask that is not on screen raises a local notification (`UNUserNotificationCenter`, shown in front through `willPresent`), with the haptic above. Its tap opens the session.
  - On iOS the socket drops when the app goes to the background (§4.2), so nothing arrives over it until the app is opened again; the chief's Apple push (D6) is what banners a closed app. On macOS the app keeps running behind other windows and keeps notifying.
  - Later: the *Time Sensitive* level for questions, and **Go with it** and **Open** actions on the push.

### 3.6 Accessibility and text
- Colour and text: the page draws them, with its own look settings. The app's own Appearance picker (System, Light, Dark) sets the window scheme, and Terminal text sets the terminal size, which the page zoom scales.
- VoiceOver labels on the native Settings button and the iOS rail. SwiftTerm exposes the screen as reading content.

### 3.7 Native shell (iPhone and iPad, opt-in)
Settings › Appearance › **Use new native UI** (off by default, kept across launches; no Mac switch) swaps the iPhone and iPad window from the page to a native SwiftUI screen, and back, with no relaunch and no new sign-in; it reads what `MeshStore` holds and adds no wire, page API or host message: it uses `topic.ls` (with `bumped_at`), `topic.new` (with `brief` and `quote`), `topic.log`, `topic.summary`, `transcript` (with `quote`), `send` (with `topic` and `images`), `image`, `goal.ls` and `project.ls` (with `issue_url` and `chief_issue_url`), all in `docs/app-api.json`. The screen is edge to edge with no navigation or tab bar and nothing floating but a round glass **Report a problem** flag in the top right corner (at the top of a trailing status strip's free part), which stays while a composer is open, and below it a slim glass rail on the right edge (inside a trailing status strip, such as iPhone Duo's, centred on its status cluster and starting at least 8 pt below the lowest the cluster draws, its ring with the location arrow showing, Back included, so the column takes the rest of the width), its icons in monochrome system chrome with the active tab bold on a subtle circle: Pulse, Nodes, Review, Voice and a **…** menu (Quotas, Settings and, after a divider, **Switch to Web UI**), with Back on top while a Thread, Inspector, post, Activity or mockup shows. Voice opens Voice Mode in one tap, on the Thread's session, else on the assistant project, else on `chief` when none is chosen or advertised; Voice Mode's Talk, Mute, New and End sit in a rail placed as this one. **…** › **Switch to Web UI** turns **Use new native UI** off; the page's **Switch to Native UI** (§1.2) turns it back on. Content is one centred column at most 680 pt wide; in a regular-width window at least 700 pt wide (an unfolded Duo, an iPad mini) Pulse is a 340 pt sidebar beside the detail column, under the same rail.

**Backdrop.** Settings › Appearance › **Background** picks the art behind the header of each screen: None, Mesh (the default, a net of nodes), Ridge (mountains with lit peaks) or Dawn (a sun on the horizon), drawn in code, each in a light and a dark palette, and kept on the device (`display.backdrop`). It runs from the top of the window to 120 pt below the safe area and fades out; in a wide window the sidebar and the detail column each draw it. The picture is at full strength behind the status bar and in the trailing half beside the title, under the glass buttons; under the title, its secondary lines and everything below the title row a pale veil lies over it, so secondary text there keeps 3:1, and every colour of the picture keeps 7:1 under primary text. Rows that scroll up fade out under the status bar's part of the picture, so they never run through the clock. The drawings and the New Post button of the empty screens take the chosen picture's colour. The terminal, the mockup viewer, sheets and the page have none, and Reduce Transparency or Increase Contrast turns it off.
- **Pulse** shows **Needs You** first, oldest first (questions, and asks with Allow and Deny), then the **Running** section, then one card per post (a topic of this node, as the **Filter** shows), newest `bumped_at`, else `created_at`, first; there is no Chief card and never a worker session. Each card has the title, a letter avatar, its colour stable per id, with a dot for needs you, busy or stalled, a preview in plain text (inline Markdown marks dropped: the post's newest `message` row, as `<worker>: <first line>` for a worker's row; with no rows, the lead's latest line, else the post's text) and compact times (`Posted 2h`, and `Updated 4m` once bumped; `now`, `4m`, `2h`, `3d`). The title is semibold while an open post is unread on this device (never opened here, or bumped since it was read) and regular once read; a done post is never unread, so the `topic.done` bump does not mark it; opening a post from Pulse, and leaving its screen, marks it read in this device's defaults (`pulse.read`), never on the node. A done card is muted, with a `checkmark.circle` **Done** label. A card opens the Thread of its lead, or, for a `--post` post with no lead yet, the post's text with a Reply box; that reply sends `send {name: "chief", topic}`, which starts the lead with the post; the composer closes at once, the reply shows in italics under the post with a spinner and **Chief is working**, and the lead's Thread replaces the post, the reply still in italics until the lead's transcript holds it. A failed reply goes back into the composer with the error. Swiping a card from the trailing edge shows **Done** (`checkmark.circle`, green) on an open card, which runs `topic.done {id}` (never forced), or **Reopen** (`arrow.uturn.backward`, grey) on a done one, which runs `topic.reopen {id}` and marks the post read; a full swipe does nothing alone. While either runs the card is dimmed with a spinner, **Closing…** or **Reopening…**, and no swipe; a refusal (such as a container with unpushed work) leaves the card and shows **Couldn't Mark Done** (or **Couldn't Reopen**) with the node's message and hint. A **Chief** button (`person.crop.circle`) in the title row opens the chief's own Thread, whose Reply sends `send {name: "chief", text}`; the **Filter** chips under the title row pick the list, kept per window: **Active** (the default: topics not done, Needs You on top), **Unread** (open posts unread on this device), **Done** (every done topic, no time limit) or **All**; off Active, Needs You is hidden. Under the title, on Active and while live, one line greets by the time of day and says how many items need the owner. An empty list, like every other empty screen of the shell, shows a small drawing, a title and one line; in the empty detail column of a wide window, also a **New Post** button. Native Pulse keeps no archive marks on the device. It says Offline while the page connection is not live. A Needs You card leaves at the tap that answers it, returns if the call fails, and leaves when the store shows it answered elsewhere. A "Pulse" title heads the screen with Chief, Activity and `+` (New post) in one capsule and a Quotas pill at the end of its row showing the highest quota use; the Pulse, Nodes and Review titles share one position and size. `+` opens a sheet with one text box; Send closes the sheet at once and runs `topic.new {title, brief, lead: true}` (the title is the first non-empty line, cut to 80 characters); meanwhile a screen shows the text in italics with a spinner and **Chief is working**, and the new post's Thread replaces it when `topic.new` answers, unless the owner has moved elsewhere. If `topic.new` fails, that screen keeps the text, selectable, with the error under it. **Activity** lists the `message` rows of the `topic.log` of every open topic and every topic done within 7 days (`posts()`), so it covers less than Done and All, the newest 200, newest first, each with the post's title, who sent it (you, Chief, or the sender), its first line and a compact time; a row opens its post as its card does. The Quotas pill and **…** › Quotas open a sheet of each tool's windows as bars with reset times.
- **Running** (Pulse, filter **Active** only) lists what goes on outside a session's turn, from the `run` and `waiting` keys of the `ps` rows of live sessions on nodes that are up (`MeshStore.outsideWork`). The groups are **Overdue** (a declared wait past its `until`), **Running**, **Waiting on** and **Finished**, in that order, each under a heading with its count, the oldest first; an empty group has no heading, and with no items the section is absent. A row shows the command or the wait's text (two lines at most), then its age (`39m`; `39m · until 17:26`, or only `until 17:26` when the node sends no `since`; **overdue 4m**; `finished 4m ago`), the session's title and `<node>/<name>`. Commands show as they are, on one line of text; wait texts and titles drop inline Markdown marks. A row opens the session: a terminal session its terminal, any other its Thread. Ages, and a wait turning overdue, move on a 30 s clock in the app, with no new `ps` row.
- **Thread** (a card, a row, a notification, an `opapp://s/<node>/<session>` link or iPad Go › Next Session) shows the session's user and assistant messages with inline Markdown, headings, lists, quotes, rules, fenced code, tables (columns aligned as the separator row says; a cell wraps at 200 pt and a wide table scrolls sideways) and `<details>` blocks as collapsed disclosures (`<details open>` expanded, the `<summary>` as label, else Details) under a header holding the topic's title on a lead's Thread, else the session's title, the sends not yet in the transcript in italics (a new post's text and a lead-less post's reply too), a spinner with **Chief is working** last while a lead is `starting` or `busy`, and the pending question above a **Reply** pill, both below the messages. A chat always opens at its newest message. The pill expands in place into a glass composer above the keyboard; Send closes the composer at once and answers the pending question, else sends the text; a send that fails goes back into the composer; on a topic lead whose topic is not done it sends `send {name: "chief", topic, text}`, so a hibernated or ended lead wakes for it. On a lead's Thread, text whose first word is `@<worker>` (a participant's name or agent, any case) goes to that worker with `send {name}` instead, resuming it once when it has ended; it shows in italics until the post's log holds it. For a worker on another node the Thread shows the worker's answer but not the owner's question, because the app does not record a remote send in the post. The rail hides while it is open. The pill's open state lives in a shell object the Thread observes, not in a binding, because a screen pushed by `navigationDestination` is not redrawn when a binding from the shell changes. An **Inspector** button at the top shows every entry of the session: user and assistant text, each tool's name and first line, results, markers, and the streaming tail of the reply being written, with **Load earlier** while older entries exist, so the whole transcript is reachable; the rail's Back returns to the Thread. In a topic's window (a lead's Thread, its topic done or not, and a post with no lead) every message, sends not yet in the transcript included, has its sender's avatar (`thread.avatar.<initial>`): a solid circle, 28 pt and growing with the text to 40 pt, with a white letter, centred on a header line that names the sender; at accessibility text sizes the message takes the full width under that line. The letter is the first letter or digit of the sender's name: `operator` for the owner (shown as `you`), `Notice` for the node's own notices, `Terminal` for text typed in a terminal, `Chief` for a chief (also one `ps` no longer lists) or a topic's lead, else the agent, else the agent the topic recorded when `ps` no longer lists it, else the session's name, and `?` when none has a letter or digit. An external device (role `external`) always goes by the name it gives itself, even `operator`, `op`, `terminal` or a session's name. A bare `op` or `terminal` is the node's own notice or terminal; `<node>/op` and `<node>/terminal` are sessions of those names, and a bare `from_session` takes its node from `from`. Its colour is fixed for the chief and for the owner, and stable per name for the others; it is not a control. Other Threads and the Inspector have no avatars. A lead's Thread also shows, by time, the post's rows the lead never saw (`thread.part`): each worker reply and owner-worker message, with a badge (the agent, else the name; `you` for the owner) that opens that session's Inspector, `→ <worker>` when addressed to one (on a second line when both do not fit on one), the text, cut to its first 500 characters with **Show more** / **Show less** when longer, and on a reply **[...]**, which shows the turn's entries (its `entries`, read with `transcript {before, limit}`) as the Inspector draws them; the badge, **Show more** and **[...]** each take a tap in at least 44 by 44 pt.
- **Summary**: a lead's Thread asks for its topic's short lines (`topic.summary`) while it shows: again at once while a line has no text, else every 10 s, one call at a time. Until the first answer only an hourglass shows. An `ok` answer with lines puts a bar under the header, hidden while a composer is open, with a **Summary | Full thread** switch and **Regenerate** (`redo`; disabled while a line is missing). The first `ok` answer opens Summary when a line has a sender, else Full thread; after that only the switch or a sent reply, which goes to Full thread, changes the choice.
  - Each worker's report to the lead, and each message from the lead to a worker (as `Chief`), is one line under its sender's avatar and name, marked **Summary**. A tap opens the message's full text under it, read from the topic's log, and a second tap closes it; the line is disabled until that log row is loaded. The app reads the logs of open topics and of topics done within 7 days; the log of an older topic it reads only while its lead's Thread is open, and that Thread's Full thread then shows the topic's worker rows, and its card on Pulse previews the newest row, as a newer one does. op's own lines (`Merged.`, `On TestFlight.`, `Needs your check.`) are bold and open nothing. An hourglass is last while the lead or a session of the topic is `starting` or `busy`, or a line is missing.
  - `none` and `off` show the full thread under a note with a dismiss button, kept per state on the device (`summary.none.dismissed`, `summary.off.dismissed`). `down` shows the full thread, **The summarizer is not answering.** and Regenerate disabled, until an `ok` answer restores the view. Any error, such as an older node's, shows the full thread and no bar.
- **Quote**: a post with no lead shows its text one paragraph per view (a `<details>` block or a fenced code block is one paragraph), and so does each user and assistant message of a lead's Thread while its topic is open. A long-press on a paragraph offers **Quote** (that paragraph) and **Quote whole post** (the whole post, or in a Thread the whole message), each only when a loaded `message` row of the post holds the passage byte for byte; the newest such row is the one quoted, cut to 4096 bytes on a character boundary. Either opens the `+` sheet with a preview (`Quoting <post>`, the passage, ✕) above the text box; ✕ drops the quote and keeps the text, and Send runs `topic.new {title, brief, lead: true, quote: {post, n, text}}`. A user message whose transcript entry has `quote` shows the passage below its text with **Quoted from <post>**; a tap opens that post (its lead's Thread, else the post itself). In the chief's own Thread, whose messages are in no post, the same long-press adds the passage to the Reply box as a Markdown quote, after any text already there, and makes no post.
- **Issue links**: in a Thread's messages, participant rows and pending question and in a post with no lead, `#N`, `AB#N` and `<project>#N` (any case) link to the issue's page, in the accent colour, each a link in its block's text, so VoiceOver's Links rotor lists them and a long-press still quotes. The addresses are the templates of `project.ls` on `local`, read once per connection and kept while it is away. A bare `#N` is an issue of the session's project, else of its topic's project, else of the chief's own repo; in the chief's Thread it is always the chief's. A project with no issue address links nothing and never falls back to the chief's. `operator-chief#N` is the chief's repo, unless a project has that name. `AB#N` is a work item where the context is an Azure DevOps project, unless a project is named `ab`; in an Azure DevOps context `PR #N` and `pull request #N` stay plain. Where the chief's own repo names the issues and is not on Azure DevOps, `AB#N` opens `https://dev.azure.com/{org}/_workitems/edit/N`, in the browser, when every Azure DevOps project is in one organisation, and stays plain otherwise. Code, code blocks, existing links, addresses and a number cut by **Show more** stay plain, as do titles, `<details>` summaries, quotes, previews, unsent text and the Inspector. A tap on a work item's `https://dev.azure.com/{org}/{project}/_workitems/edit/{id}` address, here or on the page in the iPhone and iPad app, opens it in the Azure DevOps app (`devopstogo://`, the rest unchanged) when that is installed, else in the browser; every other web address opens in the browser.
- **Images**: Paste in the `+` sheet or a Reply box attaches the clipboard's images, at most 4; one that does not fit what is left of the 700 KiB cap is redrawn as JPEG on white, its long edge at most 1568 px and stepped down to 400 px, at falling quality, and one that still does not fit is refused with a line under the box. Each shows as a thumbnail with ✕ above the text box, and Send works with images alone. A reply sends them with its `send` (to a worker too; with images the reply goes to the lead even when a question is open); a post with images runs `topic.new {title, lead: true}`, with `brief` and `quote` only when quoting, then `send {name: "chief", topic, text, images}`, and an image-only post is titled after its first image. A Thread shows each user message's images (read with `image`, kept in memory) and those of sends not yet in the transcript.
- **Nodes** has a **Topics | Nodes | Goals** switch under its title and opens on Topics; the side is kept while the rail stays on Nodes. A session opens its Thread, and a terminal session its terminal (SwiftTerm, taking the keys), which it leaves on Back.
- **Nodes › Topics** lists the open topics with their live sessions: **Needs you** (a session that needs the owner or has a pending question, an ask for the topic, or `waiting_on_owner`), then **Working** (a session `busy`, `starting` or `stalled`), then **Quiet**, collapsed with its topic count, and last **No topic**, collapsed with its session count, for live sessions in no open topic. A topic shows its issue number (`AB#7` on Azure DevOps, `#7` elsewhere) when it has one, its title and its count of live sessions, and is dimmed at **0 agents**. Its lead comes first, as **Lead**, then the most recently active; each row shows the name (the agent, else the session's name; the title under No topic), state, node and model, and a plain last line. With nothing to list it shows **Connecting…** until the connection is live, then the empty screen **All quiet** (No open topics.)
- **Nodes › Nodes** lists every node, `local` first, then by name, a container whose host is online indented under it, each with a dot (online or offline), its kind, its live-session count, and its live sessions by title with a plain one-line preview. While no node is known it shows **Connecting…** until the connection is live, then the empty screen **No nodes** (Nodes show up here when they join.)
- **Nodes › Goals** lists the chief's active goals, read-only, oldest first: the full text, wrapped, over its id and age (`g-1 · 2d`). It reads `goal.ls` when the side opens, on each reconnect and on pull to refresh. It shows **Connecting…** or **Loading…** until the first answer, then the empty screen **No active goals** (Goals you give the chief show up here.) when there are none; a failed read shows its error above the goals already loaded.
- **Review** lists the open mockups and shows one in a web view through the same tailnet proxy as the page, which navigates only inside that mockup. It shows its title, and a line when it has nothing to list.
- The rail, composer and Quotas sheet use Liquid Glass on iOS 26 (built with Xcode 26) and the system material on iOS 17 to 25. Terminals (except one opened from Nodes), a tool call's full Input and Output (tool detail), image zoom, drafts and files stay on the page.
---

## 4. Architecture

### 4.1 Packages

```
apps/native/
  Package.swift
  Sources/OperatorCore/   Foundation only, builds and tests on Linux
    Wire.swift              /ws frames in and out (OutFrame, InFrame, TerminalControl, WireError)
    JSONValue.swift         a JSON tree; typed decode on demand
    FrameConnection.swift   the transport seam: FrameConnection, FrameConnector
    PageClient.swift        actor: ids, calls, event and byte streams, end and cancel, fail-all on drop
    OperatorAPI.swift       typed relayed methods; TerminalChannel
    Models.swift            ps rows, questions, asks, transcript, nodes, states
    MeshStore.swift         @MainActor @Observable model: follows nodes and changes, inbox, pending sends, reconnect
    WebSocketConnection.swift  URLSessionWebSocketTask transport, Origin and Cookie headers
    PageSignIn.swift        key link to cookie
    MockPage.swift          an in-process page: same frames, invented mesh; tests, previews, and the empty placeholder store
    DemoMesh.swift          the invented mesh the tests use
  Sources/OperatorUI/     SwiftUI (iOS 17, macOS 14); compiles to nothing on Linux
    RootView.swift          OperatorScene (main window, session window, Settings, menu bar extra), RootView: the lock or the page
    WebWorkspace.swift      Mac: the page in a WKWebView, terminal overlay, Open in window, Dock Back
    PhoneWebWorkspace.swift iOS: the page edge to edge, startup screen and landscape rail
    TerminalPane.swift      the only SwiftTerm import: controller, bridge, UIView and NSView hosts
    ConnectionSettings.swift  Settings, Connection: tailnet, key link, Disconnect
    AppModel.swift          source, store, selection, deep links
    Keychain.swift, Style.swift
  Sources/OperatorMac/    `swift run OperatorMac`: the macOS app without Xcode
  App/                    the Xcode app target for iOS and macOS (XcodeGen project.yml)
  Tests/OperatorCoreTests/
```

The existing `apps/ios-macos/` scaffold (docs/APPS.md) plans the same split: a package for the logic and a thin app target. This experiment lives in `apps/native/` as the chief asked. If it graduates, it moves there.

### 4.2 Networking layers

```
SwiftUI views ──► MeshStore (@MainActor, @Observable)
                    │ follows: nodes{follow}, changes per online node
                    ▼
                  OperatorAPI (typed) ──► PageClient (actor, multiplexer)
                                            │ text frames
                                            ▼
                                   FrameConnection  ◄── the seam
                         ┌──────────────┼───────────────────────┐
                 MockConnection   WebSocketConnection        WebSocketConnection
                 (MockPage)       URLSession.shared          TailnetURLSessionFactory
                                  (system Tailscale, LAN)    (embedded tsnet proxy, §1.2 B)
```

- **Why the page and not the node wire:**
  - The page already holds the allowlist, the frame rebuild, the Origin check, owner sign-in and the relay to peers through `forward`.
  - Speaking 7180 would make the phone a peer whose stamp a node believes (§1.1).
  - The app inherits every page rule for free and stays in step with `docs/app-api.json` through a contract test (`AppContractTests`, the Swift twin of `TestAppContract`).
- **Frames:**
  - Requests are `{"id","node","method","params","trace"}`, with a 16-hex trace per action as the page sends.
  - Answers are `result`, `error` (code, message, hint), `event`, `data` (base64) or `end`.
  - Byte streams go client to page as `{"id","type":"data"|"control"|"end"}`. Data is chunked at 64 KiB raw.
- **Lifecycle:**
  - Connect, then `nodes`, then `nodes{follow}`, then `changes` per online node.
  - `sync` or `status` reads that node's `ps` (one read in flight per node, at most one more queued). `transcript` reads the open session's tail (`after` = last entry).
  - On a drop, every open call fails, sends in flight show `failed: connection lost`, and the store reconnects with backoff (1 s up to 30 s).
  - Going to the background drops the socket. Coming back reconnects and reads everything again.
  - On iOS, `.background` stops the store, and stops the embedded tailnet only while it is starting (its state folder stays); a running tailnet stays up, so a quick switch keeps the web view and its page. `.active` has two cases. When the app stopped the tailnet, it rejoins it (a stop from Settings stays). When the page is reached through a running embedded tailnet, the app sends one `HEAD` of the page through the app's own tailnet proxy, the one the store dials; with no HTTP answer in 0.75 s (iOS reclaimed the sockets in a long background) it rebinds the node's sockets (`op_tsnet_rebind`) and sends one more `HEAD`, and with still no answer it stops and rejoins the tailnet; a return to the background while a check runs drops its result. Either way the store then starts. `.inactive` (Face ID, Control Center) leaves both up; a return from it runs the same check, which only rebinds or rejoins a tailnet whose proxy is dead.
  - A page reached through the embedded tailnet is not dialled while the tailnet is `.starting`; reaching `.running` starts (or restarts) the store.
  - Nothing is persisted except the credential in the Keychain (this device only). Transcripts live in memory.

### 4.3 Shared code

- **Mac and iOS:** one `OperatorScene`. Platform differences are `#if os(...)` in three places: the terminal host view, the Option-as-Meta key, and title display mode.
- **All logic is in `OperatorCore`:** state, matching pending sends, grouping, inbox order, reconnect. It is testable on Linux, which is what this branch's worker can run.

### 4.4 Build and test plan

| Where | What | Command |
|---|---|---|
| Linux worker (this branch) | `OperatorCore` builds; 21 XCTest cases pass: wire, multiplexer, mock page, store, contract | `cd apps/native && swift test` (Swift 6.2.1; see `apps/native/README.md` for a rootless toolchain) |
| macOS (needs a Mac) | The whole package, UI included; the Mac app runs | `swift build && swift run OperatorMac` |
| macOS with Xcode | iOS simulator and Mac app targets, unsigned | `cd apps/native/App && xcodegen && xcodebuild -scheme Operator-iOS -destination 'generic/platform=iOS Simulator' CODE_SIGNING_ALLOWED=NO build` |
| macOS with Xcode | Package unit tests; iOS UI tests (native shell layout on the demo mesh, Dynamic Type) on the iPhone 18 Pro and iPhone Duo simulators, with screenshots | `apps/native/scripts/test-ios-sim.sh` |
| macOS with Xcode | Native shell end to end against a seeded scratch node (stand-in tool) on both simulators | `apps/native/scripts/test-ios-sim.sh --e2e` |
| Later | An integration test: a dev node in a container (`op node up --page`, key link) and the Swift client against it, from `e2e/` | – |

Signing stays with the owner (docs/APPS.md): workers build with `CODE_SIGNING_ALLOWED=NO`.

---

## 5. Plan

### 5.1 Status (experiment branch, 2026-12-05)

"Built" means in `apps/native` on `experiment/native-macos-ios-app`. "Verified" says where: Linux (`swift test`, `scripts/integration.sh` against a dev node), the Mac lab (Xcode build, XCUITest screenshots, simulator), or a device. Nothing has run on a real iPhone yet.

**Built and verified (Linux and the Mac lab):**

1. **Connect:** the chief over the embedded tailnet, or a page by key link (dev node). A paired device key (§1.4) is built but has not met a real chief; see Open.
2. **Inbox:** questions (Go with it, Answer, Dismiss), asks (Deny; Allow answers on the page socket with no passkey, on the page's card too; on a direct `human-<label>` device that includes a release-grant ask). Local notifications while open, a Dock and icon badge, haptics (D6).
3. **Sessions and chat:** the page in the app. `MeshStore` keeps live state with no polling (By topic ordering, Ended sessions, transcript tail and paging, pending sends) for notifications, the badge, Live Activities and ⌘1 to ⌘9.
4. **Terminal:** SwiftTerm, take and release, node-owned grid, the page's output policy. A chat tool in its terminal UI opens in Terminal, with a toggle.
5. **Offline:** reconnect with backoff, and at once when the network returns. Open transcripts are read again after a reconnect, with no hole when more than a page landed. A send cut off by a drop settles from the transcript, since the page API has no client message id. A refused key stops and asks to pair or sign in again. MockPage tests cover airplane mode, a node restart and a refused credential (a revoked key and an expired cookie both answer 401).
6. **App lock (D3):** Face ID, Touch ID or the passcode at open and after idle, with a blur in the app switcher. Opt-in in Settings (default off), in any build; `OP_APP_LOCK=1` forces it on.
7. **The Mac:** a session in its own window (Open in window, Dock Back), menu bar extra, Settings window. Menu commands (§3.3): page zoom, Take or Release Terminal Keys, ⌘1 to ⌘9, ⌃. and ⌃, step through sessions.
8. **Deep links:** `opapp://s/<node>/<session>` and `#s=`.

**Built, waiting on the Mac lab:**

- **Live Activity and Dynamic Island:** inbox count + oldest item (`InboxLiveActivity`), and a followed busy session (`SessionLiveActivity`; the native pin button is gone, deep link to open the session, and `SessionActivitySnapshotTests` on Linux); both update only while the app is open (D6) and go stale after an hour.
- **Dynamic Type:** the launch and Settings screens at L, AX3 and AX5 in light and dark (`TextSizeShotsTests`), with the Xcode accessibility audit.
- **App icons and iOS launch screen:** pure-Go generated `App/Assets.xcassets` (`scripts/make-assets.go`, no external fonts) wired into `App/project.yml`.
- **Privacy & Data screen:** reached from Settings → About; discloses Keychain items, in-memory state, network scope (chief only, the reports the owner sends, the usage counts kept on the node, no third-party analytics, client only), and lost-device revocation (`PrivacyInfoTests` on Linux).
- **Interrupted-send Retry guard:** `MeshStore.settling` / `canRetryInterrupted` holds Retry off until the post-reconnect transcript read completes (`OfflineTests` on Linux).
- **Topic actions (`topic.new`, `topic.done`, `topic.ls`):** `OperatorCore` support, with the page as the UI (`TopicTests` on Linux).
- **Subagent folding in transcripts:** `transcript` requests `fold_subagents: true` and merges `SubagentSummary` metadata without mistaking folded child ranges for gaps (`SubagentFoldingTests` on Linux).

**Open:**

- **Chief direct `tag:op-human` admission:** Chief-side issue to admit `tag:op-human` (`human-<label>`) directly on the tailnet HTTPS `/ws` listener without pairing or approve-key signatures.
- **On a device:** Face ID, Live Activity, notifications on iOS, and end-to-end embedded `tsnet` connect against a real chief.
- **Embedded tailnet (Option B, §1.2):** Built in `apps/native/tsnet-bridge/` (Go `c-archive` over `tailscale.com/tsnet` with `human-*` hostname enforcement and authenticated loopback HTTP CONNECT proxy), `OperatorCore/Tailnet.swift` (`TailnetBridge`, `EmbeddedTailnetBridge`, `TailnetURLSessionFactory`, `TailnetRouting`, `TailnetController`), `PageCredential.tailnetDirect`, `ConnectionSettings` / `SettingsView` / `PrivacyInfo`, and `App/project.yml` (`OperatorTSNet.xcframework` + macOS `com.apple.security.network.server`). Verified with Go unit tests, Linux `c-archive` build, and `TailnetTests` on Linux; waiting on macOS `scripts/build-tsnet.sh --apple` + Xcode build and real-chief run.

### 5.2 Then: identity

The decisions are D1 to D5 and B, below. `main` holds `tag:op-human`, pairing, the approve-key yes and the signed take, and the app speaks all of them. What is left is to run them on a device against a real chief (DEVICE-CHECKLIST.md).

### 5.3 Extras, roughly by value
- **Notifications and status:**
  - APNs notifier, with actions on notifications: not now (D6); revisit when the app is signed.
  - Menu bar extra quick answers: built (Go with it; Answer opens the app).
  - Live Activity for a busy session: built (`SessionLiveActivity`, with no pin button; waiting on Mac lab / device).
- **Session work:**
  - Already built: transcript paging, tool-call detail, Markdown blocks, session start, images in `send`, topic actions (`topic.new`, `topic.done`), subagent folding (waiting on Mac lab).
- **More surfaces:** App Intents and Shortcuts ("answer the newest question"), home-screen widgets, Apple Watch quick answers.

### 5.4 Owner decisions

| # | Decision | Decision or recommendation |
|---|---|---|
| D1 | How the app pairs with the live chief (§1.4, §1.8 items 2 and 3). | **Decided: option A.** The app pairs once through the established browser passkey flow (the peer-login flow); the passkey tap approves the pairing, and the chief then issues a per-device, revocable key. Nothing new is invented for the approval. |
| D2 | Does a pairing-enrolled Secure Enclave key answer an ask's yes? | **Decided: option A, amended by D3.** Yes: the `approve` key may answer an ask's yes (§1.5). It is unlocked by the app's session unlock (D3), not per approval. A release-grant ask keeps the passkey for the paired approve key, because that grant verifies a passkey assertion. A direct `human-<label>` device approves a release grant on its page socket, recorded as `approved_by` with no assertion (SECURITY-MODEL.md, Standing release grant). Issue: |
| D3 | When does the app ask for Face ID? | **Decided (amends D2).** Only with App Lock on (Settings, Lock, **Require Touch ID / Face ID**; off by default, §1.5): once, when the app opens or after it has been closed or idle for a set time (15 minutes by default, configurable). After that, answering asks (D2) and taking or typing in a terminal need no further prompt. No Face ID per approval or per take (§1.5, §3.4). |
| D4 | `tag:op-human` and its policy (§1.3). | **Decided.** Add `tag:op-human` for the owner's devices. ACL: full reach, every op node and every port, not limited to the chief. A lost device is covered by revocation (§1.6), the Tailscale removal first. Apply the rule only after D5 ships; the MVP does without it (decision B). |
| D5 | Exact `tag:op` for node rights (§1.8, item 1): container-node belief and `HostNode`. | **Decided: go.** A sender counts as `chief` (or a host node) only with exact `tag:op`; `tag:op-human` and unknown tags never do. Fixed on `main` through a GitHub issue, not on this branch. Issue: |
| D6 | Push notifications (APNs, owner's `.p8` as an `op secret`)? | **Decided: yes.** The chief pushes the notification title and body text straight to Apple (`apns-key` secret, `notify.json` `apns_key_id`, `apns_team_id`); Operator-iOS registers its token with `PUT /app/push` and removes it with `DELETE /app/push` before Forget tailnet. While the app is open it raises local notifications and hides the push banner (§3.5). Pushover stays an alternative. Later: tap deep link, Time Sensitive, actions, Live Activity push. |
| D7 | Where the app lives if it graduates: `apps/ios-macos/` per docs/APPS.md. | Move it there. |
| B | MVP: who may pair before `tag:op-human` is in use? | **Decided: B.** Pairing also accepts the owner's untagged device listed in the chief's `tailnet_signin_devices` (§1.4); `tag:op-human` comes later. |

**Findings** from reading the code (§1.1), all decided by the owner:

| # | Finding | Decision |
|---|---|---|
| F1 | Tag over-trust. A container node believes `chief` and `lead` from any tag but `tag:op-worker`, and `Caller.HostNode` treats any tag but `tag:op-worker` and `tag:op-chief` as a host node, so `config.pull` hands it the chief's secrets. | Fix on `main`: D5. Prerequisite of D4. |
| F2 | The page passkey cookie `op_page_s` is one value for every signed-in browser, valid a year, and revocable only all at once. | Low priority, not fixed now. To be per browser and revocable, on the model of the D1 device key. Issue: |
| F3 | The owner's untagged phone with the Tailscale app reaches 7180 on every node and is believed as `chief`. | Accepted, no change: the passkey is the lock. |
