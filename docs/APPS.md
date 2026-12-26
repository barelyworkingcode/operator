# Client apps

Monorepo plan and rules for the iOS/macOS client app under `apps/`.

## Layout

- `apps/ios-macos/` holds a Swift package containing all app logic plus a thin Xcode app target for iOS and macOS.
- The Go tree stays at the repository root.

## API contract

- The app speaks the page API: HTTP sign-in and `/ws` frames (`docs/CLI.md`, `op page`).
- `docs/app-api.json` lists every relayed method and terminal control the page relay accepts. It lives outside `apps/` so any change to it runs the Go suite.
- `TestAppContract` in `internal/page` holds Go to `docs/app-api.json`. The first app story adds the Swift test against the same file.
- Mac host bridge: a host that sets `window.opHost = {platform: "macos", version}` and `webkit.messageHandlers.opHost` gets three page posts: `{type: "themeChanged", backdrop: "#rrggbb", dark}`, `{type: "openWindow", session: "<node>/<name>"}` (pane menu, Open in window; a pane header dragged more than 24 px outside the window adds the release point `x`, `y`), from `version` 4 also `{type: "openWindow", preview: "mockup:<id>" | "file:<id>", x, y}` for a dragged-out mockup or file pane, which then leaves this workspace until the host sets `#p=<preview id>`, and, from `version` 2, `{type: "terminalSlots", occluded, slots: [{id, x, y, width, height}]}`, where each live terminal pane is an empty slot the host draws over. Without `opHost` the page posts nothing. `TestMacHost` drives it.
- iOS host: `window.opHost = {platform: "ios", version: 1, voice: true, pulse: true}` and `webkit.messageHandlers.opHost`, of whose posts the app acts only on `{type: "composer", visible, hasText, micAvailable, micState, zoomed, mode, sheet}` (`mode` is the page's `pulse`, `workspace`, `triage` or `mesh`; in Pulse an iOS host without `pulse: true` (an older app) gets no `mode` key, because it drops a post with a mode it does not know (the Mac host gets no `composer` post at all); `pulse` is a capability flag, as `voice` is, because `version` 2 and up means a host that draws terminals; `sheet` is true while a Settings drawer, Quick Jump, picker or image zoom is open, and the app hides its rail then), `{type: "voice", command}`, `{type: "openSettings"}`, which opens the app's Settings sheet, and `{type: "openVoice", session: "<node>/<name>"}` (pane menu, Voice chat, on a live non-terminal session), which stops the page's dictation and speech and opens Voice Mode on that session; it marks `<html data-host="ios">`, and its Settings drawer's General section starts with an "iOS App Settings" row (`#hostSettings`) that closes the drawer and posts `openSettings`. The app's rail drives the page through `op-host-compose` with `send`, `attach`, `dictate`, `settings`, `back` or a mode (`pulse`, `workspace`, `triage`, `mesh`); with the rail up in portrait (a cover screen) the app shows a Pulse, Workspace, Triage and Mesh capsule above Settings, marking the page's `mode`, and the list hides its top bar. At 640 px wide or less the top bar keeps one row: in a session its back row (`‹ Sessions` and the pager) with the gear and no mode tabs, on the list the Pulse, Workspace, Triage and Mesh tabs in place of the Workspace label, with the gear, and 44 px pane heads; while the rail is up the page hides its gear. While the app's rail is up the app sets `<html data-rail>`, a session's message box hides all its own buttons (`+`, dictation and Send), and the page posts `composer` each time a field changes: `visible` is true while a session's message box shows in the workspace (not Pulse, Triage or Mesh; Pulse's post and reply boxes are not message boxes) with its text box enabled; for that box `hasText` is true when it holds text or images, `micAvailable` when it offers dictation (`stt/1` is offered and the page may use the microphone, or the host has `voice`), and `micState` is its dictation button's `"idle"`, `"recording"` or `"working"`; `zoomed` is true while a pane is zoomed in the workspace (not Pulse, Triage or Mesh). An older page that posts `visible` alone reads as no text, no mic, idle, not zoomed. Without a visible box the rail shows Settings only, which dispatches `op-host-compose` with `"settings"` and so opens the page's Settings drawer. Otherwise it shows the mic while dictation records or transcribes, or while the box is empty and offers dictation, else Send, above Attach; with the on-screen keyboard up it drops the mic while idle. While `zoomed` it adds Back on top, hidden while the on-screen keyboard is up, which dispatches `"back"`: the page zooms out as Esc does (to the list on a narrow page, as `‹ Sessions`, or to Pulse, Triage or Mesh when the session was opened there). With the keyboard down Back sits at the top, below the status area, and the other buttons sit centred in the rail; with the keyboard up they sit at the bottom, right above it. The host's buttons dispatch `op-host-compose` on the document with `detail` `"send"`, `"attach"`, `"dictate"`, `"settings"` (opens the Settings drawer) or `"back"` (zooms out); for the first three the page acts on a session's message box (`form.compose[data-sid]`, never a question's answer form): of those that show and are enabled, the one being typed in, else the last one typed in, else the zoomed pane's, else the first. `send` submits it, `attach` opens its image picker and `dictate` taps its dictation button without focusing the text box, each only while that box's own button is enabled. With `voice: true` the page ignores `stt/1` and `tts/1`: the mic posts `command` `"sttStart"`, `"sttStop"` or `"sttCancel"`, and the host answers with the document event `op-host-stt` (`detail` `{state: "recording" | "done", text}`, the whole transcript so far, or `{state: "error", error}`), which the page writes into the box at the caret, replacing only its own text; the speaker posts `"ttsSpeak"` with `text` (1 to 65536 bytes) or `"ttsStop"`, and the host answers `op-host-tts` (`{state: "idle"}` or `{state: "error", error}`); starting dictation stops speech. The Mac app does not set `voice`. `TestSendFromPage` drives `openVoice`, `send`, `attach`, `back` and `zoomed`, `TestVoiceMic` `dictate` and the posts.
- iOS native shell (Settings › Appearance › **Use new native UI**, docs/native-app/DESIGN.md §3.7): Pulse shows posts (topics) from `topic.ls` with `bumped_at`, `+` sends `topic.new {title, brief, lead: true}`, a lead's Thread and a lead-less post's Reply send `send {name: "chief", topic, text}`, and Activity reads `topic.log` message rows. A lead's Thread shows the post's worker rows with a badge (Inspector) and **[...]** (`transcript {before, limit}`), sends `@<worker> …` to that worker with `send {name}` (and `resume` once if it has ended), and a card's preview is the post's newest row. Paste in `+` or a Reply box attaches clipboard images (at most 4, scaled to JPEG to fit 700 KiB, each with a ✕ thumbnail); a reply sends them as `send` `images`, and a post with images runs `topic.new {title, lead: true}` then `send {name: "chief", topic, text, images}`. A Thread shows the images of user messages (`image`) and of sends in flight. A lead's Thread opens on the short lines of `topic.summary {id, redo}` when the node makes them, with the full thread one switch away. It adds no method to `docs/app-api.json`.

## Test selection

- An apps-only diff against `origin/main` skips the Go suite in `optest run --in-place --full` (`docs/testing.md` §2).
- Swift tests run when a diff touches `apps/` or `docs/app-api.json`.
- Nothing runs Xcode on a Go-only change.
- No CI workflow exists in this repo; adding one is an owner edit.

## Mac access

No option is applied yet; options for building and testing the app:

- **A — Workers on the owner's Mac host** (rejected): the owner's real machine takes no worker jobs unless explicitly named.
- **B — A macOS VM** with its own `op` node and Xcode, with no access to the owner's keychain.
- **C — Hosted Mac** (CI macOS runners or a rented Mac).
- **D — Linux Swift toolchain** in the worker image for building and testing the Swift package.

Recommendation: **D** now for package logic, and **B** when the app target needs Xcode.

## Release and public snapshot

- `scripts/build.sh`, `op release add`, and the release gate cover `op` only. The owner ships the app through TestFlight and the App Store.
- The iOS app (with its widget) and the macOS app take their build number from `CURRENT_PROJECT_VERSION` (default `1` in `App/project.yml`); set it on the command line, e.g. `xcodebuild ... CURRENT_PROJECT_VERSION=$(git rev-list --count HEAD) archive`. Both apps declare `ITSAppUsesNonExemptEncryption` false, so uploads skip the Export Compliance prompt.
- `bin/publish-public` exports `apps/` in the public snapshot and refuses file names containing four consecutive digits (do not put `1024` in icon or asset file names).
- Excluding `apps/` from the public snapshot is an owner `exclude` entry.

## Signing and App Store credentials

- Signing certificates, provisioning profiles, and App Store credentials stay with the owner.
- No worker, container, binding, `op secret`, or repository file holds them.
- Workers always build with `CODE_SIGNING_ALLOWED=NO`.
- Who signs releases is a later security story requiring the owner's approval.
