# Operator: roadmap

Status: open work only. Section numbers refer to [DESIGN.md](DESIGN.md).

## Later, when a need appears

Not ordered; each waits for the thing that justifies it.

- Session runner out of process, so a node restart keeps agents, the second
  time a restart costs a real turn of work (§5, §20).
- Rollback after the swap for a container host, whose node is its main
  process (§5, §8).
- A node volume for containers made before the node volume existed, so
  `op template apply` keeps their device (§8).
- Node-built `op-data` blocks inside a directive or message, for a chief
  relaying a worker's words (§14).
- `secret deploy --as file`: a copy of a secret put on a host outside any
  launch, for a tool that reads its own file (§13).
- Per-node domains and hard boundaries (§14).
- A per-node MCP registry: a node publishes MCP servers it can expose (mail
  on one machine, used from another) behind an access grant, possibly a
  Tailscale grant capability read with each caller's identity.
- Keychain secret store (§13).
- Clickable OSC 8 links in the Terminal view (§11).
- Another page sign-in behind the same seam: a password or a QR code (§11).
- Native app: a Swift shell around a web view and the page package compiled
  with `gomobile`, Tailscale embedded, Apple push as a notifier (§11).
