# Develop and test

Code is written on the host and tested in containers, away from the live node.

## Develop on the host

- One git worktree per task. Edit, commit and push on the host.
- No git or Claude credential enters any container. No git or Claude credential enters the test box.
- `scripts/build.sh` (needs Go and a git checkout) empties `dist/` and builds `dist/op-<os>-<arch>` (`.exe` on Windows) on the host. A scratch `HOME` keeps a built `op` away from `~/.op` and the live node.

## Bump the protocol

A release that raises `Proto` keeps `MinProto` at the previous release's `Proto`. A node one release behind then still reaches the chief, pulls its configuration and upgrades itself (`op release add`). Raise `MinProto` only in a later release, once every node runs the one that can upgrade itself, and in the same change remove the checks and `unknown_method` fallbacks that served the nodes below it. The stamps are `stampProto` and `stampMinProto` in `internal/protocol/version.go`.

## Sign the Mac build

On macOS, `scripts/sign-mac.sh [path]` signs `dist/op-darwin-arm64` with the first Developer ID Application identity in the login keychain (`OP_SIGN_IDENTITY` pins another), hardened runtime, entitlements in `scripts/op-mac.entitlements`. A stable signature lets macOS keep an Automation permission for `op`, which a child MCP server needs to drive Mail. It prints the Authority and TeamIdentifier lines and exits 1 with no identity or on any codesign failure; it never signs ad-hoc. It does not notarize, and `scripts/build.sh` stays unsigned.

Release tags use the form `release-<YYMMDD.HHMM>` (for example `release-261129.1546`). Such tags never change a build id, because `scripts/build.sh` describes only `pre-testing-v2`.

## Test in a container

Tests run through `go run ./e2e/cmd/optest` and never on the host. In a worker, use `optest run --in-place` for loopnet CLI packages. Run container worker tests with `go run ./e2e/cmd/optest run --pkg ./e2e/verbs/host --place docker`. See [testing.md](testing.md) for container and in-place test runs.

## Add a credential to an adapter

Declare it in the adapter's `Slots()` (`internal/adapter`). No other file changes. A slot has three fields, `Name`, `Form` and `Refreshable`, and says where the value goes with `Env`, or `Path` and `Mode`:

- `Name`: the secret's name in the chief's store, such as `codex-auth`. Add the value once on the chief with `op secret add <name>`.
- `Form`: `env` sets the variable `Env` in the harness's environment; `file` writes `Path` under the harness home that the adapter's `Home(env)` returns, with `Mode`, and removes it when the harness ends.
- `Refreshable`: true when the harness rewrites the credential while it runs. The node sends a changed file back to the chief (`credential.put`) while the session runs and as the harness exits.

A session on a container node (`OP_CONTAINER=1`) gets each slot the chief stores; a host session on a node that takes its configuration from a chief gets refreshable file slots only (replacing any file already at the slot path and removing it after sending any refreshed copy back when the last session ends). A binding of the same secret name or variable overrides an env slot (an env binding never suppresses a file slot). `op tool ls local --json` lists a tool's slots.

## The krun engine on a Linux host

`op project launch <p> --isolation vm` on Linux runs the project as a libkrun micro VM through rootless Podman. It needs a machine with `/dev/kvm`, an account in the `kvm` group, `podman`, and a `krun` runtime (crun built with libkrun). Fedora: `sudo dnf install podman crun-krun`. Ubuntu and Debian have no libkrun package, so build it. Tested on Ubuntu 26.04 x86_64 with Podman 5.7.0; these versions build from the public sources into `/opt/krun`, leaving the system crun alone:

```
sudo apt-get install -y podman cargo rustc libcap-dev libseccomp-dev libyajl-dev libsystemd-dev libjson-c-dev \
  go-md2man autoconf automake libtool pkg-config python3-pyelftools bc flex bison libelf-dev libssl-dev patchelf \
  clang llvm libclang-dev curl cpio rsync
git clone --depth 1 --branch v5.6.2  https://github.com/containers/libkrunfw
git clone --depth 1 --branch v1.19.8 https://github.com/containers/libkrun
git clone --depth 1 --branch 1.30.1 --recurse-submodules https://github.com/containers/crun
sudo mkdir -p /opt/krun && sudo chown "$USER" /opt/krun
(cd libkrunfw && make -j"$(nproc)" && make PREFIX=/opt/krun install)
(cd libkrun   && PKG_CONFIG_PATH=/opt/krun/lib64/pkgconfig make -j"$(nproc)" && make PREFIX=/opt/krun install)
(cd crun && ./autogen.sh && PKG_CONFIG_PATH=/opt/krun/lib64/pkgconfig \
  CPPFLAGS=-I/opt/krun/include \
  LDFLAGS="-L/opt/krun/lib64 -L/opt/krun/lib/x86_64-linux-gnu -Wl,-rpath,/opt/krun/lib64 -Wl,-rpath,/opt/krun/lib/x86_64-linux-gnu" \
  ./configure --with-libkrun --prefix=/opt/krun && make -j"$(nproc)" && make install)
ln -sf crun /opt/krun/bin/krun
/opt/krun/bin/crun --version        # must list +LIBKRUN
```

Put `/opt/krun/bin` on PATH, or install `krun` in `/usr/local/bin`, so Podman and op find `krun`. A prefix other than `/usr` also needs `LD_LIBRARY_PATH=/opt/krun/lib64:/opt/krun/lib/x86_64-linux-gnu` in the environment of op and podman: libkrun loads libkrunfw by name, and without it the VM exits the moment it starts and podman keeps no log. libkrunfw's build downloads a Linux kernel source tree and takes several minutes. Fix a `json-c` pkg-config error with `libjson-c-dev`. `uname -r` inside a krun VM shows the guest kernel (libkrunfw's, 6.12.109 for 5.6.2), not the host's.
