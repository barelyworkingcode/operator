# Develop and test

Code is written on the host and tested in containers, away from the live node.

## Develop on the host

- One git worktree per task. Edit, commit and push on the host.
- No git or Claude credential enters any container. No git or Claude credential enters the test box.
- `scripts/build.sh` (needs Go and a git checkout) empties `dist/` and builds `dist/op-<os>-<arch>` (`.exe` on Windows) on the host. A scratch `HOME` keeps a built `op` away from `~/.op` and the live node.

## Bump the protocol

A release that raises `Proto` keeps `MinProto` at the previous release's `Proto`. A node one release behind then still reaches the chief, pulls its configuration and upgrades itself (`op release add`). Raise `MinProto` only in a later release, once every node runs the one that can upgrade itself, and in the same change remove the checks and `unknown_method` fallbacks that served the nodes below it. The stamps are `stampProto` and `stampMinProto` in `internal/protocol/version.go`.

## Sign the Mac build

On macOS, `scripts/sign-mac.sh [path]` signs `dist/op-darwin-arm64` with the first Developer ID Application identity in the login keychain (`OP_SIGN_IDENTITY` pins another), hardened runtime, entitlements in `scripts/op-mac.entitlements`. A stable signature lets macOS keep an Automation permission for `op`, which a child MCP server needs to drive Mail. It prints the Authority and TeamIdentifier lines and exits 1 with no identity or on any codesign failure; it never signs ad-hoc. It does not notarize, and `scripts/build.sh` stays unsigned. On the Linux chief host, `scripts/sign-mac-chief.sh` signs with `rcodesign` and verifies the signature (`rcodesign verify` plus chain, runtime and identifier checks); a release built and signed there still waits for the owner's Allow, since only the pipeline signs `SHA256SUMS` ([Check a release](#check-a-release)).

Release tags use the form `release-<YYMMDD.HHMM>` (for example `release-261129.1546`). Such tags never change a build id, because `scripts/build.sh` describes only `pre-testing-v2`.

## Release gate

- Queue "Operator - Release Gate" from Pipelines, Run, with the full 40-character sha of a commit on `main`. The pipeline checks out exactly that sha and runs the full suite on it.
- Only a clean run pushes the annotated tag `verified-<first 12 characters of the sha>`, whose message records the summary line, node and UTC time. The tag means that sha passed the full suite.
- A malformed sha, a sha not on `main`, or any failure or skip fails the run and pushes no tag.
- Before the first clean run, grant **Create tag** (`GitRepositories, CreateTag`) to the build service identity on the Operator repo (Project settings, Repositories, Operator, Security).
- Queue a red run again only after the red is triaged by [testing.md](testing.md).

To build a release, queue "Operator - Release" on `main`; it takes no input and runs no tests. It walks the first-parent history of `main` back from the queued commit and builds and signs the first commit that has both a green "Operator - Build & Test" run on `main` and a tag `verified-<first 12 characters of the sha>` that resolves to that same full sha. `build-id.txt` in the `op-release` artifact names the commit, and a warning says so when it is not the queued one. With no such commit, or when the Build & Test lookup fails, the run stops before building. The build starts from the Go build cache saved by an earlier release run on `main`; a cache failure does not fail the release.

To release from further back, choose an older `main` commit in the Run panel. The run uses the pipeline file of the commit you choose: a commit from before `pipelines/release.yml` had the "Pick the verified commit" step builds and signs that commit itself, with no verification.

## Check a release

The `op-release` artifact holds the five builds, `build-id.txt`, `SHA256SUMS` and `SHA256SUMS.sig`. `SHA256SUMS.sig` is the raw RSA PKCS#1 v1.5 / SHA-256 signature of `SHA256SUMS`, made with the Developer ID key. Check it in the unpacked artifact, with the public key from your own checkout of `origin/main`, never from the download:

```
openssl dgst -sha256 -verify <repo>/internal/release/op-release-signer.pub.pem -signature SHA256SUMS.sig SHA256SUMS && sha256sum --strict -c SHA256SUMS
```

Only exit 0 is a pass. Keep the files together: `op release add` of a chief reads the two files beside the builds.

`internal/release/op-release-signer.pub.pem` is the only copy of the pinned key; `op` embeds it and the pipeline checks its own signature against it before it publishes. The SHA-256 of its DER form (`openssl pkey -pubin -in <file> -outform DER | sha256sum`) is `afa6119d8ad3b2e94a09f9f7a5b469ad0c17e148f5e28f2442dc7a2ff8079365`. It comes from a signed Mac build:

```
rcodesign extract cms-pem op-darwin-arm64 | openssl pkcs7 -print_certs | awk '/^subject=/{p=/Developer ID Application/} p' | openssl x509 -pubkey -noout
```

A certificate renewed with the same key changes nothing here. For a new key, merge the new public key file, replace the signing certificate in the pipeline's Secure Files, then release a commit that holds the new file; in between, the pipeline stops at "Sign SHA256SUMS". The running `op` still pins the old key, so that one release needs the owner's Allow.

## Test in a container

Tests run through `go run ./e2e/cmd/optest` and never on the host. In a worker, use `optest run --in-place` for loopnet CLI packages. Run container worker tests with `go run ./e2e/cmd/optest run --pkg ./e2e/verbs/host --place docker`. See [testing.md](testing.md) for container and in-place test runs.

## Add a credential to an adapter

Declare it in the adapter's `Slots()` (`internal/adapter`). No other file changes. A slot has three fields, `Name`, `Form` and `Refreshable`, and says where the value goes with `Env`, or `Path` and `Mode`:

- `Name`: the secret's name in the chief's store, such as `codex-auth`. Add the value once on the chief with `op secret add <name>`.
- `Form`: `env` sets the variable `Env` in the harness's environment; `file` writes `Path` under the harness home that the adapter's `Home(env)` returns, with `Mode`, and removes it when the harness ends.
- `Refreshable`: true when the harness rewrites the credential while it runs. The node sends a changed file back to the chief (`credential.put`) while the session runs and as the harness exits.

A session on a container node (`OP_CONTAINER=1`) gets each slot the chief stores; a host session on a node that takes its configuration from a chief gets refreshable file slots only (replacing any file already at the slot path and removing it after sending any refreshed copy back when the last session ends). A binding of the same secret name or variable overrides an env slot (an env binding never suppresses a file slot). `op tool ls local --json` lists a tool's slots.
