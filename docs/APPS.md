# Client apps

Monorepo plan and rules for the iOS/macOS client app under `apps/`.

## Layout

- `apps/ios-macos/` holds a Swift package containing all app logic plus a thin Xcode app target for iOS and macOS.
- The Go tree stays at the repository root.

## API contract

- The app speaks the page API: HTTP sign-in and `/ws` frames (`docs/CLI.md`, `op page`).
- `docs/app-api.json` lists every relayed method and terminal control the page relay accepts. It lives outside `apps/` so any change to it runs the Go suite.
- `TestAppContract` in `internal/page` holds Go to `docs/app-api.json`. The first app story adds the Swift test against the same file.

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
- `bin/publish-public` exports `apps/` in the public snapshot and refuses file names containing four consecutive digits (do not put `1024` in icon or asset file names).
- Excluding `apps/` from the public snapshot is an owner `exclude` entry.

## Signing and App Store credentials

- Signing certificates, provisioning profiles, and App Store credentials stay with the owner.
- No worker, container, binding, `op secret`, or repository file holds them.
- Workers always build with `CODE_SIGNING_ALLOWED=NO`.
- Who signs releases is a later security story requiring the owner's approval.
