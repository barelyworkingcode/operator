# The tailnet suite on a test tailnet

Day to day the full suite runs on loopnet (`--net loop`, the default). `--full --net tailscale` runs only op's own tailnet integration points (`./e2e/wire`, 7 tests) on 1 lane and nothing else; every other package runs on loopnet in the plain `--full` run.

## How to run
```
# In a worker container (dev tailnet bound on the worker project):
go run ./e2e/cmd/optest run --in-place --full --net tailscale

# In a box on the host:
export TS_DEV_CLIENT_ID=... TS_DEV_KEY=... TS_DEV_TAILNET=...
go run ./e2e/cmd/optest run --full --net tailscale
```
Export `TS_DEV_CLIENT_ID`, `TS_DEV_KEY` and `TS_DEV_TAILNET` for a test tailnet you own (or set `~/.config/op/dev-tailnet`).
In a worker container, bind `TS_DEV_KEY`, `TS_DEV_CHIEF_KEY`, `TS_DEV_CLIENT_ID` and `TS_DEV_TAILNET` on the worker project. In place, the runner falls back to `TS_DEV_TAILNET` when `~/.config/op/dev-tailnet` is absent and exits 2 if the required settings are missing.
Both paths check the expected tailnet before starting fixture nodes and delete the run's devices at the end.
Any devices left cause exit 1 (`devices left: 0`). The summary line prints the counts:
`optest: pass 7 fail 0 skip 0 (1 packages) up .. tests .. down ..`.

The real-engine pass is not appended on the tailnet; it prints `optest: real-engine pass skipped: --net tailscale runs the tailnet set only`. This drops the real VM worker's tailnet join check (`TestStartCloudHVWorker`) from the default tailnet run. Run it on demand with `--kvm --pkg ./e2e/verbs/host --run TestStartCloudHVWorker --net tailscale`.

## What `--full --net tailscale` covers
`./e2e/wire` proves op's own tailnet integration points:
- **Enrolment** (`fixture up --net tailscale`): `op1` joins with a minted `tag:op-chief` key and `op2`/`op3` with `tag:op` keys (`node join --key-stdin`).
- **Discovery & identity** (`TestTailDiscovery`, `TestTailIdentity`): peer listing (`tsnet` `Peers`) and `WhoIs` device identity.
- **Traffic** (`TestTailForward`): `op ps` and a ~1 MiB `op send` across nodes (`Listen`/`Dial`).
- **Down & rejoin** (`TestTailLeave`, `TestTailRejoin`): `op node down` and SIGKILL show offline; `op node up` rejoins under the same name.
- **Setup & leave device removal** (`TestSetupOK`): `op setup` with OAuth secrets, key minting (`tsapi`), chief join, and `op node leave --json` returning `"left": true` and `"device_deleted": true`.
- **Tags** (`TestContainerSetSecretOK`): a `tag:op` host node finds the `tag:op-chief` chief by tag and pulls its row's secret.
- **Teardown** (harness device sweep): every device of the run is deleted (`devices left: 0`).

Every other test (verbs, journeys, channel, page, unit tests) runs on loopnet through the same `peernet.Network` interface in `--full`.

## Running non-wire packages on the tailnet (`--pkg <list> --net tailscale`)
Passing `--pkg <non-wire> --net tailscale` still runs any package on the tailnet (with scoped lanes `OPTEST_PEER_PREFIX=optest-<run>-<i>-` in place when `--lanes > 1`). In those runs, `fx.LoopOnly(t, why)` skips loop-only tests (each prints `--- SKIP` and its reason):

| Test | Package | Why |
|---|---|---|
| `TestLoopDiscovery`, `TestLoopIdentity`, `TestLoopForward`, `TestLoopLeave`, `TestLoopRejoin` | `e2e/channel` | loopnet's timing table; `./e2e/wire` runs it on the tailnet |
| `TestJourneyWorkerTag` | `e2e/journeys` | loopnet tags are tested without Tailscale |
| `TestPeerTopicWorkerReachesPM` | `e2e/verbs/host` | the holding node is a loopnet name in front of the peer |
| `TestPeerContainerProjectStart`, `TestPeerContainerProjectStartDedupesDeliveredSecret` | `e2e/verbs/host` | the peers meet on loopnet |

That is 9 skips under `--pkg` with `--net tailscale` (plus any test calling `fx.DuplicateDevices`). Under `--net loop` there are currently no skips (`fx.TailscaleOnly` has no callers).

## Expected duration
- `--full --net tailscale` (`./e2e/wire`, 1 lane): about 45 s wall (target under 90 s).
- `--full` on loopnet: about 2.5-3 min wall in place with parallel CLI + page lanes (see [testing.md](../testing.md#2-how-to-run)).
- `--pkg <non-wire> --net tailscale`: every node joins the tailnet and waits for peers; in place (`--lanes 2`) uses scoped lanes (`-tags optest`, `OPTEST_PEER_PREFIX=optest-<run>-<i>-`), while `--lanes 1` forces single-lane.
