# Journeys

A journey is one test function in `e2e/journeys/` that walks a real user path across several verbs, one step per `t.Run`, on the run's
shared network (docs/testing.md). Verb tests prove each verb alone; a journey proves the verbs still work in the order a person uses them.

## Why these journeys

Not every feature gets a journey. A feature is covered by its verb tests; a journey exists only for a path real usage shows people walk end to end. Journeys are slow relative to verb tests, so fewer is better.

None asserts on model reply content. The stand-in (`e2e/standin`) is the model; a step checks that a turn completed, not what it said.

## 1. Tools, secrets and a simple MCP (`TestJourneyToolsSecrets`)

User story: I register a tool, store a secret, attach an MCP, launch a project with them, and the session gets the secret and can call the MCP.

| Step | What it does |
|---|---|
| 1 tool add | `op tool add` registers the stand-in claude as a tool |
| 2 secret add | `op secret add`; the value must not appear in op's output |
| 3 mcp, project, grant | `op mcp add`, `op project create` with the secret bound to an env var, `op project grant add` of the MCP with `--context` |
| 4 launch holds the secret | `op project launch` reports `MCP access delivered`; the session's env holds the secret (compared by digest); `op start local <tool> --project` of a second session reports the same line |
| 5 tool call reaches the MCP | the session's MCP bridge calls `write_note` with no `mcp.hold`; the MCP echoed the digest with the grant context as `_meta`, and the pid file names the process op started |
| 6 clean up in reverse | kill, then the removals in reverse order |

Asserted: the secret reaches the session environment and never op's output; the MCP is started by op and receives the call through the host session's bridge, scoped by the grant context.
Not asserted: any reply text.

Owns: `internal/cli/tool/`, `internal/tools/`, `internal/session/tools.go`, `internal/cli/secret/`, `internal/cli/vault/secret.go`,
`internal/secret/`, `internal/cli/mcp/`, `internal/mcp/`, `internal/cli/project/`, `internal/cli/projectrun/`, `internal/session/project_start.go`.

## 2. A topic with workers (`TestJourneyTopic`)

User story: a PM opens a topic, starts workers on two nodes, says hello to each, waits for them, and archives the topic.

| Step | What it does |
|---|---|
| 1 topic new | `op topic new` returns an id and a lead |
| 2 the PM starts three workers | as the lead, `op start` two workers on op1 and one on op2, bound to the topic |
| 3 the PM says hello to each | `op send` to each, local and `node/name` |
| 4 the PM waits for each | `op wait` returns for each worker |
| 5 members and audit list the workers | `op topic members` and `op topic audit` show the op1 workers and their start rows |
| 5b a remote worker's chief send and ask reach its PM | the op2 worker runs `op send chief`, `op ask --to chief` and `op ask`; all three reach the topic's lead on op1 and not the root chief |
| 6 topic done unbinds the workers | `op topic done`; `topic show` says done; no worker stays bound on either node; the topic's container is gone |

Asserted: membership, audit rows, status and unbinding, across two nodes. Not asserted: the workers' replies. Members and audit are
per node, so the op2 worker is checked only for presence and unbinding.

Owns: `internal/cli/topic/`, `internal/topic/`, `internal/session/topic_handlers.go`, `topic_lead.go`, `topic_lifecycle.go`,
`topic_members.go`, `topic_audit.go` (all in `internal/session/`), `internal/cli/start/`, `internal/cli/send/`, `internal/cli/wait/`,
`internal/session/wait.go`.

## 3. Install (`TestJourneyInstallUpgrade`)

User story: I install op on a node, run a session, and the mesh sees the node online.

| Step | What it does |
|---|---|
| 1 the fourth node answers | a throwaway fourth node (`op4`) starts and answers `op ps` |
| 2 node setup | `scripts/node-setup.sh --op <op> --no-join`: the copy is in the node's `~/.op/bin/op`, `node.json` names it, the bytes match |
| 3 a session takes a message | send and wait on a session |
| 4 op1 still sees the node online | `op node ls` on op1 shows op4 online |

