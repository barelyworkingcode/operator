# apps/ios-macos

iOS and macOS client app: a Swift package for all logic plus a thin Xcode app target. There is no package yet; this directory is prepared for the first app story.

Commands to come:
- Package build and tests: `swift build` and `swift test`
- App target build (unsigned): `xcodebuild ... CODE_SIGNING_ALLOWED=NO`

Rules:
- API contract: the app speaks the page API defined in `docs/app-api.json`. Keep Go and Swift in sync with it.
- Credentials: never handle, store, or reference signing certificates, provisioning profiles, or App Store credentials; workers build with `CODE_SIGNING_ALLOWED=NO`.
- Full plan and rules: [docs/APPS.md](../../docs/APPS.md).
