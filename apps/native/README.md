# apps/native: a native operator client (experiment)

Lab branch `experiment/native-macos-ios-app`. Not for merge. Design: [docs/native-app/DESIGN.md](../../docs/native-app/DESIGN.md). Device pairing checklist: [docs/native-app/DEVICE-CHECKLIST.md](../../docs/native-app/DEVICE-CHECKLIST.md). Open items: [KNOWN-ISSUES.md](KNOWN-ISSUES.md).

This is a **client-only** SwiftUI app for iOS 17+ and macOS 14+. It speaks a node's page API (`/ws`, contract `docs/app-api.json`): the chief's own page in a web view (inbox, sessions, chat), with native extras around it: SwiftTerm terminals, notifications, Live Activities, the Mac menu bar, and App Lock. It never hosts sessions, runs jobs, starts workers, or speaks the node wire (port 7180).

---

## Build and run in 10 minutes (macOS)

### Prerequisites
- **macOS 14+** with **Xcode 15+** (Swift 5.10 / 6.x)
- **XcodeGen** (only for the `.app` / iOS Simulator targets): `brew install xcodegen`
- **Go 1.27.4+** (required to build `OperatorTSNet.xcframework` for Option B embedded tailnet, local throwaway dev nodes, or icon assets)

### 1. Clone and test the Swift package (~1 min)
```bash
git checkout experiment/native-macos-ios-app
cd apps/native
swift test
```
Runs `OperatorCoreTests` (wire frames, multiplexer, store, offline/reconnect, embedded tailnet bridge/routing, HTTP error sanitization, contract test against `docs/app-api.json`) and `OperatorUITests` (lock policy, privacy disclosures, session activity, terminal reattach). `IntegrationTests` are skipped unless `OP_PAGE_LINK` is set (see step 4).

### 2. Run the macOS app immediately, no Xcode (~1 min)
```bash
swift run OperatorMac
```
The app opens on "No page to load from". Connect it in Settings (⌘,), or start it on a dev node with `OP_APP_DEV_LINK` (a debug build).

### 3. Build the Xcode `.app` targets (iOS Simulator and macOS, ~3 min)
All code lives in the SwiftPM package; `App/project.yml` defines the thin iOS, macOS, WidgetKit (Live Activity), and UI test targets. Workers build unsigned (`CODE_SIGNING_ALLOWED=NO` on iOS, ad-hoc on macOS); real signing stays with the owner.

First build the embedded tailnet XCFramework (`OperatorTSNet.xcframework`, gitignored build artifact built from `apps/native/tsnet-bridge/` using `tailscale.com/tsnet` in the repo `go.mod`):
```bash
# Builds macos-arm64, ios-arm64, and ios-arm64-simulator slices into App/Frameworks/OperatorTSNet.xcframework
scripts/build-tsnet.sh --apple
```
(On Linux, `scripts/build-tsnet.sh --linux` builds the Linux `c-archive` into `tsnet-bridge/build/linux/`. Plain `swift test` and `swift run OperatorMac` work without prebuilding and gracefully stub out the embedded tailnet.)

Then generate and build the Xcode project:
```bash
cd App
xcodegen

# iOS Simulator (unsigned)
xcodebuild -project Operator.xcodeproj \
  -scheme Operator-iOS \
  -destination 'generic/platform=iOS Simulator' \
  CODE_SIGNING_ALLOWED=NO build

# macOS .app (ad-hoc signed, with bundle ID so local notifications work)
xcodebuild -project Operator.xcodeproj \
  -scheme Operator-macOS \
  -configuration Debug \
  -derivedDataPath build build
```
Launch the built macOS `.app`:
```bash
open build/Build/Products/Debug/Operator-macOS.app
```
Or open `App/Operator.xcodeproj` in Xcode, pick an iPhone/iPad simulator (or My Mac), and press **⌘R**.

