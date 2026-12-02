# The full suite on a test tailnet

Day to day the suite runs on loopnet (`--net loop`, the default). `--net tailscale` runs the same `--full` set with the nodes on a
test tailnet instead. The wire set (`./e2e/wire`) is never part of `--full`; run it with `--pkg ./e2e/wire --net tailscale`.

## How to run
```
export TS_DEV_CLIENT_ID=... TS_DEV_KEY=... TS_DEV_TAILNET=...
go run ./e2e/cmd/optest run --full --net tailscale
```
Export `TS_DEV_CLIENT_ID`, `TS_DEV_KEY` and `TS_DEV_TAILNET` for a test tailnet you own (or set `~/.config/op/dev-tailnet`).
A worker container can run the wire suite in place with
`go run ./e2e/cmd/optest run --in-place --pkg ./e2e/wire --net tailscale`. Bind
`TS_DEV_KEY`, `TS_DEV_CHIEF_KEY`, `TS_DEV_CLIENT_ID` and `TS_DEV_TAILNET` on the worker project. In place, the runner
falls back to `TS_DEV_TAILNET` when `~/.config/op/dev-tailnet` is absent and exits 2 if the required settings are missing.
Both paths check the expected tailnet before starting fixture nodes and delete the run's devices at the end.
Any devices left cause exit 1. The summary line prints the skip count:
`optest: pass P fail F skip S (K packages) up .. tests .. down ..`. Each skipped test prints its `--- SKIP` line and reason.

## What is skipped, and why
A skip is made by `fx.LoopOnly(t, why)` or `fx.TailscaleOnly(t, why)`; there are no other skips. Under `--net tailscale`:

| Test | Package | Why |
|---|---|---|
| `TestLoopDiscovery`, `TestLoopIdentity`, `TestLoopForward`, `TestLoopLeave`, `TestLoopRejoin` | `e2e/channel` | loopnet's timing table; `./e2e/wire` runs it on the tailnet |
| `TestLoopMCPListener` | `e2e/channel` | asserts the plain (non-HTTPS) listener of loopnet; on the tailnet it is HTTPS |
| `TestJourneyWorkerTag` | `e2e/journeys` | loopnet tags are tested without Tailscale |
| `TestPeerTopicWorkerReachesPM` | `e2e/verbs/host` | the holding node is a loopnet name in front of the peer |
| `TestPeerContainerProjectStart`, `TestPeerContainerProjectStartDedupesDeliveredSecret` | `e2e/verbs/host` | the peers meet on loopnet |

That is 10 skips under `--net tailscale` (plus any test calling `fx.DuplicateDevices`, which writes device records into the loop registry). Under `--net loop` there are currently no skips (`fx.TailscaleOnly` has no callers).

Branched, not skipped:
- `TestNodeJoinOK` (e2e/verbs/nodemesh) joins with a minted key (`fx.JoinKey`, `node join --key-stdin`) instead of `--loop`, and waits 90 s
  for the node to show online instead of 30 s.
- `fx.StartNode` already joins with a key on a tailnet run, under the name `optest-<run>-<dir>`.

- `fx.HoldMCP` (used by `TestMcpBridgeOK` and the tools journey) waits up to 90 s for the node's MCP listener to be `listening`, polling
  `op mcp ls --json` every 2 s. On the tailnet the listener is `pending` until its HTTPS certificate is prewarmed (about 35 s observed). No
  skip; on loopnet there is no wait.

## Expected duration
Loop: about 35 s wall for the full run. Tailscale: every node joins the tailnet and waits for peers, so expect several minutes more.
