# How op is tested

Every test runs in a container, through one command: `go run ./e2e/cmd/optest`. A worker runs CLI, wire and page packages in its own container. Every run except `--kvm` and the appended real-engine pass has the fake engine `e2e/cmd/fakeengine` first on PATH as `docker`, (§5, Fake engine). Tests use separate state and leave the live node and its tailnet alone. Nothing runs `op` on the host outside a container. The plan and studies behind this are in `docs/testing/`. A box run uses whatever docker context or `DOCKER_HOST` is current.

## 1. Principle

Core rules:

- **One fixture per lane, three nodes, one box, once per run.** The runner provisions nodes `op1`-`op3` once per lane, runs every selected
  test against them, and tears each lane down once. `op1` runs the chief and has an operator login; `op2`, `op3` and a StartNode that joins the lane pin to its chief and hold no login (their console is the owner). Tests are order-independent and
  parallel-safe.
  Every node starts with a `host` minimum and `container=docker` in its isolation row: its own `local` row, and, for a node that joins the lane (the lane peers and StartNode), a row on the chief written by the fixture. A node a test joins later by hand (NoJoin then Join, or `op node join`) has no row until the test sets one. A test of container mode sets its own row.
- **A test drives op as a user would.** The owner, the chief, a lead or a worker, through `go run ./e2e/cmd/optest`.
  `e2e/verbs/<clipkg>/<verb>_test.go` has `TestXxxOK`.
- **A test checks the expected result.** It does not hunt for tricks, races or misuse: the user works with a frontier AI that
  follows op's hints. Happy example: `TestTopicNewOK` (the owner runs `op topic new <title> --json`, exit 0; `op topic show <id> --json`
  shows `"status":"open"` and a lead).
- **Happy path only.** Test that things work; do not write refusal, negative or failure tests (`TestXxxFails` is limited to evidence-backed cases and one role test per row). Check
  refusals by reading the code.
- **Extra tests need evidence and are happy paths only.** An `// evidence:` line names the real usage or bug.
- **The model is not under test.** The stand-in (`e2e/standin`) is the model; no test asserts on reply text.
- **Every test in a container.** A worker runs CLI, wire and page packages in place. The host builds, lints and coordinates box runs. The main suite needs no real container engine: op drives the fake engine (§5, Fake engine), while `--kvm` and the appended real-engine pass use real `docker` (§5, Real engine).
- **Full runs in a worker container.** Run `--in-place --full` in a worker container; the main pass runs on the fake engine (§5, Fake engine), and when `/dev/kvm` is read/write and `docker info` answers, optest appends (loopnet only) a single-lane real-engine pass against the real dockerd (§5, Real engine).
- **Test the app, not the wire.** The Tailscale wire suite (`./e2e/wire`) is small and runs with `--full --net tailscale` when channel code changes.
  loopnet is a lightweight envelope for local testing, not an adversarial security check.

## 2. How to run

```
go run ./e2e/cmd/optest run --in-place --full       # full run in a worker container; page packages follow [the page rule](#2-how-to-run)
go run ./e2e/cmd/optest run --in-place --full --net tailscale  # the tailnet set: ./e2e/wire
go run ./e2e/cmd/optest run --kvm --pkg ./e2e/verbs/host --run TestStartCloudHVWorker   # on a Linux KVM host: the tests built -tags kvm
go run ./e2e/cmd/optest run --full                  # in a box: verbs, channel, journeys, page and ./internal/... unit tests (on --net tailscale: ./e2e/wire)
go run ./e2e/cmd/optest run --pkg ./e2e/verbs/meta  # named packages; "..." works (expanded on the host)
go run ./e2e/cmd/optest run --pkg ./e2e/verbs/meta --run TestVersion   # narrow by regexp
go run ./e2e/cmd/optest run --pkg ./e2e/wire --net tailscale           # wire tests, dev tailnet
go run ./e2e/cmd/optest run ... --place docker|apple                   # container runtime
go run ./e2e/cmd/optest run ... --keep              # leave the box up; `box prune` removes it
```