### 4. Connect to a local throwaway dev node (~2 min)
From `apps/native` (never touches `~/.op` or live services):
```bash
# Start a throwaway dev node on loopnet with demo sessions
scripts/devnode.sh up --demo

# Copy the printed key link (http://127.0.0.1:<port>/?key=...)
# In the app: Settings > Connection (⌘⇧K) -> Dev page -> paste the link -> Sign in with key.
```
Or launch the macOS `.app` directly connected to the dev node (Debug builds only):
```bash
OP_APP_DEV_LINK="$(scripts/devnode.sh link)" \
  App/build/Build/Products/Debug/Operator-macOS.app/Contents/MacOS/Operator-macOS
```
Useful `devnode.sh` commands:
- `scripts/devnode.sh link` — print the sign-in URL again
- `scripts/devnode.sh restart` — restart the node (same key link; chats resumed, new terminal) to test reconnect
- `scripts/devnode.sh down` — stop the dev node and delete its scratch state
- `scripts/devnode.sh up --e2e` — seed the node for the UI end-to-end tests instead: topic `E2E sign-in copy` with its lead, worker `w1` with a long transcript, and the post `E2E briefing`
- `scripts/devnode.sh up --demo --listen 0.0.0.0:8443 --host <mac-lan-ip>` — expose the dev page to a simulator/device on the LAN

### 5. Run integration and UI tests
```bash
# Core against a real throwaway dev node (Linux or macOS; needs Go + git)
scripts/integration.sh

# Package unit tests, then the iOS UI tests on the iPhone 18 Pro and iPhone Duo simulators (macOS with Xcode, xcodegen,
# and the OperatorTSNet.xcframework from step 3)
scripts/test-ios-sim.sh

# A fix round: one UI test class (or Class/testMethod) on one device type; skips the package unit tests
scripts/test-ios-sim.sh --only ShellLayoutUITests --device "iPhone 18 Pro"
# The same, then LiveE2EUITests on each simulator against its own fresh seeded scratch node (devnode.sh up --e2e)
scripts/test-ios-sim.sh --e2e
```
It creates its own simulators for the run, named `op-<device>-<pid>`, on the newest iOS runtime and deletes them on exit, so runs from separate checkouts can overlap. Runs in two accounts of one Mac cannot: the iOS 27.3 simulator keeps one preferences object for the whole Mac, and an account that does not own it runs UI steps many times slower. When another account owns the object, the script prints `FAIL sim-prefs` with the owner and the commands that clear it, and exits 1; it checks at the start and again before the first boot. In CI it first waits up to 20 minutes, with a line each minute (`SIM_PREFS_WAIT`, set in `pipelines/templates/native-tests.yml`). On exit it removes the object when this account owns it and has no simulator booted. A killed run (SIGKILL) removes nothing: its object stays until that account's simulators are shut down and a run there ends, or until those commands are run. It then prints each simulator's iOS runtime version and build and the Xcode iphonesimulator SDK version, and stops with `FAIL sim-os` (exit 1) before any test when a simulator's runtime is older than the SDK (major.minor) or the SDK version, the runtime version or the runtime build cannot be read; install the matching simulator runtime (`xcodebuild -downloadPlatform iOS`) or use the matching Xcode. It builds the UI tests once (step `build-ios`, into `App/build/ios-derived`, kept so the next run builds incrementally), then runs them on every simulator at the same time; each simulator's `xcodebuild` output goes to `App/build/ios-sim/<device>.log`, and its result prints once all have finished. `--e2e` reuses that build and runs one simulator at a time. It prints `PASS`, `FAIL` or `SKIP` per step (a device type this Xcode does not have is skipped) and exits 0 when every step that ran passed. A simulator that cannot be created is `FAIL sim-create`, exit 1; when the only device type asked for is unknown, it prints `SKIP` and then `FAIL ios`, exit 1. A run is stopped after 20 minutes with `FAIL cap: over the 20 minute limit in step <step>`, exit 1, and its simulators and `xcodebuild` are removed; no flag or setting changes the limit. Waiting for another account's preferences object does not count towards it. A red UI run first prints one `failure <device>: <test>: <message>` line per failed assertion, read from the `.xcresult` with `jq`. Screenshots land in `App/build/ios-sim/<device>/`, named in its `manifest.json`: the native shell (`ShellToggleUITests`, `ShellLayoutUITests` and `PulseUITests` on the demo mesh, sharing `ShellUITestSupport.swift`), Dynamic Type at L/AX3/AX5 light and dark with the accessibility audit (`TextSizeShotsTests`), and the page against a dev node when `OP_APP_DEV_LINK` is set (`LayoutShotsTests`).

