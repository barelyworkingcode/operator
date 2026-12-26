# Native app: device checklist

Steps for the owner to run the app on a real iPhone (and a Mac), connect directly to a **development chief** over embedded `tsnet` (`tag:op-human`), and check what only a device can show: Face ID lock, Live Activities, and iOS notifications.

Never use the live chief or `~/.op` here. The node is a development node (AGENTS.md): a lab VM or a scratch `HOME`, on the dev tailnet.

No browser passkey pairing ceremony or Secure Enclave approve key is required: the app joins the tailnet once via embedded `tsnet` (`human-<label>`, `tag:op-human`) and connects straight to the chief's tailnet HTTPS `/ws`.

Tick each box, and note what you saw where it differs.

## 1. What you need

- [ ] **A Mac** with Xcode 16 or later, XcodeGen (`brew install xcodegen`), and an Apple developer team. A personal team is enough to run on your own phone.
- [ ] **An iPhone** on iOS 17 or later, with Face ID. Reach the **dev tailnet** in one of two ways:
  - **Option B (recommended, embedded tailnet):** No system Tailscale app required. Mint a one-time, pre-authorized, non-ephemeral auth key tagged `tag:op-human` in the Tailscale admin console; the app joins in-process as `human-<label>` and drops the key immediately after join.
  - **Option A (system Tailscale app):** Tailscale app signed in as your own untagged login, or as a device tagged `tag:op-human` and named `human-<label>`.
- [ ] **The dev tailnet:** MagicDNS and HTTPS Certificates on. The page's tailnet HTTPS needs both.
- [ ] **A passkey you can tap:** on the iPhone (iCloud Keychain), or on another device that can sign in by QR code.

## 2. The development node

The pairing routes are on `main` and not on the experiment branch. So build the node from `main`. `apps/native/scripts/devnode.sh` cannot pair: its node is on loopnet over plain HTTP, and pairing answers only on the tailnet HTTPS listener.

1. [ ] Build op from `main`:
   ```
   git fetch origin && git worktree add /tmp/op-main origin/main
   cd /tmp/op-main && scripts/build.sh    # dist/op-<os>-<arch>
   ```
2. [ ] Start it the way a development node runs: a lab VM, or a scratch `HOME`, joined to the dev tailnet, on a free port. Run every `op` command below against that node, never against `~/.op`.
3. [ ] Turn on the page and its tailnet HTTPS:
   ```
   op node up --page --tls
   ```
   Note the HTTPS address it prints: `https://<node>.<tailnet>.ts.net:8443`. If it names a problem (no MagicDNS, no certificates), fix the tailnet first.
4. [ ] Enrol a passkey on this node:
   ```
   op owner login --enroll
   ```
   Open the URL it prints and create the passkey. Pairing ends only with a tap of this passkey.
5. [ ] Admit the phone, and the Mac if you will pair it too. Find their names in `op node ls`, then:
   ```
   op node up --page --tls --tailnet-signin require --tailnet-signin-device <phone> [--tailnet-signin-device <mac>]
   ```
   In `require` mode, every device that opens this page over the tailnet must be listed, including the browser where you tap the passkey.
6. [ ] Give it something to show: one or two chat sessions with a tool installed on the node (`op start local <tool> --dir <dir> --name chat1`), and one terminal session. A session that asks a question fills the inbox.

## 3. Build the app onto the iPhone

1. [ ] On the experiment branch, build the embedded tailnet XCFramework and generate the project:
   ```
   cd apps/native
   scripts/build-tsnet.sh --apple
   cd App && xcodegen
   ```
2. [ ] Open `Operator.xcodeproj`. For **Operator-iOS** and **OperatorWidgets**, in Build Settings:
   - set **Code Signing Allowed** to Yes (the project ships with No for unsigned CI builds);
   - in Signing & Capabilities, pick your **Team**, with automatic signing.

   With a personal team, the bundle ids may have to change. Keep the widget's id under the app's: `<app id>.widgets`.
3. [ ] Edit the scheme **Operator-iOS** and set Run to the **Release** configuration. App lock is off until Settings, Lock, **Require Touch ID / Face ID** is on, in any build; `OP_APP_LOCK=1` in the scheme's environment forces it on.
4. [ ] Run on the phone. With a personal team, trust the developer under Settings, General, VPN & Device Management.

## 4. Join embedded tailnet and connect

1. [ ] Operator opens on "No page to load from". Tap **Connect to a Node**, then **Connection → Chief (Embedded Tailnet)** and fill in:
   - **Chief address:** `https://<node>.<tailnet>.ts.net:8443`
   - **Device label:** e.g. `iphone` (preview shows `human-iphone`; `op-*` is rejected)
   - **One-time auth key (`tag:op-human`):** paste the single-use key minted in the Tailscale admin console (dropped immediately after join, never stored).
2. [ ] Tap **Join & Connect**. Status transitions `Joining…` → `Connected as human-iphone · 100.x.y.z`, and the app connects straight to `/ws`.
3. [ ] Quit and reopen Operator: it rejoins automatically from its local `tsnet` state directory and reconnects to the chief without asking for another auth key.

## 5. Check on the iPhone

**Lock (D3)**

- [ ] With Settings, Lock, **Require Touch ID / Face ID** off (the default), quit and reopen: the page shows with no Face ID prompt.
- [ ] Turn it on: the app locks and Face ID asks; after unlocking, Settings shows the idle minutes and Lock now.
- [ ] Quit the app and open it again: Face ID asks before anything shows.
- [ ] The app switcher shows a blur, not the page.
- [ ] Leave the app longer than Settings, Lock, idle minutes: it locks.
- [ ] Turn it off: the idle minutes hide; leave the app past them, then quit and reopen: no lock, no prompt.

