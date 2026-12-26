# Known issues: native app (experiment)

## Crash: accessibility recursion in the Connect sheet (macOS)

- **Symptom.** `Operator-macOS.app` stopped with SIGSEGV, a stack overflow. Something read the accessibility tree of the Connect sheet while a pairing was being polled.
- **Stack, from the `.ips` on macos-lab.** `SwiftUI accessibilityLabel()` and `applyProperties` called each other with no end (`AccessibilityNode.resolvedRole` / `labelExposedAs`).
- **Change (b4705c32).** The pairing panel is now plain texts and buttons. It lost:
  - a custom `.accessibilityLabel` on the code;
  - `.textSelection`;
  - a spinner;
  - a relative-time text that redrew every second.

  The Connect sheet's address field is now one line, and its spinner is a text.
- **Status.** Not reproduced since b4705c32. The suspect was a self-resolving `accessibilityLabel`. If it comes back, keep the top frames above the recursion.

## Deny cannot be tested on a dev node

`scripts/devnode.sh --demo` makes question cards only. An owner ask needs a chief node's ask flow, and the dev node has none. So nothing on the dev node exercises Deny (`MeshStore.deny`). It is tested in core against `MockPage`.

## Ended sessions and Resume

- **What the node lists.** It lists every session it holds, including stopped and exited ones: `ps` rows with `state: exited` and a reason. `stop` ends the harness and keeps the record.
- **Where they show.** The page lists them, as on the web.
- **What can be resumed.** The node resumes a chat session. It refuses a terminal session ("a terminal session; it cannot be resumed"). So Resume shows for ended chat sessions only. An ended terminal shows its end, with no Resume.

## Notifications on an ad-hoc build

- **What is needed.** A local notification needs the `.app` bundle; `swift run` has none.
- **Not allowed.** When macOS refuses (UNErrorDomain 1, or the setting is off), Settings > Notifications says `Not allowed: System Settings > Notifications > Operator`. Allow it there, then reopen Settings. README, "The macOS app, with notifications".

## Offline, node restart, refused key

`Tests/OperatorCoreTests/OfflineTests.swift` drives the store through each case against `MockPage`.

- **Airplane mode.** The socket drops and retries back off: 1 s, 2 s, up to 30 s. The sessions, transcripts and inbox already read stay on screen. When the device has a network again, the app retries at once (`NetworkWatch`).
- **Node restart.** Like airplane mode, with the connect refused until the page is back. ps, the inbox and every open transcript are read again, so a reply that landed meanwhile shows.
- **Terminal.** The stream dies with the socket. The pane shows `offline` and reattaches when the connection is live again; the node replays the screen. A node drop of the stream while connected (for example "read too slowly") reattaches at once with the replayed screen.
- **Refused key (revoked device, expired cookie).** The page answers the upgrade 401. The store stops, sets `credentialRefused`, and does not retry. The page shows its own error; Settings > Connection signs in or pairs again. On a tailnet source the Mac web workspace starts the store again once the embedded tailnet runs, since a dial made before it ran may have left through the system network and been refused.
- **A send cut off by the drop.** The page API has no client message id to dedupe on, so the store marks the copy `interrupted` (it may have arrived), not failed, and adds the session to `settling`. On reconnect, the transcript read runs before Retry is enabled (`canRetryInterrupted`), settling the copy if the node holds it and enabling Retry only after that read completes. A refusal from the page (`WireError`) is certain and shows as failed.

## Direct `tag:op-human` admission on the chief

The browser passkey pairing ceremony (`/app/pair`, `Op-Device` key, Secure Enclave approve key, signed ask-yes, and signed terminal take) has been removed from the native app. The app now joins the tailnet once via embedded `tsnet` (`human-<label>`, `tag:op-human`) and connects directly to `https://<chief>.<tailnet>.ts.net:8443/ws`.

- **Chief-side follow-up:** Chief-side issue tracks admitting `tag:op-human` directly on the tailnet HTTPS listener without pairing or approve-key signatures.
- **Dev testing:** Loopback dev nodes (`scripts/devnode.sh`, `scripts/integration.sh`) continue to work via key links and bypass the embedded `tsnet` proxy automatically.