The UI tests open the demo mesh (`OP_APP_DEMO=1`), whose `topic.summary` fails unless `OP_APP_DEMO_SUMMARY=1` is set too. Then the Login form has two worker reports and the lead's answer to one, and answers `ok`: each call makes one more of its three lines, the fixed line **Merged.** is always there, and after each `redo` the made lines start with `Take 2:`, `Take 3:` and so on; Release notes answers `none`.

### App lock, notifications, and live chiefs
- **App lock (Face ID / Touch ID, D3):** off by default. Settings › Lock › **Require Touch ID / Face ID** turns it on in any build (`lock.enabled` in UserDefaults); the idle minutes show while it is on. `OP_APP_LOCK=1` in the environment forces it on for testing. `OP_APP_DEV_LINK` is honored in Debug only, as is `OP_APP_DEMO=1`, which opens the demo mesh without saving it (the UI tests' fixture).
- **Notifications on macOS:** `swift run OperatorMac` has no `.app` bundle, so macOS does not deliver notifications to it. Use the XcodeGen `Operator-macOS.app` above. If macOS denies notifications, enable them in **System Settings → Notifications → Operator** (listed after the first prompt), then reopen Settings. Logs: `log stream --predicate 'subsystem == "com.barelyworkingcode.operator"'`.
- **Connecting to a real chief:** Open **Settings → Chief (Embedded Tailnet)** (⌘, or the menu bar's **Settings…**, or ⇧⌘K) and click **Sign in with Tailscale**. That is the whole flow on a fresh install. The Tailscale login page opens in the system browser (an **Open Tailscale login** link is shown too). Once the device (`human-<label>`) joins, the app finds the chief among the tailnet peers and connects to `https://<chief MagicDNS name>:8443/`. It looks for a peer tagged `tag:op-chief` first, preferring an online one, then a host named `op-chief`. **Advanced: chief address or auth key** holds two optional overrides: a chief address (custom port, or several chiefs), and a one-time `tag:op-human` auth key that is dropped immediately and never stored. If no chief is found and no address is set, Settings opens Advanced and asks for one. No system Tailscale app is required; `tsnet` state is persisted locally. Direct loopback (`127.0.0.1`, `localhost`) and LAN dev nodes always bypass the embedded tailnet proxy.

### Regenerating app icons and launch screen assets
App icons (iOS 1024×1024 opaque, macOS 16–1024 rounded plate) and iOS launch screen assets (`LaunchBackground`, `LaunchMark`) are generated from pure geometry with no external fonts or dependencies:
```bash
cd apps/native
go run scripts/make-assets.go
```
This writes `App/Assets.xcassets`.

---

## Voice Mode

Talk with an assistant project hands-free: Settings › Voice Mode › Open Voice Mode, or `opapp://voice`. It opens on iOS full screen and on macOS as a sheet, and keeps running behind App Lock until End.

- **Project.** Settings › Voice Mode › Project, when set, wins. Chief's choice (the default) uses the chief's `assistant_project` from the page `nodes` answer; with none, Voice Mode talks to the chief (`local/chief`) and shows `chief` at the top.
- **Controls.** On iOS, Talk, Mute, New and End sit in a rail on the right, as the native shell's rail does; on macOS they are a row at the bottom.
- **Session.** The first live chat session of that project on `local`, else a new one (`start`). Everything goes over the page's relayed methods: `nodes`, `ps`, `changes`, `transcript`, `send`, `answer`, `start`, `slash`.
- **Turns.** The on-device recognizer listens while the mic is open; 2.5 s with no new words sends the text (5 s when the last word leaves the sentence unfinished, such as "and", "the" or "um"; English only), or a tap on Pip sends at once. Noise alone (no letter or digit, one letter repeated such as "mmm", or only "um" and "uh") is not sent by itself; it waits for real words or a tap. With the connection down, auto-send pauses and the words, unless they are noise, are held; after reconnecting to the same session, Send sends them once, and a turn that was in flight when it dropped shows Delivery uncertain and is not resent. With a claude or agy session the reply is spoken sentence by sentence while the turn runs, with any other tool once the turn is done, with Markdown marks dropped and URLs, code and tables left to the screen. Two new words or a tap while it speaks stop the speech and listen; the rest of that reply is not spoken, and the session works on. A spoken turn goes as `send` with `voice: true`, so the session is told it was dictated and its answer will be read aloud ([PROTOCOL.md](../../docs/PROTOCOL.md#send)); the device results below go without it.
- **Questions.** A pending question shows a card with Confirm and Cancel and is spoken with "Say \"send it\" or \"cancel\"."; "send it", "yes", "confirm" or "go ahead" answers `Yes, go ahead.`, "cancel", "no" or "stop" answers `No, cancel that.`, anything else is sent as said.
- **New topic.** The **New** button, or saying "new topic", sends `/clear`, draws a divider and keeps earlier turns on screen.
- **Catch-up.** Say "catch me up, only what needs me": the chief answers with your pending questions, approvals and checks, in a few sentences. It needs Voice Mode on the chief; an assistant project's session cannot list them.
- **Siri.** In Shortcuts, make a shortcut with the action Open URL set to `opapp://voice` and name it; then say "Hey Siri" and that name.
- **Hang up.** Saying just "hang up" or "end call" closes the mic, says "Goodbye." and ends Voice Mode as End does; a tap during the goodbye keeps it open. English only, and not while the connection is down.
- **Pip.** The presence shows one of `idle`, `listening`, `thinking`, `tools`, `delegating`, `speaking`, `confirm`, `asleep` (not connected; the screen shows why), and follows the mic level while listening.
- **Style.** Settings › Voice Mode › Style picks the presence: Pip (default), Mercury, Loom, Firefly or Braun, kept in `UserDefaults` `voice.presence`. All five draw the eight states and follow the mic level; with Reduce Motion on nothing orbits or flocks and the states show by colour and a label.
- **Screen off.** With Voice Mode open the app holds a `playAndRecord` audio session (`UIBackgroundModes: audio`), so the loop and the page socket stay up with the phone locked, on AirPods or the speaker. AirPods play/pause toggles: idle starts listening, listening sends what was heard, speaking barges in. Short earcons mark listening, sending, reconnecting and errors; a quiet low note every 3 s says a reply to your spoken turn is still being worked on, and stops while it is spoken, while you talk, or after you interrupt it until you speak again. With Voice Mode closed, going to the background drops the socket as before.
- **Live Activity.** A Lock Screen and Dynamic Island activity shows Ready, Listening, Thinking, Speaking, Confirming or Reconnecting, with Talk, Mute and End buttons that work without unlocking; tapping it opens `opapp://voice`.
- **Phone data.** On iPhone the assistant can read and add calendar events, read, add and complete reminders, and look up contacts on this phone, so these work while your Mac is asleep. It asks with a fenced `op-device` block in its reply; Voice Mode never speaks the block, runs the request once the turn is done (presence `tools`) and sends the answer back as a message, then speaks the next reply. The first request of each kind shows the iOS prompt; manage access in iOS Settings › Operator. The Mac app answers every request "not available on this device".
- **Code.** `VoiceTurn`, `VoiceSession` and `DeviceProtocol` (`OperatorCore/VoiceMode.swift`) hold the turn-taking, the wire and the device protocol and test on Linux; `VoiceModeController` and `VoiceModeView` own the audio; `AppleDeviceBridge` (`OperatorUI/DeviceBridge.swift`) runs device requests on iOS.

### Device protocol

Each ```` ```op-device ```` block holds one JSON object with a string `id` (echoed back) and an `op`; every block in a finished reply runs, in order. Dates are ISO 8601 with an offset, and are answered in the phone's offset.

| `op` | fields | `result` |
|---|---|---|
| `calendar.events` | `from`, `to` | up to 100, by start: `{id, title, start, end, all_day, calendar}` |
| `calendar.add` | `title`, `start`, `end`, optional `calendar` (default: the default calendar) | `{id}` |
| `reminders.list` | optional `list` | up to 100 open reminders: `{id, title, completed, list}` |
| `reminders.add` | `title`, optional `list` (default: the default list) | `{id}` |
| `reminders.complete` | `reminder` (an id) | `{id}` |
| `contacts.find` | `query` (matched against names) | up to 20: `{name, phones: [{label, value}], emails: [{label, value}]}` |

The answer is one message with one ```` ```op-device-result ```` block per request: `{"id":"r1","ok":true,"result":…}` or `{"id":"r1","ok":false,"error":"…"}`. A block that is not a JSON object with `id` and `op` answers `{"id":"","ok":false,"error":"bad request"}`. Errors name the fix, for example `contacts access is off: allow it in iOS Settings › Operator`, or `open Operator on the phone to allow calendar access` when the first request comes while the phone is locked.

Paste this once into the assistant project's instructions:

````text
When you talk with me in Voice Mode, use my iPhone for my calendar, reminders and contacts.
To ask the phone, end your reply with one or more fenced blocks, and say nothing else in that reply:
```op-device
{"id":"r1","op":"calendar.events","from":"2026-12-14T00:00:00-05:00","to":"2026-12-15T00:00:00-05:00"}
```
Ops: calendar.events {from,to}; calendar.add {title,start,end,calendar?}; reminders.list {list?};
reminders.add {title,list?}; reminders.complete {reminder}; contacts.find {query}.
Dates are ISO 8601 with an offset. The phone answers in the next message with an op-device-result
block per request: {"id","ok","result"} or {"id","ok":false,"error"}.
Before calendar.add, reminders.add or reminders.complete, ask me to confirm.
On ok:false, use macmcp if it is online; otherwise tell me the error in one short sentence.
````

---

## Layout

- `Sources/OperatorCore`: Foundation only. Wire frames, request multiplexer, typed API calls, `MeshStore`, WebSocket/tailnet and mock transports, embedded `tsnet` bridge, app lock. Builds and tests on Linux and macOS.
- `Sources/OperatorUI`: SwiftUI + SwiftTerm (iOS 17, macOS 14), plus Foundation-only models (`LockPolicy`, `PrivacyInfo`) that build and test on Linux.
- `Sources/OperatorMac`: `swift run OperatorMac` entry point (no Xcode).
- `Sources/OperatorActivity`: Live Activity attributes shared by `OperatorUI` and `App/Widgets`.
- `App/`: XcodeGen spec (`project.yml`), `@main` entry, `Assets.xcassets`, `Widgets/` (Live Activity / Dynamic Island, updated while open, D6), and `UITests-iOS/`.
- `Tests/OperatorCoreTests`: XCTest unit tests, including the contract test against `docs/app-api.json`.
- `Tests/OperatorUITests`: XCTest for the Foundation-only parts of `OperatorUI` (runs on Linux and macOS).
- `Tests/IntegrationTests`: XCTest against a real dev page (`scripts/integration.sh`).

---

## Linux setup (Core + Foundation UI tests, without root)

On a Linux machine with Swift 6.2 installed, `swift test` and `scripts/integration.sh` work out of the box.

On a minimal Linux worker container without root (`ld`, libc headers, or `swift`):
1. Unpack `swift-6.2.1-RELEASE-debian12` from swift.org into `~/toolchains`.
2. Extract `libc6`, `libc6-dev`, `libgcc-14-dev`, `libgcc-s1`, `libstdc++6`, `libstdc++-14-dev`, `linux-libc-dev`, `libcrypt1`, and `libcrypt-dev` into `~/sysroot` with `dpkg-deb -x`.
3. In `~/sysroot`, symlink `lib -> usr/lib` and `usr/lib/swift -> <toolchain>/usr/lib/swift` (and `swift_static`).
4. Add `--sysroot=$HOME/sysroot` and `-fuse-ld=lld` to `clang.cfg` and `x86_64-unknown-linux-gnu-clang.cfg` next to the toolchain's `clang`.
5. Run:
   ```bash
   cd apps/native
   SDKROOT=$HOME/sysroot PATH=$HOME/toolchains/swift-6.2.1-RELEASE-debian12/usr/bin:$PATH swift test
   SDKROOT=$HOME/sysroot PATH=$HOME/toolchains/swift-6.2.1-RELEASE-debian12/usr/bin:$PATH scripts/integration.sh
   ```

---

## Status

- **Verified on Linux:** `OperatorCore`, Foundation-only `OperatorUI`, and `IntegrationTests` against a real dev page (`scripts/integration.sh`).
- **Verified on macOS (`macos-lab`):** `OperatorUI`, `OperatorMac`, `App/` iOS and macOS targets, and `OperatorUITests-iOS` simulator layout + Dynamic Type (L/AX3/AX5, light/dark) accessibility audits.
- **Not yet run on a physical device:** Face ID, Live Activity, notifications on iOS, and end-to-end embedded `tsnet` connect against a real tailnet chief (see [DEVICE-CHECKLIST.md](../../docs/native-app/DEVICE-CHECKLIST.md) and [KNOWN-ISSUES.md](KNOWN-ISSUES.md)).