- `--in-place` requires a managed op container (`OP_CONTAINER=1`). It accepts `--full` or `--pkg` and an optional `--run`.
- `--kvm` runs only the tests of files headed `//go:build kvm` (which no other run builds), with real `docker` on PATH instead of the fake engine; when `/etc/op-vm/pool.conf` is absent, `op` is built with `-tags vmtest` (skipping `buildah` and TAP-pool checks and booting VMs with `Network: false` so `TestCloudHVLifecycle` runs inside a nested-KVM worker VM without root, `buildah`, or TAPs; bare KVM hosts with `/etc/op-vm/pool.conf` build without `vmtest`). It needs `--pkg` (not `--full`), requires Linux with read and write access to `/dev/kvm`, and refuses a package with no kvm-tagged test. Outside a container it runs bare on a Linux KVM host (skipping the canary if the host has no op node); combined with `--in-place` (`OP_CONTAINER=1` still required) it runs targeted real-engine tests inside a nested-KVM worker VM. A KVM host for cloudhv VMs is set up with `sudo scripts/vm-host-setup.sh --user <the account that runs optest>`, so the TAPs are that account's. `--net tailscale` (with the dev tailnet bound, as in place) adds the worker's tailnet join to `TestStartCloudHVWorker`; with loopnet the VM cannot see the registry folder, so no join is checked.
  Page packages run in place, with the browsers of the worker image (`PLAYWRIGHT_BROWSERS_PATH`, default `/opt/pw-browsers`; with none, optest exits 2 and prints the install command).
  It also refuses `--place`, `--keep`, `--cover` and any run folder inside the caller's `~/.op`.
  `OPTEST_PW_ROOT` selects another playwright-core folder; the suite is pinned to 1.64.1 (Browser.Containerfile) and in place warns on another version: WebKit of 1.65.1 sends no cookie with the manifest request, so `TestPageLoads` fails with a 401. Install `playwright-core@1.64.1` (exact) in the worker template.
  `OPTEST_TMP` selects the parent of the private run folder.
- **Page rule (`--in-place --full`).** optest lists the files changed against the merge base with `origin/main` (committed, working tree, untracked) and leaves out the `e2e/page/...` packages unless a changed path equals or lies under one of: `internal/page`, `internal/cli/page`, `internal/cli/mockup`, `e2e/page`, `e2e/fx`, `e2e/standin`, `e2e/cmd/optest`, `e2e/cmd/fixture`, `e2e/image`, `e2e/wire`, `go.mod`, `go.sum`, `cmd/op`, `scripts`, `internal/{protocol,session,node,topic,mesh,client,state,serve,transport,authz,owner,fleet,project,usage,tools,mcp,peernet,peerworkers,workers,release}`. The summary line then ends `skipped e2e/page/... (<n> packages): no page path in the diff against origin/main`. An empty diff or no `origin/main` runs everything. To run the page on a skipping branch, pass `--pkg ./e2e/page/...`. Add a new `internal/` package to the list when it can change what the page shows.
- **Apps-only rule (`--in-place --full`).** When the diff against `origin/main` is non-empty and every changed path lies under `apps/`, optest skips every Go package (no fixture, no real-engine pass, no summary line), prints `skipped every package: only apps/ in the diff against origin/main`, and exits 0. Pass `--pkg` to run any package explicitly.
- For an in-place wire run, bind `TS_DEV_KEY`, `TS_DEV_CHIEF_KEY`, `TS_DEV_CLIENT_ID` and `TS_DEV_TAILNET` on the worker project
  with `op project set <p> --secret <name>=env:<binding>`, then run
  `go run ./e2e/cmd/optest run --in-place --pkg ./e2e/wire --net tailscale` in the worker. The runner uses
  `~/.config/op/dev-tailnet` if present and otherwise uses `TS_DEV_TAILNET`.
- For a box wire run, export `TS_DEV_CLIENT_ID`, `TS_DEV_KEY` and `TS_DEV_TAILNET` for a test tailnet you own (and optionally write `~/.config/op/dev-tailnet`). Both in-place and box paths verify the expected tailnet before starting fixture nodes and delete the run's devices afterward (`devices left: 0`).
- `--place docker` (the default) uses the current docker (context or `DOCKER_HOST`), autodetects the runtime when no daemon answers, and `OPTEST_DOCKER_CONTEXT` overrides both. `--place apple` uses `container`; `box smoke --place apple` works,
  while `run --place apple` is reported to fail starting the fixture (unverified on Linux).
