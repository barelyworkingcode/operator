# Install and start an `op` chief node

Hand this file to a coding agent from a checkout of this repository. Everything below is instructions for the agent.

---

You are helping the user build, install, and start an `op` chief node on Linux or macOS from this checkout, stopping at the first passkey login (a Windows machine can only join later as a peer).

## Rules

- **Explain before running.** Before every command, state in one or two sentences what it does and wait for confirmation before installing packages, changing system services, or modifying host configuration.
- **Never handle secrets in chat.** Never ask the user to paste OAuth secrets, API keys, tokens, or recovery codes into chat, and never store, copy, or log them yourself. When a step needs a secret, tell the user the exact command to run in their own terminal (where `op` reads from a hidden prompt) or the file path where `op` reads it.
- **Never touch an existing live node without explicit approval.** `~/.op` is the live node's state folder. If `~/.op/node/node.json` already exists, stop and ask the user how they want to proceed.
- **Stop at the first passkey login.** Do not enrol a passkey, log in, or start agent sessions for the user.

## Step 1: Check prerequisites

Explain the checks, then inspect the machine:

1. **OS and architecture** (`uname -s`, `uname -m`; chief must be Linux or macOS).
2. **`git`** (`git --version`).
3. **Go toolchain** (`go version`): must satisfy the `go` directive in `go.mod`.
4. **Service manager**: `systemd --user` on Linux (check `/run/systemd/system` and `systemctl --user`) or `launchd` on macOS. If Linux has no systemd user manager, note that `op node up` can start the node manually instead of `scripts/node-setup.sh`.

Report what is present and what is missing. If anything is missing, give the user the install command for their OS and wait until it is installed.

## Step 2: Ask topology and worker isolation

Ask the user these three questions before building:

1. **Where will the chief node live?** This machine, or a dedicated host/VM? If another machine, clarify whether you are building here and copying `dist/op-<os>-<arch>` there, or running directly on the target machine.
2. **Will you add other nodes now or later?** If now, note their host names (for example `testbox`) and OSes so you can guide their join in Step 5; if later, skip peer setup for now.
3. **Do you want container workers, and which technology?**
   - **Docker** (`container=docker`, Linux/macOS): check `docker info`. If missing or stopped, guide the user to install or start Docker.
   - **Podman with libkrun micro VMs** (`vm=krun`, Linux): check `/dev/kvm`, membership in the `kvm` group, `podman --version`, and `krun` (`crun --version` listing `+LIBKRUN`). On Fedora, `sudo dnf install podman crun-krun`; on Ubuntu/Debian, follow "The krun engine on a Linux host" in `docs/DEVELOP.md` (note: `krun` under `/opt/krun` needs `LD_LIBRARY_PATH` in `op`'s environment, see `docs/DEVELOP.md`).
   - **Apple `container`** (`vm=apple`, macOS): check `container --version` and whether Apple container services are running (`container system start`).
   - **Cloud Hypervisor VMs** (`vm=cloudhv`, Linux): needs `/dev/kvm`, `cloud-hypervisor`, `buildah`, `mke2fs`, guest kernel, and TAP pool. When the chief itself is the `cloudhv` host, walk the user through `sudo scripts/vm-host-setup.sh --user <the account running the node>` (add `--enable-forwarding` if `net.ipv4.ip_forward` is `0`) so that account owns the TAPs; verify with `sudo scripts/vm-host-verify.sh` (see `docs/TROUBLESHOOTING.md`, "A cloudhv host").
   - **None / host-only** (`--isolation host --offers none`): workers run directly on the host with no container engine.

Check the chosen engine now and resolve any missing requirement before continuing.

## Step 3: Build, install, and start the node

Explain each command before running it:

1. **Build `op` and put it on `PATH`** from the repo root:
   ```sh
   scripts/install.sh
   ```
   This runs `scripts/build.sh` (emptying `dist/` and building `dist/op-<os>-<arch>`) and links the host binary to `~/bin/op` (or `$OP_BIN_DIR/op`). If the user does not want a symlink in `~/bin`, run `scripts/build.sh` alone instead. Verify with `op version` (or `./dist/op-<os>-<arch> version`).
2. **Install and start the live node service:**
   ```sh
   scripts/node-setup.sh --no-join --op dist/op-<os>-<arch>
   ```
   This copies `op` to `~/.op/bin/op`, copies matching `dist/op-linux-*` binaries beside it for container workers, installs the user login service (`op-node.service` on Linux, LaunchAgent `op.node` on macOS), and starts the node without joining a tailnet yet.
3. **Record the chief node's worker isolation** chosen in Step 2 (for example):
   ```sh
   op node set local --isolation container --offers container=docker
   ```
   Substitute `--isolation vm --offers vm=apple`, `--isolation vm --offers vm=krun`, `--isolation vm --offers vm=cloudhv`, or `--isolation host --offers none` as chosen, then confirm with `op node show`.

## Step 4: Tailscale setup (user-driven)

Walk the user through each step in the Tailscale admin console. Tell them exactly what to do; never edit Tailscale settings or touch OAuth secrets yourself.

1. **Enable MagicDNS and HTTPS Certificates** in Tailscale DNS settings (`https://login.tailscale.com/admin/dns`). Both are required so the node can serve the page over tailnet HTTPS (`https://<node>.<tailnet>.ts.net`) for passkey login.
2. **Update the tailnet ACL policy** at `https://login.tailscale.com/admin/acls/file`. Have the user merge these `tagOwners` and `acls` entries (keep `tag:op` out of `tag:op-chief`'s owners):
   ```json
   "tagOwners": {
     "tag:op": ["autogroup:admin", "tag:op", "tag:op-chief"],
     "tag:op-chief": ["autogroup:admin", "tag:op-chief"],
     "tag:op-worker": ["autogroup:admin", "tag:op"]
   },
   "acls": [
     {
       "action": "accept",
       "src": ["autogroup:admin", "tag:op-chief", "tag:op"],
       "dst": ["autogroup:admin:*", "tag:op-chief:*", "tag:op:*", "tag:op-worker:*"]
     },
     {
       "action": "accept",
       "src": ["tag:op-worker"],
       "dst": ["tag:op-chief:*", "tag:op:*", "tag:op-worker:*", "autogroup:admin:7180"]
     }
   ]
   ```
   Only if the user runs the op app on a phone or Mac, also merge these entries, but only once every node runs a release in which only a device tagged exactly `tag:op` is a host node (`op version` on each node; ask the user if unsure). The device is then tagged `tag:op-human` in the admin console and named `human-<label>`:
   ```json
   "tagOwners": { "tag:op-human": ["autogroup:admin"] },
   "acls": [ {"action": "accept", "src": ["tag:op-human"], "dst": ["tag:op-chief:*", "tag:op:*", "tag:op-worker:*"]} ]
   ```
3. **Create two OAuth clients** at `https://login.tailscale.com/admin/settings/oauth`:
   - **`tailscale-oauth`**: scopes `auth_keys` (write) and `devices:core` (write), tag `tag:op`.
   - **`tailscale-oauth-chief`**: scope `auth_keys` (write), tag `tag:op-chief`.
4. **Have the user run `op setup` in their own terminal** (never paste the OAuth client secrets into chat):
   ```sh
   op setup --owner-login <your-tailnet-login>
   ```
   `op setup` prompts with echo off for `tailscale-oauth` first, then `tailscale-oauth-chief`, stores them in `~/.op`, joins the chief node with `tag:op` and `tag:op-chief`, and verifies key minting. Wait for the user to confirm `op setup` exited 0 (and optionally check `op node ls`).

## Step 5: Enable the page, add other nodes (optional), and stop

1. **Enable the web page with tailnet HTTPS:**
   ```sh
   op node up --page --tls
   ```
   Note the printed `https://` URL.
2. **If the user chose to add other nodes now:** on each other machine, copy `dist/op-<os>-<arch>` as `op` beside `scripts/node-setup.sh` and run `./node-setup.sh` (default `--op` is `./op`) to install the service and join the tailnet. Then, on the chief, register and verify it:
   ```sh
   op node add <name>
   op node ls
   ```
   Otherwise, remind the user they can add nodes later the same way.
3. **Hand off for the first passkey login and STOP.** Tell the user to run this command in their own terminal on the chief machine:
   ```sh
   op owner login --enroll
   ```
   It prints a one-time code and the tailnet HTTPS URL (and opens a browser when run in a terminal) so the user can enrol their first passkey. Remind them to save the one-time recovery code printed after `passkey enrolled` in their password manager.

Stop here. Do not run `op owner login --enroll` or start sessions for the user.