It runs last in a full run (`// order: last`) and always on its own fourth node, never on op1 to op3. The service
manager is faked (`OP_SERVICE_DIR`, `OP_SERVICE_CTL=/bin/true`).

Owns: `scripts/node-setup.sh`, `internal/install/`,
`internal/node/service_render.go`, `internal/buildinfo/`.

## 4. A session's whole life (`TestJourneySessionLife`)

User story: I launch a worker from a project with a secret in my home folder, talk to it, cancel a turn, answer its question, look in on it from a terminal, stop and resume it, read its stats, hear from the monitor when workers sit idle or report done, see an ended background run wake its worker, and see on `op ps` what runs outside a turn.

| Step | What it does |
|---|---|
| 1 start with a bound secret in a ~ folder | `op project launch` of a project whose `--dir` is `~`; the session's env holds the secret (digest) |
| 2 messages and a slash command | two `op send` and `op wait` rounds, then `op slash /compact` and `/model` |
| 3 cancel in the middle of a turn | a held turn, `op cancel`, the session is idle again |
| 4 the worker asks and the operator answers | the worker runs `op ask`, `op wait` exits 8, `op questions`, `op answer`, the session finishes |
| 5 attach to the session and to a terminal session | `op attach` and detach; `op start --attach` of a terminal session and `op attach` to it |
| 6 stop, then resume names the unanswered message | a held turn, `op stop`, `op resume --json` has `unanswered_ids`, the session is idle |
| 7 stats reads the events | `op stats --json` |
| 8 the idle and finished notices reach the chief | `watch.json` (tick and finished grace 1 s) and `op start --idle 2s`; one worker idles, one sends the chief `DONE`; the chief's transcript holds both notices; the idle worker runs `standin child`, `op logs --event session.run` and `run` on its `op ps --json` row show the run, the test kills the child, `op logs --event session.notice` holds the `wake`, the worker's `turns` rises and `run` leaves the row; a shell session runs `sleep 600` under `bash -c`: its row's `run` reads `sleep 600`, and has `ended_at` once the sleep is killed |

Asserted: state changes, exit codes and rows; the notice lines are op's own text, not a model reply. Not asserted: any reply text. The test writes the
node's `watch.json` (op1) and removes it on every path; no other test sets idle times, so the short tick only brings forward notices already due.

Engine areas reached: session start and launch, the project launch path with bound secrets, the turn loop and busy state, slash commands, cancel and the
adapter's interrupt, questions and answers, attach and the terminal session, stop and resume with recovery of unanswered messages, stats, events,
and the monitor's idle and finished notices.

Owns: `internal/session/`, `internal/cli/start/`, `internal/cli/send/`, `internal/cli/cancel/`, `internal/cli/answer/`, `internal/cli/attach/`,
`internal/cli/resume/`, `internal/cli/stats/`, `internal/cli/project/`, `internal/cli/projectrun/`, `internal/adapter/`.

## 5. A topic with its log (`TestJourneyTopicLog`)

User story: a PM opens a topic with workers on two nodes, each worker's reply lands in the topic log, I pair two workers and read the audit and the members, the PM hears that a worker on another node sits idle, and I close the topic and reopen it.

| Step | What it does |
|---|---|
| 1 a topic with a PM and three workers | `op topic new`; as the lead, `op start` two workers on op1 and one on op2, bound to the topic |
| 2 each worker's reply is recorded in the log | the PM sends and waits for each (the first worker's reply is longer than the 128 KiB cap); `op topic log <id>` holds a `reply/<guid>/<turn>` line for each worker, the op2 one included, with a UTC time and a text of 1 to 128 KiB, and `entries` `{first,last}` whose `transcript {before: last+1, limit}` on the worker's node returns exactly those entries |
| 3 pair two workers; audit and members list them | `op pair add`, `op pair ls`; `op topic audit` names the worker; `op topic members` as a bound worker lists the other |
| 4 the PM hears of an idle worker | op1's `watch.json` holds the six-key line (tick 1 s, idle notice 1 h, and the four removed keys, accepted and ignored); the lead's transcript holds `<node>/<worker> idle for` for the op2 worker (its own `--idle 2s`), which op1 learns only from op2's ps rows |
| 5 done, then reopen | `op topic done`, `op topic reopen`; `topic show` says open |
| 6 a PM-only topic idles and a PM send advances last_message_at | a fresh PM-only topic with `watch.json` (`tick: 1s`, `idle_notice: 2s`): the chief's transcript holds `notice: idle` naming `local/<lead> idle for`; a PM `op send chief` advances `last_message_at` |