- A run prints `optest: pass N fail M skip S (P packages) up Xs tests Ys down Zs`. In place, the CLI phase also prints `optest: cli <n> packages, lanes <k>, <s>s` and the page phase `optest: page <n> packages, lanes <k>, <s>s`; when the page lanes drop to 1 it first prints `optest: page lanes 1: <reason>`, and when CLI and page fall back to sequential execution with more than 1 page lane it prints `optest: MemAvailable <x> GiB, running CLI and page sequentially`.
- `--lanes <k>` (in place; default 2, 1 to 3): when both CLI and parallel page packages (not `serial/`, not `// order: last`) are selected, `k > 1`, and `MemAvailable >= 5.0 GiB` (2.0 GiB per page lane plus 512 MiB per CLI lane), CLI and parallel page phases run concurrently on separate lanes capped at 2 CLI + 2 page (4 lanes total, to stay inside the 1024-task pids cap), booting each lane once concurrently with Lane 1 serving page directly and no mid-run `fixture settle`. Each lane has its own fixture (`OPTEST_ROOT`, `HOME`, `fixture.json`, run id `<run>-<i>`). On `--lanes 1`, `--kvm`, `./e2e/wire`, or low memory, CLI and page fall back to sequential execution on Lane 1 with `fixture settle` between them; page lanes also drop to 1 when `MemAvailable` at start is below 2.0 GiB per lane. On `--net tailscale` with `k > 1` (excluding `./e2e/wire`), `op` is built with `-tags optest` and each lane `i` gets `OPTEST_PEER_PREFIX=optest-<run>-<i>-` so lanes on the same dev tailnet see only their own devices (release builds pass `-tags ts_omit_peerapiserver`, which excludes the filter). Above 1 lane (or in parallel mode), every fixture and test process gets `GOMAXPROCS=4`. Lane output interleaves. `// order: last` and serial page packages run on lane 1 after both phases finish.
- Page packages (`./e2e/page/...`) run in the box, or in place in a worker container, with WebKit (`/opt/pw`) and `op1 --page`. `--full` adds all of them, in place unless the page rule above leaves them out (see [the serial phase](testing-page.md#5-the-serial-phase)).
- In box mode (and in-place sequential fallback), `fixture settle` runs on lane 1 between CLI and page: it kills nodes the CLI tests left running, removes their registry entries and any session left on op1-op3 (the Overview pane's Status section counts every node). In parallel in-place mode, CLI never runs on lane 1, so no mid-run `fixture settle` is needed. Page packages run at most 2 at once in the box and on up to 2 concurrent page lanes alongside CLI in place; a test file headed `// order: last` (geometry and idle-redraw tests) runs alone after them; those under `e2e/page/serial/` run last, one at a time, and the summary line prints the phases.
- Other commands: `optest box smoke [--browser]`, `optest box script <file>`, `optest box prune [--sweep <run>]` (removes every container the harness labelled: `optest.run`, `com.barelyworkingcode.op.test-run`), `optest build`.

## 4. How to add a verb test

1. Copy a neighbour in `e2e/verbs/<clipkg>/`. Format and rules: [`e2e/verbs/README.md`](../e2e/verbs/README.md)
   (header `// verb:` and `// owns:`, `TestXxxOK` happy path only, `t.Parallel()`, no `t.Skip`, assert on exit codes, `--json`
   fields and state op owns; check refusals by code inspection).
2. `go run ./e2e/lint` checks headers, counts, evidence, that every `owns:` path exists, that every hint names a verb in `e2e/lint/verbs.txt`, that every `TestJourney*` has an entry in `docs/journeys.md`, that no `time.Sleep` exceeds 100 ms, that page tests do not import `os/exec`, and that there are fewer page tests than CLI tests.
3. **See it fail once**: flip one assertion (for example `r.Exit != 0` to `r.Exit == 0`), run
   `go run ./e2e/cmd/optest run --pkg ./e2e/verbs/<clipkg> --run TestXxxOK`, see `FAIL`, revert it, run again and see `pass`.

Page tests have their own guide: [`testing-page.md`](testing-page.md).

**Page tests and shared state.** A page test asserts only on rows and sessions it made itself (unique names); it never checks a node-wide list for "nothing else". A test that drives node-wide state (the chief, `page focus`, Clear ended, settings) runs its views one after the other with `page.AllViews()`, not `page.Views`, or lives under `serial/`. A wait ends on the exact state the next assertion checks, read in one snapshot: never wait on step one of a change and then assert step two, and never combine two CLI reads taken at different moments.

## 5. The channels

- **loopnet** is the local network: nodes on one box share a registry folder (`/t/net` in the fixture), and a node states tags (`op node join --loop … --tag tag:op-worker`) that `WhoIs` and `op node ls` return, as tsnet does; a connection opens with the line
  `opnet1 <name>` and is accepted if that name is registered. It protects nothing else: no encryption, no authentication, no HTTPS. It is
  fit for a box the owner controls. `e2e/channel` certifies it with six tests (discovery, identity, forward, leave, rejoin,
  and the MCP listener).
- **Tailscale wire tests** (`e2e/wire`) cover the same properties on the dev tailnet, plus `op setup` and `op node leave` device removal. A change touching `internal/peernet/tsnet/`, `internal/peernet/peernet.go`,
  `internal/tsapi/`, `internal/cli/vault/tailnet.go` or `internal/cli/setup/` also runs
  `go run ./e2e/cmd/optest run --in-place --full --net tailscale` (or `--pkg ./e2e/wire --net tailscale`), with credentials. Tailnet runs and skips: [testing/tailscale-full.md](testing/tailscale-full.md).
- **Fake engine.** optest builds `e2e/cmd/fakeengine` as `docker` into the run's bin folder, first on PATH in place and in the box (`/opt/optest/docker`) (op does not read `OP_RUNTIME`); the box has no docker socket. The fake keeps images, volumes and containers in `<OPTEST_ROOT or /t>/engine/state.json` under a file lock, so the CLI, the node daemons and the tests see one engine. It never runs an argument it is given: `exec` answers only op's chown, `uname -s -m` and `cpu.stat` reads and the install of op's binary (it keeps the SHA-256 of what is written and answers `version --json`), and anything else exits 126. That includes the `op node pipe` dial, so on the fake a container-mode start, launch or `container up` stops there; a command it does not model exits 125 with `fakeengine: not modelled`. Every call is a line of `engine/calls.jsonl`; a test compares the mutating calls op made for its own objects with an embedded golden file (`fx.EngineCalls`, `fx.Golden`, `e2e/verbs/<pkg>/testdata/<Test>.golden`), so a wrong flag fails it. Every test file runs: optest leaves none out.
- **Real engine.** After a passing `--in-place --full` fake-engine pass, optest probes `/dev/kvm` (read/write) and `docker info` (5 s); with `--net tailscale` it skips the pass and prints `optest: real-engine pass skipped: --net tailscale runs the tailnet set only`. When both succeed (a nested-KVM worker VM with dockerd), it runs one extra single-lane pass in a fresh temp dir without the fake engine on PATH and with `op` built `-tags vmtest`, running the `//go:build kvm` tests of `./e2e/verbs/host` (`TestRealDockerOK` exercises real dockerd end to end; `TestCloudHVLifecycle` exercises cloudhv VM bring-up, vsock shell, and teardown without networking; `TestStartCloudHVWorker` returns early when `/etc/op-vm/pool.conf` is absent). Elsewhere it prints `optest: real-engine pass skipped: <reason>`. The buildah and cloud-hypervisor command lines are checked by the unit tests in `internal/container/cloudhv` (`testdata/*.golden`).

The fixture starts every node with `OP_USAGE_POLL=off`, so the usage reader never runs `codex app-server` or `agy -p /usage` in a test and a claude session's `rate_limit_event` shows no window. A test may turn the poll on and put the stand-in on PATH as `codex` (`STANDIN_CODEX_LIMITS`).

## 6. The stand-in and the mock MCP

`e2e/standin` stands in for `claude` (and the codex, pi, agy and terminal harnesses) and ships a mock MCP server. Tests steer it with
`standin <cmd>` lines in a message (`lines`, `hold`, `crash`, `ask`, ...) and environment variables (`STANDIN_ARGS_FILE`, ...). Knobs:
[`e2e/standin/README.md`](../e2e/standin/README.md).

## 7. Roles

| Caller | Who | Rights |
|---|---|---|
| the owner ("operator", provenance) | a terminal (a login, or none), or the page | every method; the sensitive ones need a login or the page; only a login or the page answers `approve` |
| chief | the session started as chief, only on the chief node | every method; the sensitive ones after the owner's Allow (`TestOwnerApproveOK/routine`, `TestOwnerApproveOK/own`) |
| lead | a topic's lead session | start, stop and message the workers of its own topic, message the other leads and the chief, every read; not a chief start or a write outside its topic (`TestJourneyTopic`, `TestPMStartRefusesChiefRole`) |
| worker | any other session | message the workers of its topic, its lead and the chief; `ask`, `note`, `rename`, `waiting`, `topic members` (`TestSendDelivery`, `TestTopicNewFails/worker`) |
| a peer node | whoever op on that node stamped | the stamped role; a peer chief or lead is refused on the sensitive calls |

The table itself is `internal/authz/roles.go`; the rules are in [SECURITY-MODEL.md](SECURITY-MODEL.md).

Delivery rule: a message reaches a worker if it comes from the human, a chief, the lead of the worker's topic, a worker on the same open
topic, or a worker paired by the chief. Otherwise it is bounced, exit 13. The `send` verb test proves it.

## Red tests, flakes and run time

- **Rerun to distinguish flakes from steady failures.** Rerun a single failing test by name three times. A test that fails any rerun is a steady failure: find the cause and make the test deterministic.
- **Flakes are fixed, never retried to green.** Review a flaky test for timer waits, fixed sleeps and races, and fix those.
- **Keeping the suite fast.** When a full in-place run exceeds 5 minutes, work down the list in order: (1) find the slowest tests; (2) fold them together or run them in parallel; (3) move the check to a cheaper level (unit over wire, wire over page).
