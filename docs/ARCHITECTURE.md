# Architecture

`op` is one Go program. Every host runs the same binary; what a host does depends on how it is set up. This page names the pieces and where each lives. The reasons are in [DESIGN.md](DESIGN.md) section 4 and the shape drawn there; the wire is in [PROTOCOL.md](PROTOCOL.md).

## The pieces

| Piece | Job | Code |
|---|---|---|
| Command line | Parses `op <verb>`, asks the local node, prints the answer and sets the exit code. | `cmd/op/`, `internal/cli/` (one package per verb group, shared parts in `internal/cli/base/`) |
| Node | The one long-lived `op` of a host. Listens on a local socket, runs the handlers, boots with the host. | `internal/node/` |
| Scheduler | Repeating node work runs as named jobs of one scheduler; `scripts/check.sh` keeps lasting tickers in `internal/schedule`, while a ticker that ends with its command stays beside it. | `internal/schedule/` |
| Schedules | Cron schedules: stored definitions and their last 20 runs, the 10-second `cron` job that starts a run in its minute, and the child `op` commands that execute it. | `internal/cron/`, `internal/cli/schedule/` |
| Sessions | Start, record, resume and stop the headless agent sessions of a node. Each session has a folder with `meta.json` and `state.json`. | `internal/session/`, `internal/adapter/` for each tool's headless protocol |
| Hosts and transport | Reach a host: this one, over the tailnet, or by container exec for bootstrap. | `internal/transport/`, `internal/hosts/`, `internal/container/`, `internal/container/execdriver/`, `internal/driver/`, `drivers/` |
| Mesh | Joins nodes over the tailnet and forwards a call to a peer. | `internal/mesh/`; the Tailscale client is confined to `internal/peernet/tsnet/`, and `internal/tsapi/` is the stdlib HTTP client for join keys |
| Port maps | Forward a loopback TCP port of one node to a loopback port of another: `port.add` on each end, then one `port.dial` byte stream per accepted connection. A map is in memory only; a share is kept in `~/.op/shares.json`, and a worker container pulls the `--containers` ones from the chief. | `internal/portmap/`, `internal/cli/port/` |
| Page | The workspace page: a loopback HTTP server that relays one browser WebSocket to the nodes. | `internal/page/`, assets in `internal/page/static/` |
| Authz | Rates every request against one verb table: who may do what. | `internal/authz/` |
| Owner | The owner's identity: passkeys, the recovery code, logins, device links, the page credential and the ask cards. | `internal/owner/` |
| Chief | The chief of staff: an ordinary session with the operator role, plus the folder it reads. | `internal/chiefdir/`, `internal/session/chief.go` and `internal/session/chief.md` |
| Notify | Tells the owner when a session needs them, stalls or dies. | `internal/notify/` |
| Secrets | The owner's secret store. | `internal/secret/` |
| Chief-only config | Every joined non-chief node finds the chief, takes its configuration and secrets into memory, and backs up then drops leftover local config (`*.pre-chiefpin`): the find, the pull job and its nudge (`config.sync`), `config.pull`, the gate and the secret store that reads the chief's values. | `internal/chiefpin/`, `internal/fleet/` |
| Services | Named commands a node offers (`op service`). | `internal/service/` |

The wire shapes and error codes are in `internal/protocol/`.

## How they connect

- **You to a node.** A verb in `internal/cli/` opens the node's local socket through `internal/client/` and speaks the framed protocol of [PROTOCOL.md](PROTOCOL.md). A verb that finds no node exits 1 and names the service command.
- **A CLI to a worker container.** By default, `op start local <tool> --dir <dir>` creates a dedicated container with its own node and sends the start over container exec; starts with the same `--topic` share one container, found by its `com.barelyworkingcode.op.topic` label. The node setting `host` runs workers directly on the host.
- **Docker driver workers.** A node offers `container=driver:docker` to start workers, manual hosts and project hosts from a host-local image. The script uses Docker exec for the authenticated bootstrap pipe. See [Docker driver workers](CLI.md#docker-driver-workers).
- **A node to its sessions.** The node's session manager starts the tool through an adapter, as a child that outlives the terminal. The agent calls `op` too, and the node rates the caller by its own record of the session its `OP_TOKEN` belongs to, a token the node minted and keeps in memory when it started the session (SECURITY-MODEL.md, Identity).
- **A node to a node.** Over the tailnet, with the mesh's certificates. A call to a session on a peer is forwarded; the peer rates it again from the sender's stamp.
- **A node to a host it does not run on.** Over the tailnet; container exec only for bootstrap (DESIGN.md section 8).
- **A browser to a node.** The page signs in with a key, serves over the tailnet, and acts as an operator on the nodes it relays to (DESIGN.md section 11).
- **Every request.** After `hello`, the node's authz layer decides once, from the role table (`internal/authz/roles.go`). A refusal is `forbidden` or `login_needed` (see [SECURITY-MODEL.md](SECURITY-MODEL.md)).

## Five parts that hold the fleet together

- **The role table.** `internal/authz/roles.go` has one row per method and says which of chief, lead, worker and terminal may call it. The node checks it once per request, after `hello`. The few calls that need the owner's Allow are in `internal/authz/sensitive.go`. The rules are in [SECURITY-MODEL.md](SECURITY-MODEL.md).
- **Sync.** One node, the chief node, holds the configuration: projects, tools, secrets, MCPs and services. Every other node pulls it into memory with `config.pull`: when it starts or joins, every 10 minutes, and when the chief node nudges it (`config.sync`, or `op node sync` by hand). Nothing is pushed.
- **The scheduler.** Repeating node work runs as named jobs of `internal/schedule/`: `sync`, `upgrade`, `outbox`, `trash`, `sweep`, `watchdog`, `usage`, `notify`, `reap`, `replies`, `watch` and `cron` (which fires the schedules of `internal/cron/`). `op node jobs ls` lists them and `op node jobs run <job>` runs one now.
- **The release store.** `op release add` keeps the latest op build per platform on the chief node (`~/.op/releases/`). The chief serves it on tailnet port 7182 through Protocol Zero (`internal/zero`), a fixed read-only HTTP route no protocol change touches. A node that pulls from the chief upgrades itself from that build when no session is busy, and the kept `op-linux-<arch>` builds that worker containers use follow it.
- **Credential slots.** A harness adapter declares the credential slots it needs (an OAuth token, Codex's `auth.json`, agy's `antigravity-oauth-token`). A container node fills every declared slot from the chief with `credential.get` over the tailnet, and a host node that takes its configuration from a chief fills refreshable file slots only; a refreshed copy goes back with `credential.put` before the file is removed. Env slots stay in memory; a file slot is written before the harness starts (replacing any existing file) and removed when the last session ends.

## Where to look next

- A verb's behaviour: [CLI.md](CLI.md). A wire method: [PROTOCOL.md](PROTOCOL.md).
- The chief's folder and what it reads: [CHIEF.md](CHIEF.md).
- Features by door: [FEATURES.md](FEATURES.md). The tests: [testing.md](testing.md).