**Inbox and sessions (on the page in the app)**

- [ ] A question on the node shows in the inbox within a second or two.
- [ ] Go with it and Answer work. The item leaves the inbox.
- [ ] The page's Sessions list and search narrow the list. A session that needs you sorts first.
- [ ] An ask (a sensitive call a chief session makes; `internal/authz/sensitive.go` lists them) shows with **Allow**. Allow answers it in the app, with no browser and no further Face ID, and the ask leaves the inbox.
- [ ] A release-grant ask (`op owner approve --release-grant` from the chief) shows with **Allow**. Allow in the app, in the Inbox or on the page card, approves it with no passkey: the chief prints `release grant signed: rg-…`, and the next clean `op release add` runs with no ask.
- [ ] On the app's page (iOS and Mac), Allow on an ask card answers it with no passkey prompt and no `NotAllowedError`; the command runs.

**Notifications (D6: local while the app is open, Apple push when it is closed)**

- [ ] Allow notifications when asked. Settings, Notifications shows the status, and "Send a test notification" shows a banner.
- [ ] Settings, Notifications, Apple push reads `registered (production)`. After `op page apps rm <push id>` on the chief, bringing the app to the front lists `push production` again in `op page apps`.
- [ ] With the app open on another screen, a new question raises a banner and a haptic.

**Live Activity**

- [ ] With an item in the inbox and the app open, lock the phone. The lock screen shows the count and the oldest question.
- [ ] On a phone with a Dynamic Island, it shows there. Tapping it opens that session.
- [ ] Answer that question on the web page with Operator in the background, then force-quit; open Operator each time. The inbox activity is gone once the inbox refreshes.
- [ ] Settings, Operator, Live Activities must be on.
- [ ] Close the app for an hour: the activity says to open Operator to refresh. It does not update on its own (D6).

**Session and terminal (on the page in the app)**

- [ ] Open a chat pane. Send a message: it shows, then a reply.
- [ ] Open a terminal pane. Take, then the keyboard button: keys reach the session. Release hands them back.
- [ ] The take is signed: the status shows live, not "view only: the take signature does not verify". Release and Take again: each take is signed over a fresh challenge.

**Rail (phone landscape, or a foldable's cover screen)**

- [ ] The rail's buttons sit centred on the right edge; with the keyboard up they sit at the bottom, right above it, none behind it.
- [ ] In a session with an empty box, the mic sits above `+`; typing turns it into Send in the same place.
- [ ] Zoomed into a session, Back sits at the top of the rail, below the clock and Wi-Fi, not touching the mic. With the keyboard up Back is gone, and Send sits above `+`, below the status bar. Tapping Back returns to the session list, as `‹ Sessions` does; on the list, Back is gone.

**Offline**

- [ ] Airplane mode on: the page shows its offline state, and what was read stays on screen.
- [ ] A send while offline shows the page's failed state with Retry.
- [ ] Airplane mode off: the app reconnects within a few seconds without a tap. Retry then sends.
- [ ] Restart the **dev** node (`op node restart`; never `--live`). The app reconnects, and a reply that landed meanwhile shows in the open session.

**Revoke**

- [ ] Remove `human-iphone` in the Tailscale admin console: network reach stops immediately.
- [ ] In the app, Settings → Embedded tailnet → **Forget tailnet** logs out and deletes the local `tsnet` state directory.

**Text size**

- [ ] Settings, Accessibility, Display & Text Size, Larger Text, to the largest size. The classic page text grows with the iOS Text Size (not only its own size setting), Settings wraps and the mode row scrolls instead of cutting off, and nothing overlaps; the page's Reading size multiplies the iOS baseline, so S/M/L/XL still step apart at the largest iOS size.
- [ ] Repeat in dark mode.

## 6. The Mac

1. [ ] Build the scheme **Operator-macOS**. It is ad-hoc signed, which is enough for notifications. For the Keychain and the approve key, sign it with your team instead (Signing & Capabilities, automatic): an ad-hoc app may be refused Keychain writes (`-34018`).
2. [ ] The Mac is on the dev tailnet and listed in step 2.5. Pair it as in section 4. The passkey tap is in the Mac's browser, with Touch ID.
3. [ ] Check the keyboard. Each shortcut has its entry in the menu bar:
   - [ ] ⌘K opens the page's Quick Jump
   - [ ] Go › ⌘1 to ⌘9 open that session's pane on the page
   - [ ] Go › Next Session (⌃.) and Previous Session (⌃,) move between panes
   - [ ] ⌘+ (and ⌘=), ⌘- and ⌘0 zoom the page in the main and session windows, the native terminals stay on their panes, and the zoom is kept after a relaunch; ⇧⌘T takes or releases the terminal keys
   - [ ] ⇧⌘K opens Settings, Connection
   - [ ] View › Reload Page (⌘R) reloads the page of the window in front
4. [ ] The menu bar extra lists the inbox. **Settings…** opens Settings and **Quit Operator** quits. The Dock badge shows the count.
5. [ ] A pane's ⋯ › **Open in window** opens that session alone in its own window, with **Dock Back**.

## 7. Clean up

- [ ] `op page apps rm <id>` for each paired device.
- [ ] In each app, Settings, Forget this device.
- [ ] Take the phone and the Mac off `--tailnet-signin-device`, or turn tailnet sign-in off on the dev node: `op node up --page --tls --tailnet-signin off`.
- [ ] Stop and remove the dev node as usual. Remove the worktree: `git worktree remove /tmp/op-main`.

## 8. Report

For each unticked box, send:

- what you did and what you saw;
- a screenshot;
- the app's log from Console.app (subsystem `com.barelyworkingcode.operator`), or on a Mac:
  ```
  log stream --predicate 'subsystem == "com.barelyworkingcode.operator"'
  ```