Asserted: log line identity (GUID, turn, UTC), the reply line of all three workers, the size cap, each reply's `entries` and the transcript range they name, pairs, audit and members, the peer-row idle notice (with the removed `watch.json` keys present), the status after reopen, the PM's idle notice to root chief, and PM send advancing `last_message_at`. Not asserted: any reply text. Left out: the chief's fleet digest (the catch-up wake needs the chief's prompt cache to lapse, minutes, or a node crash). The test writes op1's `watch.json` and removes it on every path.

Engine areas reached: the reply record (`recordReply`, `logReply`, the size cap), the topic log read, pairs, topic audit and members, reopen, PM idle monitoring and `stampTopic`, and the remote notice path (`dueRemoteNotices`, `sendDue`).

Owns: `internal/session/topic_log.go`, `topic_lead.go`, `topic_members.go`, `topic_audit.go`, `topic_lifecycle.go`, `pair.go`, `notice.go`, `topic_stamp.go` (all in `internal/session/`), `internal/cli/topic/`, `internal/cli/pair/`, `internal/topic/`.

## 6. A node that runs from its chief's config (`TestJourneyChiefConfig`)

User story: I start a node with no config. It finds the chief, waits while the chief is away, then holds the chief's tools, projects and secrets in memory, follows an edit within seconds, and keeps working when the chief goes away.

