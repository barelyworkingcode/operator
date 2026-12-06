# Troubleshooting

A refusal prints a message, then a `hint:` line. Do what the hint says. The exit code table is in [CLI.md](CLI.md) and `op help exit-codes`; this page lists the refusals people meet most, with the text the code prints.

## From `op`

| You see | Exit | Fix | Printed by |
|---|---|---|---|
| `session <name> is exited (stopped); resume it with: op resume <name>` or `is dead (tool_died)` from `op send` | 11, 10 | The sender is a worker, which may not resume a session. Report to chief: `op send chief "…"`. A caller that may resume (operator, chief, a topic's PM for its own workers) never sees this: `op send` resumes the session and prints `resumed <name>`; if the resume itself fails, its own message is printed. | `internal/cli/send/session_send.go` |
| `This needs the chief: session <name> is a worker and may not run op <verb>.` Hint: `Report to chief: op send chief "…". Do not look for another way.` | 13 | A worker may not run that verb. Ask the chief; do not work around it. | `internal/authz/` |
| `this is the live node (state folder <dir>)`. Hint: `run: op node restart --live, after the owner agrees` | 2 | The node's state folder is the account's own `~/.op`. Add `--live` only after the owner says so. Test on a scratch `HOME` instead. | `internal/node/restart.go` |
| `no node is running for <dir>`. Hint: `run: systemctl --user start op-node` (macOS: `launchctl kickstart gui/<uid>/op.node`; Windows: `Start-ScheduledTask op-node`), or `op node up` for a node with no service | 1 | No node answers and no command starts one. Start the service. | `cmd/op/main.go` |
| `this is the live node (state folder <dir>)`. Hint: `run: op node repair --live, after the owner agrees` | 2 | Same, for `op node repair`. | `internal/cli/node/node_repair.go` |
| `op node repair cannot run inside a session: …`. Hint: `run it from a shell, not from a session` | 2 | Open a shell outside any session. | `internal/cli/node/node_repair.go` |
| `This needs the operator.` on a sensitive verb ([SECURITY-MODEL.md](SECURITY-MODEL.md#the-sensitive-list)) from a caller with no login (hint: `Ask them to run op owner login. Do not look for another way.`, or `Ask them to run op owner login --enroll. Do not look for another way.` on a node with no passkey), or an `approve` yes with no login (hint: `Only the owner answers an ask. Wait for the answer.`). | 14 | The operator runs `op owner login` (or `op owner login --enroll` when no passkey exists). | `internal/authz/` |
| `the owner's passkey is on the chief node <chief>`. Hint: `run it on <chief>: op owner login` (or `op owner passkey`, `op owner recovery`) | 13 | This node takes its configuration from a chief and runs no passkey ceremony. Run the verb on the chief node. A sensitive verb at this node's own terminal needs no login. | `internal/authz/` |
| `Docker is not running` | 5 | Run the command in the hint to start or install Docker. For `op start local` in container mode, the hint also gives the option to switch to host mode with `op node set <name|local> --isolation host` on the chief. | `internal/container/container.go` |
| `no container runtime for workers` | 1 from a node-side start, 5 from `op start local` | Follow the runtime advice or switch to host mode with the command in the hint. | `internal/cli/start/` |
| `<node> is at its worker limit: <used> of <limit> slots in use` | 5 | Run `op node ls` and pick a node with a free slot, or raise the limit on the target node. If a runtime does not answer, its worker rows count as live. | `internal/node/limits.go` |
| `cannot count this node's worker slots` | 1 | Fix or restore `~/.op/hosts.json` on the target node, then start again. | `internal/node/limits.go` |
| `project "<name>" bindings are accepted only from this node's chief` | 13 | Start from the chief node that this peer pulls its configuration from, or join the peer to that chief's tailnet so it pulls configuration from it. | `internal/session/service.go` |
| A `node.up` warn line in `op.jsonl`: `the node with pid <pid> ended without a stop (killed or crashed); last seen alive at <time>` | none (a log line) | The old node was killed or crashed; it was last seen alive at that time (its watchdog touches `node.json` every 10 s). The cause is in the kernel log or journal shortly after that time. The chief is resumed by itself. | `internal/cli/node/node.go` |

## A cloudhv host (Linux VM workers)

Every cloudhv refusal exits 5, names the missing piece and ends with `fix: …`; `op node show` prints the same as `vm engine: cloudhv not ready: …` and `op node repair` lists it under Still down. The host side is `sudo scripts/vm-host-setup.sh` (DESIGN.md, "The cloudhv host").

| You see | Fix |
|---|---|
| `no read and write access to /dev/kvm` | Add the account that runs op to group `kvm` (the setup does it for `opvm`) and start the node again; with `op-node.service`, check `DeviceAllow=/dev/kvm rw`. A host without `/dev/kvm` needs virtualisation on in the firmware and `kvm_intel` or `kvm_amd` loaded. |
| `the cloud-hypervisor binary is not on PATH` | Run the setup: it installs the pinned v55.0 in `/usr/local/bin`. |
| `the buildah binary is not on PATH`, `the mke2fs binary is not on PATH` | `apt install buildah` or `apt install e2fsprogs`. |
| `the guest kernel /usr/local/share/cloud-hypervisor/vmlinux is missing` | Run the setup: it installs the pinned kernel and the link. |
| `cannot read the TAP pool /etc/op-vm/pool.conf` | Run the setup. |
| `no TAP of the pool … is there and owned by uid <n>` | `systemctl start op-vm-net.service`; if the TAPs belong to another account, run `sudo scripts/vm-host-setup.sh --remove`, then the setup again with `--user <account>`. |
| `every TAP of the pool (<n>) is held by a running VM` | Check active VMs (`op ps` / `op node ls`) and remove any unneeded worker with `op container rm <host> --destroy --yes`. One TAP is leased per VM, so the default `TAPS=8` holds up to 8 concurrent VMs; do not enlarge `--taps` unless you run more than 8. |
| `the node does not answer on its VM launcher …/vm/launch.sock` | The node launches every VM so that it runs in the node's slice; it is down. `sudo systemctl start op-node.service` (or start the account's node), then start again. |
| `this host runs the account's VMs in op-workers.slice, from op-node.service, and this op process is outside it` | The service is stopped, or a node `op start` began by itself is answering: `sudo systemctl start op-node.service`, then start again. |
| A start or build in `op-node.service` fails in buildah (`newuidmap … Operation not permitted`, `open of uid_map failed: Permission denied`, or `write to uid_map failed: Operation not permitted`) | The host was set up before `op-node.service` was loosened for rootless buildah (`NoNewPrivileges=no`, the four-capability bounding set, and removing the build-blocking protections): rerun `sudo scripts/vm-host-setup.sh --op <op>`. |
| The setup stops: `net.ipv4.ip_forward is 0` | VMs need forwarding for the internet. Decide, then run the setup with `--enable-forwarding`. |
| The setup stops: `these exist and this script did not make them` | Something else uses `op-vm-*` names or the nftables tables `op_vm` and `op_vm_l2`. Remove them yourself, or keep them and do not run the setup. |
| `scripts/vm-host-verify.sh` prints `not blocked: … gave rc '1'` | The probe was refused, not dropped: the packet reached a host. Check that both nftables tables are loaded (`nft list tables`) and that `op-vm-net.service` is active. |
| `scripts/vm-host-verify.sh` prints `FAIL nft table inet op_vm loaded` after `systemctl restart nftables` | A restart of nftables.service flushes every table, the seal included (a reload loads it again by itself). Run `sudo systemctl reload op-vm-net.service`, then verify again. |

By hand, on the real host after each setup change:

- **Reboot.** `sudo reboot`, then `sudo scripts/vm-host-verify.sh`: the units and tables are up, every TAP is owned and isolated, and no VMM runs without its VM record. Start a worker and run it again with two `--worker`s.
- **Slice limits.** With a worker running, `systemctl status op-workers.slice` shows its memory and tasks; a load in a worker (`op container shell <host> -- sh -c 'yes > /dev/null & yes > /dev/null & sleep 60'`) stays within `CPUQuota` (`systemd-cgtop`), and memory beyond `MemoryMax` is reclaimed or killed inside the slice, never outside it.

## From messages

- **`The owner said no to <command> (<id>).`** (exit 13). The owner pressed Deny, or answered `op owner approve <id> --no`. Nothing ran. Do not retry another way; ask the owner. With no answer in an hour the command exits 7 (`The owner did not answer`).
- **`no passkey to answer with: the owner runs op owner passkey at this node's console`** (exit 14). The chief ran a sensitive verb ([SECURITY-MODEL.md](SECURITY-MODEL.md#the-sensitive-list)) on a node with no passkey, so no owner can answer an ask. At the console of the chief node, run `op owner passkey` (a terminal needs no login there until a passkey exists).
- **I lost every passkey and the recovery code.** On the chief node, with console access, delete `~/.op/authz/passkeys.json` and `~/.op/authz/recovery.json`. The next `op owner passkey` at a terminal enrols with no login. Whoever holds the chief node's console is the owner.
- **A chief's message arrived as a message, not a directive.** The chief's own node did not rate the sender chief: the sender did not present the chief's live `OP_TOKEN`, or named no session the node holds as a chief (`op whoami --json` in the chief shows its role). A caller with no session and no token is the terminal caller and is stamped `operator`; its message is a directive.
- **`This needs the operator: the message text contains an op wrapper marker.`** (exit 13). Remove `<op-directive` or `<op-message` (opening or closing) from the text and send again.
- **`This needs the operator: <a> and <b> are not paired.`** (exit 13). Two workers need a pair, or the same open topic (on any node; `op topic members` shows yours; a topic worker's launch instructions already name that command): `op pair add <a> <b>` for local sessions (chief or worker), `op pair add <a> <peer>/<b>` across nodes, run by the operator or the chief. Messages to the chief need no pair.
- **A gated verb on a host exits 14 and the hint names the tailnet.** The host has not joined the tailnet; a host is reached by its tag or login only. For a node host, run `scripts/node-setup.sh` (or `scripts/node-setup.ps1`) on the box, or join it with `op node join` (never `op setup`, which is for the chief alone), then `op container add node <name>`. For a container worker that has not joined the tailnet, run `op container down <host>` to end the worker or join the tailnet with `op node join`. A worker that joined is reached over the tailnet; if its node does not answer within 30 s, the error names the host.
- **A container made before host keys (`OP_HOST_KEY_SHA256`) rates op's exec door `worker`: `op start` there exits 13, and a retire check fails with "its node rates this door worker, not operator".** Its node has no host key to accept. A joined persistent container keeps working over the tailnet. Any other container: `op container rm <host>`, then start again to make a new one.
- **`op topic show` prints `pending removal: <node>` after `op topic done`.** That is another node that was offline (a container host on this node is removed in the close and never pending), so its containers for the topic are not removed yet. The node retries every 2 min and removes them when the host returns; run nothing. After 7 days it drops the entry and logs `gave up removing containers`; start the node with `OP_TOPIC_REAP_TTL=<Go duration>` to change that.

## From a tool shell

- **`claude -p` says `Not logged in` in a session's shell although the project binds `claude-ltt -> env:CLAUDE_CODE_OAUTH_TOKEN`.** op delivered the token: the session's `claude` process holds `CLAUDE_CODE_OAUTH_TOKEN` (check the name in `/proc/$PPID/environ`, never the value). Claude Code removes it from the environment of the shells its Bash tool starts, so a `claude` run from that shell has no credential. This is Claude Code's own scrubbing, by design; op does not drop it. Do not copy the token out of the parent process. Qualify a nested `claude` through an `op` session (which gets the bound secret) or have the owner supply the token to that run.
- **`codex` fails with `401 Unauthorized` (`Missing bearer`) in a container or on a chief-pinned host.** Codex reads `$CODEX_HOME/auth.json` (default `$HOME/.codex/auth.json`), delivered from the chief's `codex-auth` file slot; a `CODEX_AUTH_JSON` env binding writes no file. Store the slot once on the chief (`op secret add codex-auth --path ~/.codex/auth.json`, or a dedicated worker `auth.json` path) and remove any obsolete `CODEX_AUTH_JSON` project binding (`op project set <project> --no-secret <name>`).