| Step | What it does |
|---|---|
| 1 empty node waits | a node with no config and no chief; `op node top --json` shows `chief.state` `waiting` |
| 2 chief starts, node takes config | the chief gets a tool with a configuration, a secret and a project bound to it; the node reaches `synced`, lists both, launches the project with the secret (compared by digest), and holds no `projects.json` and no file with the value |
| 3 an edit on the chief reaches the node | `op tool config add` on the chief; the node lists the new configuration |
| 3b chief adds a global tool | `op tool add local <tool>` on the chief; the node lists it |
| 3c chief edits a global config | `op tool config add|default|rm <tool> <cfg>` on the chief; the node lists the new configuration and not the removed one, a start with the new one runs, and the node's `hosts.json` is unchanged |
| 3d chief startup folds legacy row tools | while the chief is down, a legacy row with `pi` (no configs) and a row with `pi/c9 --model m9` are written into `hosts.json`; after `op node up`, `op tool ls --json` lists `c9`/`m9`, `hosts.json.pre-global-tools*` exists, and `op start <node> <pi> --config <cfg>` exits 0 |
| 4 the node keeps working | `op node down` on the chief; the node still lists the project |
| 5 a node that was down during a change has it after it starts | `opc` restarts, `opn` goes down, `opc` adds a tool configuration, `opn` starts and syncs it |
| 5b scoped projects reach only assigned nodes | `op project create --scope local --node <node> --dir ~/…`, `--scope global --nodes <node>`, and `--scope global` (unassigned) on the chief while the node is offline; after sync, the target node lists the local and assigned global projects (and secret) and omits the unassigned one, a second pinned node omits all three, chief and on-node launches expand `~` on the target node and deliver only the project secret (not the chief's `local` host secret), and `project set` / `project rm` propagate |
| 6 chief sets the node's isolation | `op node set <node> --isolation container --offers container=driver:docker` on the chief; `op node show --host <node>` says `container` after a pull, while the chief's own record stays `host` |
| 7 the `tag:op-chief` chief is believed | `opc` joined `--tag tag:op-chief` and `opn` joined `--tag tag:op`; a `hello` from `opc` to `opn` claiming `chief` and `chief_node` is answered with `caller.role` `chief` and `tag:op-chief` |

Not covered: a local edit refused on a node that holds the chief copy, and the chief's calls served as the owner (needs a live chief session on a second node).

Owns: `internal/chiefpin/`, `internal/fleet/`, `internal/cli/node/node_set.go`, `internal/cli/node/node_top.go`, `internal/hosts/hosts.go`, `internal/project/project.go`, `internal/cli/project/project.go`, `internal/cli/project/launch.go`, `internal/session/project_start.go`, `internal/workers/workers.go`.

## 7. A container node or a chief-pinned host takes its credential from the chief (`TestJourneyCredentialSlots`)

User story: I add `codex-auth` (and `agy-oauth`) to the chief once. A Codex or agy session on a container node, or a host session on a node that takes its configuration from the chief, then has the login file (`auth.json`, or `antigravity-oauth-token`) for as long as it runs, and the node keeps no copy afterwards.

| Step | What it does |
|---|---|
| 1 node takes the slot | the chief (joined `--tag tag:op-chief`) holds `codex-auth` (`op secret add --path`); the node (`OP_CONTAINER=1`, joined `--tag tag:op-worker`, with a host key: the test's console presents it as `OP_TOKEN`, so it runs as the operator) adds the codex tool locally, starts it so `op whoami --json` shows its own session name, and `$HOME/.codex/auth.json` in the session matches the chief's file (digest compare) |
| 2 stop leaves nothing | after `op stop`, `auth.json` is gone and no file under the node's state folder holds the value |
| 3 a refresh flows back | a session on the node rewrites `auth.json`; the chief's source file takes the new digest within 60 s, and a second container node starting codex gets it (digest compare) |
| 4 an agy tool gets its slot file and loses it at stop | the chief holds `agy-oauth`; the tagged node adds the agy tool locally and starts it, seeing `$HOME/.gemini/antigravity-cli/antigravity-oauth-token` matching the chief's file (digest compare); after `op stop` the file is gone |
| 5 a host replaces a hand-placed token | a host node (no `OP_CONTAINER`, joined `--tag tag:op`) holds `hand-login` at the agy slot path; an agy host session sees the chief's digest, and after `op stop` the file is gone |
| 6 two host sessions share it | `op stop` of the first leaves the file; `op stop` of the second removes it |
| 7 a host refresh reaches the chief first | a host session rewrites the token; after `op stop` the chief's source has the new digest and the host file is gone |
| 8 the chief's own login survives | an agy session on the chief starts and stops; the chief's own token file still holds its content (digest compare) |
| 9 a project with a same-name env binding still gets the codex file slot | a project binding `codex-auth=env:CODEX_AUTH_JSON` still delivers `$HOME/.codex/auth.json` matching the chief's copy, and removes it on stop |

Owns: `internal/adapter/`, `internal/credslot/`, `internal/session/slots.go`, `internal/session/runner.go`, `internal/session/tools.go`, `internal/cli/node/node.go`.

## 8. A node that upgrades itself from the chief's release (`TestJourneySelfUpgrade`)

User story: I add a build to the chief once. A node that pulls from the chief waits until no session is in a turn, then runs that build, and its sessions resume. A node that was down during a release installs it when it starts.

| Step | What it does |
|---|---|
| 1 opn is installed and pulls from the chief | `opc` is the chief (joined `--tag tag:op-chief`); `opn` is installed with `scripts/node-setup.sh` and joins the same loop network (`--tag tag:op`); its pull reaches `synced` (a `container=driver:docker` node builds no image) |
| 2 a turn is held on opn | a session on `opn` is busy on a held turn; the node's pid is noted |
| 3 release add and sync | `op release add` of `op-next` named `op-<os>-<arch>` on the chief; `opc` (installed writable, idle) swaps to it itself: its `upgrade.json` shows `to` `next`, `upgraded`, and the chief session is resumed; then `op node sync opn`; `op node top --json` on `opn` shows `upgrade` `waiting` with the session in `busy`; the pid is unchanged |
| 4 the turn ends and opn runs the new build | the hold ends; once the session is idle the `upgrade` job runs (`op node jobs run upgrade`); the chief's `op node ls --json` shows `facts.op_version` `next`; `opn` still follows the chief after the restart |
| 5 the session resumes | the session is `exited` with reason `upgrade`; `op resume` brings it to `idle` |
| 6 a node that was down installs the release when it starts | `op node down` on `opn`; `op release add` of the fixture `op` (version `dev`; `opc` swaps to it too); `opn` started from its installed `~/.op/bin/op`; the chief's `op node ls --json` shows `facts.op_version` `dev`; a stale `op-linux-<arch>` planted beside `opn`'s op now has the release row's SHA-256 (no push); `opn`'s `upgrade.json` holds `from` `next`, `to` `dev`, `upgraded` |
| 7 a chief the node cannot hello still upgrades it | `op release add` of `op-zero` (stamped proto 99 / min 99); `opc` swaps to it; `op node jobs run sync` and `upgrade` on `opn` leave `opn`'s `upgrade.json` with `to` `zero`, `upgraded` (the build came through port 7182); both nodes then stop |

Both nodes are installed with `scripts/node-setup.sh`, so the swap can write their copy. It runs last in a full run (`// order: last`). The service manager is faked (`OP_SERVICE_DIR`, `OP_SERVICE_CTL=/bin/true`). Step 4 runs the job by hand because the job ticks once a minute, and checks that no `op.old` is left.

Owns: `internal/release/`, `internal/cli/release/`, `internal/fleet/release.go`, `internal/node/upgrade.go`, `internal/cli/node/node_top.go`, `internal/zero/`.

## 9. A `tag:op-worker` node is capped at worker (`TestJourneyWorkerTag`)

User story: a worker container joins the mesh tagged `tag:op-worker`; receiving nodes cap its hello at `worker`, while its sessions still reach the chief and its topic replies and audit rows still reach the lead's node.

| Step | What it does |
|---|---|
| 1 joins tagged | a container node (`opwt`) joins the loop network with `--tag tag:op-worker`; `op node ls --json` on `op1` lists it with `tag:op-worker` |
| 2 rated worker | a `hello` from `opwt` to `op1` claiming `{"role":"chief","chief_node":true}` is answered with `caller.role` `worker` and `caller.tags` holding `tag:op-worker` |
| 3 reaches the chief | a worker session on `opwt` runs `op send chief <token>`; `op peek chief` on `op1` holds `<token>` |
| 4 its topic reply and audit reach the lead's node | a topic lead on `op1` starts a worker on `opwt`, sends and waits; `op topic log` on `op1` holds a `reply/` line from `<opwt>/<worker>`, and after `op stop` on `opwt`, `op topic audit` on `op1` holds the `stop` row for `<opwt>/<worker>` |
| 5 a `tag:op` host is worker at `op1` and chief at its container | a host node (`opht`) joins `--tag tag:op`; its `hello` to `op1` claiming `chief` and `chief_node` is rated `worker` with `tag:op`, while its `hello` to container `w1` keeps `chief` and `lead` |

Owns: `internal/protocol/protocol.go`, `internal/authz/message.go`, `internal/authz/roles.go`, `internal/authz/authz.go`, `internal/peernet/loopnet/loopnet.go`, `internal/mesh/join.go`, `internal/cli/nodemesh/node_join.go`, `internal/session/topic_log.go`, `internal/session/topic_audit.go`.

## Running journeys

`optest run --full` runs all of them after the verbs.

## Proposing a new journey

A journey must come from real usage: name the path people walk and the evidence (a session, an issue, a support question), as a verb test's
`// evidence:` line does. "It would be nice to cover" is not a reason; a feature without a path stays with its verb tests.

`go run ./e2e/lint` fails when a `TestJourney` function has no entry in this file (named in backticks) or an entry names no function.

A new journey is a function `TestJourney<Name>` in `e2e/journeys/`, with a `// journey:` line, an `// owns:` line, and steps as `t.Run("N name")`.
