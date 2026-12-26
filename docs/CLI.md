# The `op` command line

## Grammar

Every command reads `op <verb> [target] [arguments]`. The verb comes first,
so a host or session name is never mistaken for a command (DESIGN section 7).

`op help` lists the verbs the current caller may run, with a one-line summary in two blocks: `sessions:` (the verbs that act on a session, in a fixed order: `start`, `stop`, ... `whoami`) and `commands:` (every other verb and noun, A to Z); empty blocks are omitted. When no local node is running, `op help` does not start one and lists only bootstrap verbs (`chief`, `help`, `node`, `setup`, `version`) with a note pointing to `op help --all`. For a worker or topic lead, `op help` scopes both the list and multi-sub-verb nouns to the caller's role from `hello` and `internal/authz/roles.go`, and refuses disallowed verbs or `--all` with exit 13. Plumbing that a person never types (`git-credential`, `mcp bridge`, `node pipe`) is not listed, and still runs; `op help <name>` still prints its usage. `op help --json` returns the same order.
`op help <verb>` prints that verb's usage, arguments and flags.

### Sub-verbs

Some verbs group sub-verbs: `op <verb> <sub-verb> [arguments]`, such as
`op project create`. `op help <verb>` lists the sub-verbs of a verb, and
`op help <verb> <sub-verb>` prints that sub-verb's usage, arguments and
flags. `--json` gives the same as a document, with a `subverbs` array on the
verb.

- A verb with sub-verbs given no sub-verb exits with the usage code. Without
  `--json` it lists the sub-verbs on stderr. With `--json` it writes the
  error document.
- An unknown sub-verb exits with the usage code and the hint
  `run: op help <verb>`.
- An unknown flag or a missing argument of a sub-verb names
  `op help <verb> <sub-verb>`.
- A refused flag or sub-verb is never quoted. The message names the verb and
  says the flag or sub-verb is unknown, in stderr, in the `--json` error and in
  the log, so a value typed as a flag does not reach the terminal history or
  the log.

### Variadic arguments and repeatable flags

The last argument of a verb may be variadic: it takes one or more values
(or zero when optional), and help shows it as `<name>...`. A flag may be
repeatable: each use adds a value, in order. Any other flag given twice keeps
its last value.

### Separator

`--` ends `op`'s own flags. Every argument after it is a positional
argument of the verb, even one that starts with `-`. So `--json` after `--`
is not the global flag, and `op help -- version` acts as `op help version`.

A verb that takes no arguments refuses anything after `--` with
`op <verb>: unexpected argument`, the usage code and the hint
`run: op help <verb>`; with `--json` before `--`, as a JSON document.

## Output rules

- `--json` is accepted anywhere before `--`, by every command. It takes no
  value: `--json=1` is a usage error.
- With `--json`, a command writes exactly one JSON document to stdout, on
  success and on failure. The exceptions are `op logs --follow`,
  `op notify log --follow`, `op topic log` and `op topic audit`: they write one JSON object per
  line, one per event or log line, and a failure writes its error document as
  the last line. `op peek --follow --json` writes one document at the end.
- A failure's document has the fields `error`, `hint`, `exit_code` and
  `trace`. Stderr stays empty.
- Every `--json` document, success or failure, has a `trace` field: the
  trace id of that command's log line.
- Without `--json`, a success writes to stdout. A failure writes the error
  line, a `hint:` line, then a `trace:` line to stderr. Stdout stays empty.
- Every error carries a hint: the command to run next.
- When stdout is not a terminal, text a worker wrote prints as a data block,
  `<op-data-XXXXXX source="host/name" what="…">`, the
  text, then `</op-data-XXXXXX>`. The `what` values by command: `op peek`,
  `last N lines`; `op wait`, `last reply`, `question`, `recommendation` (exit 8)
  and `stalled tool call` (exit 9); `op ps`, `note` or `last line`, then
  `stalled tool call` for a stalled session; `op questions`, `question` and
  `recommendation`; `op peek --follow`, `transcript`, one block per batch of lines;
  `op stats`, `stalled tool call`; `op assets`, `newest N assets`. Ids, ages,
  states and the `answer with:` and `look with:` lines stay outside the
  blocks. Piped `op ps` drops its last column: the note or last line follows
  the table in blocks, one row after another.
  `XXXXXX`
  is 6 random hex characters the text does not contain. An empty text prints no block. On a terminal,
  and with `--json`, the output does not change; `--json` carries each text as
  a plain field.
- `op` with no verb prints the verb list to stderr and exits with the usage
  code. With `--json` it writes the error document instead.
- An unknown verb names `op help` in its hint. An unknown flag or a missing
  argument names `op help <verb>`.
  A refusal never echoes the text that was typed.

## Log

`op` creates `~/.op` (mode 0700; `%USERPROFILE%\.op` on Windows) on the
first command. Every command appends one line to `~/.op/log/op.jsonl` when
it ends. The file has mode 0600. Each line is one JSON object:

| Field | Meaning |
|---|---|
| `time` | when the command started, RFC 3339 with nanoseconds, UTC |
| `level` | `info` for a success, `error` for a failure |
| `msg` | `command ok` or `command failed` |
| `op` | the verb, or `<verb>.<sub-verb>` for a sub-verb (`project.create`); `unknown` for a name that is not a verb, `none` for no verb |
| `status` | `ok` or `error` |
| `duration_ms` | run time in milliseconds |
| `trace` | 16 hex characters, new for every command |
| `error` | the error text; present on a failure only |
| `session` | the session name; present on a node line about one session (every `session.*` op, such as `session.start`, `session.send`, `session.stop`, `session.exit`, `session.state`, `session.recover` and `session.leftover`); no line holds a message or a reply |

Before it appends, `op` rotates the log when `op.jsonl` is larger than
10 MiB: `op.jsonl` becomes `op.jsonl.1`, `.1` becomes `.2`, and so on. `op`
keeps at most 5 rotated files and deletes the oldest. The new `op.jsonl` has
mode 0600. Set `OP_LOG_MAX_BYTES` to a positive integer to change the limit;
`op` ignores any other value. A rotation that fails is skipped without a
message, and the line is still appended.

The levels are `debug`, `info`, `warn` and `error`. The node writes `warn` for a session that ended `dead` (`session.exit`) and for a
leftover it left alone. `op logs` reads this file (below).

To report a bug, give the trace id: `grep <trace> ~/.op/log/op.jsonl`. The
trace of an `op send` is on the CLI's own line, on the node's `rpc.send` line
and on its `session.send` line.

If `op` cannot create or write the log, the command still runs and exits by
its own result. Without `--json`, `op` writes `op: warning: ...` to stderr
once. With `--json`, stderr stays empty and the document has a `warnings`
array instead.

## Exit codes

`op help exit-codes` prints this table; `--json` gives it as a document.

| Code | Name | Meaning |
|---|---|---|
| 0 | ok | the command ran and succeeded |
| 1 | failed | the command ran and failed |
| 2 | usage | bad verb, flag or argument |
| 3 | not_found | the named host, tool, session or folder does not exist |
| 4 | exists | the name is already taken |
| 5 | runtime_unavailable | The container runtime is missing or does not answer, or the node has engine `none`. Follow the runtime hint. A start also exits 5 when the target node is at its worker limit (`op node set max-workers`). |
| 6 | install_needed | the host has no op, or its op is older than this caller accepts |
| 7 | timed_out | wait or attach: the time limit passed first; the session is unchanged; a verb that waited on the owner's answer: nobody answered in time and the verb did not run |
| 8 | needs_you | wait: the session waits on a question of yours |
| 9 | stalled | wait: the session stalled; nothing was done to it |
| 10 | dead | wait: the session's tool died |
| 11 | not_running | send or attach to a session that has ended, or wait on one that exited: nothing was delivered or attached |
| 12 | queued | send to an attached session: the message waits and is delivered after the detach |
| 13 | forbidden | a worker session ran a command that only the operator or a chief may run, or the owner answered no to a chief's ask; nothing was done |
| 14 | login_needed | the call needs the operator and this caller has no login; nothing was done; ask the operator to run op owner login |
| 75 | restart | node up --foreground --service: the node wrote a new build or was asked to restart and ended so its service manager starts it again |

A `wait` that answers exits 0, so `op wait x && next` chains. `op wait` returns
8 when the session is `needs-you`, and 9 when the session becomes `stalled`
during the wait (see `op wait`). Neither code changes the session.

Exit 13 is the refusal of a worker session (see `op` roles below): the message is `This needs the chief:
session w1 is a worker and may not run op stop.` (`this caller` replaces `session w1` when the caller
has no name) and the hint is `Report to chief: op send chief "…". Do not look for another way.` Nothing
was done. Exit 14 is the same refusal for a caller with no login: the message is `This needs the operator.`
and the hint is `Ask them to run op owner login. Do not look for another way.` On a node that holds no passkey the hint is
`Ask them to run op owner login --enroll.` with the same closing sentence.
Every node enforces; exit 14 comes from any node, for the verbs that need the owner's login ([SECURITY-MODEL.md, The sensitive list](SECURITY-MODEL.md#the-sensitive-list)), from a caller that is not logged in. A caller with no session, at a terminal, runs every other verb with no login, and its messages arrive as `<op-directive-…>` from the operator. A node that holds no passkey lets the enrolment verbs run (the bootstrap). A forwarded call from a terminal reaches the peer as `operator`. From a pinned `tag:op` node's terminal, `op start` and `op attach` to a peer print `code:` and `url:` and take one passkey tap on the chief; the login lives in that process only and the peer rates the call as a peer `chief`. From an untagged or `tag:op-chief` pinned node, whose stamp the peer already believes, they go straight to the peer with no tap.

## `op start` and `op stop`

```
op start chief [--json]
op start <host> <tool> (--dir <dir> | --project <name>) [--name <name>] [--stall <duration>] [--idle <duration>] [--role <role>] [--agent <name>] [--config <name>] [--model <name>] [--effort <level>] [--topic <id>] [--refresh] [--terminal] [--attach [--timeout <duration>]] [<message>] [--json]
op stop <session> [--json]
```

`--topic <id>` moves the new session to that topic before its first message, so that message carries it (see `op topic`). Only the operator or a chief on this node may pass it, else exit 13; a topic's PM may pass only its own topic id (another id exits 13, `a topic's lead starts only into its own topic`) and, with `--role chief`, exits 13, `a topic's lead starts no chief; the chief or the owner does`, on this node and on a host that has the stamp support. On another host, the worker is listed in the topic on this node. That worker's `op send chief`, `op ask --to chief` and a default `op ask` go to this node and reach the PM only (the question is recorded on the worker too; the ask arrives as the asker's message, and `op ask --json` prints `to` as `<node>/<pm-session>`); with this node down they exit 1, `topic <id>'s PM is on <node> and did not answer`, hint `run: op send <node>/<pm-session> "…" when the node is back` (`<pm-session>` is the worker's recorded `lead`, else `lead-<last 6 hex of the topic id>`, or `lead-<N>-<P>` for an issue topic), and never reach root; for `op send chief`, when this node answers with a topic or PM refusal (such as a stopped PM, exit 11), that refusal is returned directly instead of `and did not answer`. An unknown id exits 3 before any session starts. If joining fails after the start, the command exits non-zero and names the target and says when the first message was not sent. A start that did not reach its node over the tailnet, as a container worker of `op start local` does, is listed in the topic and gets its first message but is not bound: stderr gets `warning: <target> is not bound to topic <id>: its node was not reached over the tailnet`, and the worker's `op send chief` reaches root, as for any worker the node never bound. In `container` mode, workers started with the same `--topic` share one container: the first start makes it and labels it `com.barelyworkingcode.op.topic=<id>`, `com.barelyworkingcode.op.project=<key>` and `com.barelyworkingcode.op.node=<node name>`; each later start runs its session in that container, restarting it when stopped and a slot is available, and does not clone again. The workers share one `/work`: same branch, working tree and index. A container whose row or label no longer matches exits 1, hint `run: op container rm <host> --destroy --yes`, and none is made under its name. Without `--topic`, each start makes its own container and sets no topic label.

A container or VM worker start that needs a new slot on a node at its worker limit exits 5 (host sessions take no slot) and suggests checking `op node ls` for another node. On `driver:*` engines, starting a session without `--topic` reuses the project's pinned VM/container by default (resuming it via `up` if stopped), and when `max_workers` is reached, an idle pinned `driver:*` VM with zero live sessions is stopped (`stop`, keeping disk) to free a slot before failing with `worker_limit`; that failure names each live session in a running `driver:*` VM as `<vm>/<session>`. A session ended with `op stop` does not count as live; an idle one does.

`--refresh` destroys an idle pinned worker VM/container for `(project, topic)`, removes its host row, and provisions a fresh one. If a live session is still running in that pinned worker, `op start --refresh` refuses (exit 1) without destroying it.

`--terminal` starts a dual-view tool (`claude`, `codex`, `pi`, `agy`) directly on a pty (no headless harness) in state `attached` (`reason` `ready`) so the session opens in the page's Terminal view on turn 1 with project MCP grants, bound secrets, `--model` and `--effort` intact. Passing a first message with `--terminal` exits 2 before calling the node with hint `start it without a first message, then type in the terminal`. For a terminal-only tool, `--terminal` is a no-op.

`--attach [--timeout <duration>]` starts the session, then shows its terminal UI here as `op attach` does. It prints `started local/claude-3` on stderr; detach with `ctrl-]` and `op attach claude-3` returns to it. For a terminal tool `op start local htop --dir ~ --attach` starts it and joins it; `ctrl-]` leaves it running, and the tool's exit prints `the tool exited with code <n>; <target> is exited`. A first message makes the session busy, and the attach waits for its turn to end; `--timeout` bounds that wait (`op attach`'s default). `--attach` needs a terminal on stdin and has no JSON form, and `--timeout` is valid only with `--attach`; each exits 2 before the node is called. Every other check of `op start` comes first and starts nothing. After the start, every exit is that of `op attach`, and a failed attach names the running session with the hint `run: op attach local/claude-3`. The terminal mode afterwards equals its mode before.
With no `--topic`, unbound owner/root starts stay in main/general. A PM-started worker inherits its PM’s topic before the first message, and, with no `--project`, the project of that topic; an explicit `--project` wins. A PM's `op start <host>` on a peer carries its topic too: the worker joins the topic's container (workers of one topic share it), and the PM's node binds it on the container's node. Remote starts register with the same coordinator topic before delayed brief delivery, without creating shadow labels on either node.

`--project <name>` selects the worker setting of a project in this node's registry, or, on a peer start, a contained Git project held only on the target peer. An unknown name exits 3 with `run: op project ls`. The flag with `--role chief` or a terminal tool exits 2. If the project has an `allowed_hosts` list and `<host>` (compared as typed) is not in it, `op start` exits 2 before starting anything and prints a hint naming the allowed hosts; this covers explicit `--project` (with or without `--topic`) and a PM start that inherits its topic's project. With no project named, a `--topic` whose topic is bound to a project of this node takes that project, else a `--dir` that is a project's folder takes that project, and the same refusal applies. A terminal tool (`shell`) and a `--role chief` start are not checked. On a host-mode peer, when a project held on this node has secret bindings, `op start` sends the project name and binding names (no values); the peer must take its configuration from this chief, resolves the values from its pulled copy into the session environment only, records the project on the session, and gives the session no host-row secret.

On a peer or node host, `op start` reads the peer's worker mode (`node.stats {}`; absent means `host`) and takes the stronger of the peer's mode and the project's mode. When that effective mode is `container` or `vm` and `--project` or a local folder match selects a project, `op start` uses the same container launch as `op project launch <peer>/<project>`: the peer checks out the project's Git source and runs the tool in a worker container with the project's bindings and a join key. A missing Git source exits 2 and points to `op project set <project> --git-url <url>` and `op project launch <peer>/<project>`. A peer on protocol below 7 exits 1 with `run on the chief: op release add <build>`.

A peer start with `--project`, or whose `--dir` matches a contained project, sends the `--config` name only; the peer resolves it from its own record (env, args, model and files never cross the tailnet) and the worker row names it. An unknown configuration exits 3 on the peer.

When the initiating node resolves container mode, the target peer is in host mode, and neither `--project` nor a folder match selects a project, `op start` warns on stderr before starting a host process on that peer or node host. With `--json`, the response also includes the optional `warning` field. When the target peer is in `container` or `vm` mode, an unmatched start sends a plain start with no host-bound secrets and no warning (the peer runs it under `default-<node>-<n>`, or `default-<n>` when unjoined). Local starts, container hosts and chiefs are exempt from these warnings.

A selected configuration delivers its bound secrets in the session environment. Direct local, container-host and node-host starts read the controller’s store; page, project and topic-lead starts read the launching node’s store. A tailnet start delivers the starting machine’s values over the authenticated channel to that session only; the host needs no value in its store. A missing value in the starting machine’s store exits 3 naming the configuration, tool and secret, with `op secret add <name>` on that machine as the hint. A variable shared with a host or project binding exits 2 naming both secrets. Values appear in no start output, tool listing, launch listing, metadata or node log, and never join the held set.

`op start` starts a session of a tool and prints its target,
`local/claude-1`, once the node has accepted it. The session keeps running
when the terminal closes. `<host>` is any host in `hosts.json`: `local`, or a
container host such as `exp1`, which prints `exp1/claude-1`. A host that is not
in `hosts.json` exits 3, and the hint is `op node ls`, or `op node add <host>` to register a machine on the tailnet. A container host must run: a
stopped one exits 1 with the hint `op container up exp1`, and a missing runtime
exits 5. The tool must be recorded (`op tool add local claude`), except that a start that runs contained on the target (a contained peer, or `vm`/`container` mode) takes a built-in tool from the worker image and needs no host-side record unless a configuration is named. A name that is not a valid tool name exits 2, a
tool not recorded exits 3 with `tool <tool> is not installed on <host>`, hint `op tool add local <tool>` (plus `--adapter` for a name that is not built in). On a container host the hint is `add it to the project's environment: op project set <project> --env-tool <tool>=<version>`, also used by a container project launch. A start only refuses; it does not probe or install a tool. `<tool>` is a recorded name, which `op tool add --adapter` lets differ from `claude` or `codex`; the recorded adapter and `args` build the launch. The chief and topic PM prompts end with a `Finding tools and projects` section directing them to query `op tool ls <host>`, `op tool show <host> <tool>` and `op project ls`; no tool or project lists are appended. A node older than this release ignores `args` and an unknown adapter fails there as `bad_params`. `op start <host> codex --dir <dir>` starts `codex app-server`; the session then behaves as a `claude` one: `send`, `wait`, `peek`, `stats`, `resume` and `attach`. `meta.json` holds Codex's own conversation id as `conversation`, and `op resume` and `op attach` continue it. `CODEX_HOME` of the node is passed on; no other `CODEX_*` variable is. `op attach` opens `codex resume --dangerously-bypass-approvals-and-sandbox <conversation>`, and a session with no conversation yet opens `codex --dangerously-bypass-approvals-and-sandbox`. `op start` also marks the `--dir` folder trusted in Claude's config (below) so a remote session meets no trust question; `op start chief` does not.

With `--project <p>`, or when a PM that leads a topic with a project passes neither flag, `--dir` defaults to that project's folder on the target host: the node's own record for `local`, the peer's `projects.json` for a peer, container workers included. `--dir` still wins. A project with a Git source and a contained effective mode (the stronger of the project's `workers` setting and the peer's worker mode)—held on the target peer (with no local folder) or only on this node—needs no `--dir`: the worker container or VM clones from Git inside the guest `start` path (using only the project's bound `GH_TOKEN` for github.com or `ADO_PAT` for dev.azure.com, never host credentials) and never runs a git network call on the host. Any other project the peer does not hold exits 3, `project "<p>" is not on <host>`, hint `run: op project launch <host>/<p>` or pass --dir. An unknown project exits 3, hint `run: op project ls`; a project with `Host` set exits 2, hint `op project launch <p>`. With no `--dir`, no `--project` and no topic project, the start exits 2, `missing flag --dir`.

The node resolves the effective worker mode from the node's isolation record (see `op node set`); the project is `--project` when it sets a worker mode, else the matching folder’s project. Folder matching expands `~` and resolves symlinks on both paths, then compares the folders exactly. `op start <peer> <tool> --dir <dir>` of a peer that runs workers in containers prints the worker's `<worker host>/<session>`, and its first message goes there; a host-mode peer prints `<peer>/<session>`. In `container` mode, `op start local <tool> --dir <dir>` of a worker runs the tool in its own container and prints `<worker host>/<session>`, such as `<project>-<node>-1/claude-1` or `default-<node>-1/claude-1` (or `<project>-1/claude-1` / `default-1/claude-1` when unjoined); `send`, `wait`, `peek`, `stop` and `ps` take that target. When `--project` or a matching registered project folder is selected, the checkout is a clone made inside the container from a read-only bare mirror of `--dir` at `~/.op/mirrors/<key>.git`, updated at each start; no host folder is mounted, and uncommitted changes in `--dir` are not carried. A project with `mount` set gets its real folder at `/work` instead, with no mirror and no clone (see Mounted folder). The clone rewrites GitHub's `git@github.com:` remotes to HTTPS and uses `op git-credential` for github.com (bind the token with `op project set <p> --secret github-token=env:GH_TOKEN`). A start with no `--project` and a folder that matches no project runs under key `default` (`default-<node>-<n>`, or `default-<n>` when unjoined) with an empty `/work`, no host mount, no mirror, no cache mount and no secrets (non-git folders work; attaching a repo, secrets or an environment requires registering a project with `op project create`); a `--dir` that matches no project prints a `note:` on stderr that says so and names `op project create`. `<key>` is the name of the project selected by `--project` when it sets the worker mode. Otherwise it is the name of the project whose folder matches `--dir` (the one `--project` names, when several share the folder), or the folder's name and a short hash (for an unmatched start it is `default`). Two workers for the same key run in two containers (`<key>-<node>-<n>` on a joined node, `<key>-<n>` when unjoined, with `<key>` — and `<node>` if needed — trimmed to fit the 41-character host-name limit; when trimmed, distinct host/key pairs can in theory still collide because no hash is added), unless `--topic` shares one container per topic. The container drops every capability, sets no-new-privileges and 2048 pids, and gets 4 CPUs and 2g unless the project's `env` sets them. For project-backed workers, a per-project cache mounts at `~/.cache` in the container, as the engine keeps storage: volume `op-cache-<key>` on Docker, and none on an engine that mounts nothing from the host. On a `driver:*` runtime, when the driver's `info` reports `"build": true`, `op` invokes `<driver> build` under a per-hash build lock (`op-env-<key>:<hash>`) and passes the returned image ref along with `cpus` and `memory` (defaulting to 4 CPUs and 2g). The env is the start's `env`, else the matched project's, else the default env: the base OS and `op`, with no agent tool (`mise` is installed when the env configures tools); add tools with `op project set <name> --env-tool <k=v>` or `--setup-linux`. `OP_DOCKER_IMAGE` is the fallback image when no local image matches `up.template` to `<driver> up`. When the driver does not report `"build": true`, the node builds no image: the driver supplies the image, and the worker gets 4 CPUs and 2g unless `env` sets them. `op project launch` when starting a worker, and the page’s Start picker also follow the worker setting. Only the chief and `--role chief` run on the host; every terminal tool on a contained node runs in a container with no secret, including one started by the chief. A host service bound only to loopback is unreachable from a container. Exits: a project-backed `--dir` outside a git repository exits 2 and names the folder unless the project is mounted (an unmatched non-git `--dir` starts with an empty `/work`); a start with `--config` (or the tool's default configuration) takes the configuration from this machine's own record, gives the worker its env, args and model, writes its files to `~/.op/sessions/<session>/tool-config/` in the container (0600), and names it in the `ps` row; an unknown configuration exits 3, `tool <tool> has no configuration <name> on local`, hint `op tool ls local`; a configuration that binds secrets exits 2, `a worker in a container takes a configuration without secrets`; an unavailable runtime exits 5, `no container runtime for workers: <runtime> is not available`, with install or start advice for the OS followed by how to switch to host mode with `op node set <name> --isolation host` on the chief (a node with no engine for the level also exits 5); a tool the worker's image lacks exits 3, hint `add it to the project's environment: op project set <project> --env-tool <tool>=<version>`; a container that exits at start is made once more, then the start exits 1, `worker container <host> exited at start`. A start the node refuses leaves no container or host row; once the session has started, a refused first message leaves it running. A start with a first message needs a tailnet join key, minted locally after `op setup` or supplied by the initiating node. If no key can be supplied or minted, the start exits 1 before creating a container or host row. For a container peer launch of a root project, the root mints the key and sends the first message once the worker answers on the tailnet. The peer needs no `op setup`. If the root cannot mint a key, it refuses a launch with a first message before the peer starts anything. The worker host joins the tailnet as `tag:op-worker`, as a project container does. Its node believes the `chief` and `lead` stamps a `tag:op` host relays to it, so a pinned host delivers the chief's first message, but takes `chief_node` (a remote shell) only from the `tag:op-chief` chief node or an untagged device.

Before naming a new worker, the start removes idle workers of the same project key that have no topic and whose work is safe to discard (checked against local git refs only, with no network fetch or host GitHub credentials), printing `removed idle worker <host>` on stderr. On VM engines (`IsolationVM`), if an idle worker with no live session has unpushed or dirty `/work` (or local refs cannot prove the work is pushed), op archives `/work` to `<state>/kept-work/<host>-<stamp>.tar.gz` before destroying the VM, disks and tailnet entry, and prints `removed idle worker <host> (saved unpushed work to <path>)` on stderr. On non-VM engines, a worker with a live session or outstanding work stays, with `kept worker <host>: <reason>` on stderr. A `default` worker's `/work` starts empty; when it holds files, a non-VM worker is kept (`kept worker <host>: /work has files`) until removed with `op container rm <host> --destroy --yes` (a VM worker archives `/work` to `<state>/kept-work/` and frees the VM). Topic-bound workers are checked and destroyed by `op topic done`.

A container worker receives the matching project's environment bindings, including the Claude token, at start and CLI resume. A Git-backed container project started from the root registry on a peer gets the root project’s bindings at start. An unstored binding exits 3 before container creation, names the secret and project, and gives the hint `run: op secret add <name>`. Host-row bindings and store secrets outside the project’s bindings stay out of the worker. To revoke a removed binding from a running worker, rotate the secret and remove the container.

On a container node, or on a host node that takes its configuration from a chief, a Codex session needs no binding: run `op secret add codex-auth --path ~/.codex/auth.json` once on the chief, and the node writes `auth.json` under `$CODEX_HOME` (default `$HOME/.codex`) from the chief's copy at start and resume (replacing any file already there) and removes it when the last session ends. An agy session works the same way: run `op secret add agy-oauth --path ~/.gemini/antigravity-cli/antigravity-oauth-token` once on the chief, and the node writes `antigravity-oauth-token` under `$HOME/.gemini/antigravity-cli` (mode 0600) at start and resume (replacing any file already there) and removes it when the last session ends; a refreshed copy goes back to the chief before removal. On a container node Claude gets `CLAUDE_CODE_OAUTH_TOKEN` from `claude-token` and pi `ANTHROPIC_API_KEY` from `anthropic-key` the same way (host fill covers refreshable file slots only); a binding of the same secret or variable overrides an env slot (an env binding never suppresses a file slot).

A binding of the variable `CODEX_AUTH_JSON` is an ordinary env binding and writes no file. While the session runs, the node checks `auth.json` (`antigravity-oauth-token` for `agy-oauth`) every 5 seconds and once as the harness exits; a changed file goes to the chief, which writes it to the source file of `codex-auth` or `agy-oauth`, so the next launch on any node has the fresh login.

`op start <host> pi --dir <dir>` starts `pi --mode rpc --session-id <id>` on the recorded executable, and the session behaves as a `codex` one: `send`, `wait`, `peek`, `stats`, `resume` and `attach`. `--agent <name>` appends the named agent's instructions with `--append-system-prompt` on start and resume; `op attach` starts pi without that text. A message sent while pi is busy joins the running turn. `op start --model <provider/id[:thinking]>` is passed to pi as `--model`, after the tool's `--arg`s; a model pi does not know makes pi exit at once, the session goes dead and `err.log` holds pi's message. `meta.json` holds pi's session id as `conversation`; `op resume` and `op attach` pass it as `--session-id`, and `op attach` runs pi in the terminal without `--mode rpc`. With configuration files, every start, resume and attach writes them from `meta.json` into `<session folder>/tool-config` (folder 0700, files 0600) and sets `PI_CODING_AGENT_DIR` there, replacing the node’s own value. A write failure fails the launch and names the file. Without files, no folder is made and the node’s `PI_CODING_AGENT_DIR` and `PI_CODING_AGENT_SESSION_DIR` pass through. `OP_TEST_LLM` overrides the configuration folder for local-model test runs. There are no slash commands for pi yet.

The `start` params also take `bound_project`, a project name. The `secrets` are then that project's bindings: the node uses them as given, leaves its held set unchanged, gives the session none of the held set, and records `project` in `meta.json`. Each secret must be delivered by environment variable (else exit 2); a terminal tool exits 2 and names the tool (a terminal tool gets no bindings); the name must follow the project name rule. A tailnet caller exits 13. The node does not look the project up, so a node that holds no `projects.json` entry for it, such as one inside a container, starts the session.

`op start <host> shell --dir <dir>` starts the target node's shell without a record. On Linux and macOS it resolves `$SHELL`, else its account shell (including the image's account shell in a container), else `/bin/sh`, with `-l`. On Windows it resolves `pwsh.exe` on `PATH`, then `powershell.exe` on `PATH`, then `%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe`, with `-NoLogo`; falling back to `%ComSpec%`, `cmd.exe` on `PATH`, or `%SystemRoot%\System32\cmd.exe` with no arguments (exit 3 if none is found).

`op start <host> <tool>` of a terminal tool starts the command on a pty at 80 by 24 and prints its target once the state is `running`; `--json` has `name`, `session_id`, `state`, `reason`, `dir` (no `title`, no `message_id`). A message, `--model`, `--stall`, `--idle` or `--role chief` exits 2 with a hint (a terminal tool takes none of them; type after the start with `op send`). A worker, local or stamped by a peer, exits 13: `start` is not a worker method. The tool gets no bound secret: `op start` sends and holds none for it, and its environment and descriptor 3 carry none. In container mode it starts in the worker container, in `/work`. A tool that cannot start exits 1 and leaves no folder.

`--dir` is required and must be an existing folder (else exit 3). The home folder is accepted; a tool started there can raise macOS prompts for the Desktop, Photos and Documents folders. A leading `~` or `~/` (also `~\`) is sent as typed, for every host, and the node expands it to its own home folder; `~user/x` exits 2, hint `only ~ and ~/ are expanded`. A shell expands an unquoted `~` first; quote it to have the node do it. On `local` any other relative path is made absolute against the working folder of `op`. On any other
host it must be an absolute path in that host, else exit 2 with the hint `pass
a path in the host, such as /work/<folder> or C:\work\<folder>`; the calling machine does not check that the
folder exists, the node in the host does (exit 3). `--name` sets the
session name: `a-z`, `0-9` and `-`, starting with a letter or digit. A new session's name is at most 24 characters (else exit 2, `a new session name is at most 24 characters`); a session that already exists keeps its name of up to 41, and `op send`, `op resume` and `<host>/name` resolve it. The name `chief` is reserved for the chief of staff: `--name chief` without `--role chief` exits 2, `the session name "chief" is reserved`, hint `chief names the chief of staff; start it with: op start chief, or with --role chief, or pick another --name`, and makes no session (see `op send`). With `--role chief` the name is allowed, and the one-chief rule still applies. Without it, a node that has not joined a mesh names the session
`<tool>-<n>`, with `n` one above the highest number in use. A node that has joined a mesh makes a handle, `<role>-<word>-<word>`, at most 16 characters: the role (`--role`, else the tool name) cut to 4 characters and two words of 4 or 5 letters, such as `clau-river-fox`. It draws again up to 5 times when this node or a peer holds the name, then exits 1, `no free session name`, hint `pass --name`. With `--name`, a name that is taken on this node exits 4, and one a peer of the mesh holds exits 4 too: `session "w1" is already held on op2/w1`, hint `pass another --name, up to 24 characters`; a peer that does not answer is not asked, and the start goes on. `op project launch --name` follows the same rules. The optional message is the session's first message; put it
after `--` when it starts with a dash. Its first line, cut at 60 characters,
becomes the title.

`--idle <duration>` sets how long the session may sit `idle` before op tells the chief (or the running `notices_target`, Notice settings), such as `20m`, or a bare number of seconds; the default is the `idle_notice` setting (`## op waiting`). A duration under 1s exits 2, and a terminal tool takes none. `meta.json` keeps it as `idle_notice`.

`--stall <duration>` sets how long a `busy` session may write no output before
it is `stalled` (see The session folder). It is a Go duration such as `40m` or a bare number of seconds
and sets both limits of that session: with a tool call running, and without.
Without it the limits are 15 minutes with a tool call running and 5 minutes
without, or 3 minutes for the root chief. Every line of harness output counts as output, except a `tool_progress` heartbeat while a tool call is open. A value below `1s`, or one that is not a duration, exits 2 and the hint is
`pass a duration of 1s or more, such as 40m or a number of seconds: op start <host> <tool> --dir <dir> --stall 40m`.
The limits stay with the session through `op node down`, `op node up`,
`op resume` and an attach.

`--role chief` makes the session a chief (see Roles). A node holds one live chief: a start with `--role chief` while another chief is not `exited` or `dead` exits 4, `local/<holder> already holds the chief role`, hint `reach it with: op send chief "…"; to replace it: op stop local/<holder>`. The check and the start happen together on the node, so two starts at one instant cannot both win. A worker start is not affected. `--role worker`, or no flag, makes a
worker. Any other value exits 2 and the hint is `pass --role chief for a chief, or leave it out
for a worker: op start <host> <tool> --dir <dir> --role chief`. `<tool>` may be `codex`; the chief's skill reaches it as developer instructions. `op
resume` keeps the role.

`--model <name>` starts the harness on that model: `claude --model <name>` for Claude, `-m <name>` for
a Codex terminal and `model` in `thread/start` for `codex app-server`. The name is 1 to 128 characters of `A-Z a-z 0-9 . _ : / @ [ ] -`, not starting with a dash,
else exit 2 and the hint `pass one model name of letters, digits and . _ : / @ [ ] -, not starting with a dash: op start <host> <tool> --dir <dir> --model
<name>`. `meta.json` keeps it as `model`, so `op resume` and `op attach` start the harness on it again;
`op ps`, `op stats` and the page show the model the harness itself reports, which may differ from
the name asked for. `op start` reaches a peer's node with it. Without the
flag nothing changes.

`--effort <level>` starts a Claude, Codex or agy session at that effort: for Claude one of `low medium high xhigh max auto`, for
Codex one of `low medium high xhigh max ultra`, for agy one of `low medium high xhigh max` (`low medium high xhigh` for agy-acp, sent as `thought_level`), else exit 2 and the hint `pass one of <the levels>: op start <host> <tool> --dir <dir> --effort <level>`.
`op start` appends `--effort <level>` (Claude, agy) or `-c model_reasoning_effort=<level>` (Codex, on the `codex app-server` command)
to the tool record's `args`, so it wins over an effort in the record, and `meta.json`
keeps it: `op resume` and `op attach` start the session at the level again, and `op ps` shows it in the model column.
A tool that takes no `--effort` (pi, a terminal tool) exits 2, `<tool> takes no --effort`, hint `put its own flag in
the tool record with --arg`. Without the flag nothing changes. An older node works too.

A model the tool does not know fails on the first turn, not at launch. With a first message, `op start
--model` waits for the harness's first output; when that is Claude's refusal (`There's an issue with the
selected model (<name>). It may not exist or you may not have access to it.`), the node stops the session
and `op start` exits 1 with `unknown model "<name>": the tool does not know it` and the hint `pass a
model the tool accepts, such as claude-haiku-5-5: op start <host> <tool> --dir <dir> --model <name>`.
The session stays listed as `exited (stopped)` with the refusal as its note. The check covers Claude
only. **The limit:** without a first message nothing is sent at start, so an unknown model starts
cleanly and the session is `idle`; the first message then fails as a turn: the refusal is the turn's
`result` entry (`op peek`) and the session's note in `op ps`, and the state stays `idle`. `op start` never
sends a probe message of its own.

Before the harness starts, the node sets `hasTrustDialogAccepted`
to `true` for the `--dir` folder under `projects` in `$CLAUDE_CONFIG_DIR/.claude.json`, else
`~/.claude.json`, and keeps every other key; it also sets `hasCompletedOnboarding` to `true` when that key is absent, so a fresh config skips the theme picker; it writes nothing when both are set. A
failed write is logged at `warn` and the start goes on.

`--json` gives the node's answer plus the target:

```json
{"name": "claude-1", "session_id": "6f1c2a9e-1b7d-4c3e-9a51-0d2b7e4f8c10", "state": "busy", "reason": "message",
 "dir": "/home/dev/src/acme", "title": "Fix the login form", "message_id": "m-000001", "target": "local/claude-1", "topic": "t-0a1b2c"}
```

`message_id` is absent without a message. `warnings` lists what the start went on without, such as a model it could not check. A start that runs in a worker container adds `host`, the worker host, and `container` (`name`, `image`, `runtime`, `mounts`). `topic` is the topic the worker is bound to, present when the start bound one: a worker on another node, such as a container host, with no `--topic` gets a topic of its own, and the start waits up to 30 seconds for that node to answer before it fails. A harness that cannot start exits 1;
the error names the path and the system error, and no folder is left. The
node starts the harness with the permission prompts bypassed, in its own
process group, with the node's environment less the `CLAUDE*` variables
except `CLAUDE_CONFIG_DIR`. On Windows the group is a job object
`op-harness-<pid>` with kill-on-close, so a node that dies takes its
harnesses with it.

`op stop` ends the harness and what it started: SIGTERM to the process group,
SIGKILL after 10 seconds. On Windows it closes the harness's stdin, then ends
the job after 10 seconds, and a process the harness backgrounded ends with it. `<session>` is `name`, `local/name` or
`<host>/name`; the first two mean the host `local`. Any other form exits 2.
Every session verb below takes the same forms, reaches the node of that host,
and exits 3 for a host not in `hosts.json` and 1 for a stopped one. `op wait`, `op ps <host>` and `op peek` first start a stopped worker container; for other stopped containers they exit 1 with the hint `op container up <host>`. A node
error or hint that names `local/<name>` shows `<host>/<name>` for another host. It prints
`local/claude-1 exited`, or `local/claude-1 was already exited` when the
session had ended; a session that ended on its own is left as it is. `--json`
gives `{"name": "claude-1", "state": "exited", "reason": "stopped", "changed":
true, "target": "local/claude-1"}`. An unknown session exits 3, and the hint
is `op ps`.

On a host with bound secrets, `op start` (and a page folder Start on `local`)
reads each from the store and sends it in the start request (`op secret add`
first). A bound secret that is not stored exits 3. A node whose protocol is below 2 exits 6, and the hint is
`op release add <build>` on the chief. The node gives the harness the value on descriptor 3
(Claude Code then reads `CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR=3`), or in the
variable of an `env:` binding. Descriptor 3 cannot reach a harness on Windows:
the start fails, nothing starts, and the hint is `--secret <name>=env:VAR`. The value is in no `meta.json`, state, event,
log or transcript; the log holds one `session.secret` line naming the secret. The start goes
over the tailnet for a node host; a container host uses its direct carrier.

### Docker driver workers

On a clean development node, install Bash, jq and a Docker CLI with a reachable daemon.
Make a prebuilt Linux op worker image for the daemon's architecture available locally.
The image needs a `dev` user with write access to `/work`, a release-compatible
`/usr/local/bin/op` and the tools you intend to start. `op` builds an image on a driver engine only through the driver's `build` (see the project environment); otherwise build or pull the image on the Docker host.

A new worker uses the local image the request names, else the newest local image
labeled `com.barelyworkingcode.op.template`, newest by its `com.barelyworkingcode.op.built` label.
With no such image the start fails. To pin one image instead, set `OP_DOCKER_IMAGE` to a
local image reference (for example, `op-worker:pilot`) in the launching CLI and node
service environments on the Docker host; the setting is host-local. Docker uses its
normal context and creates workers with `--pull never`.

Install the executable `drivers/docker` as `<chief-state>/drivers/docker` on the
chief, then run these commands on the chief.

```sh
op node set testbox --isolation container --offers container=driver:docker
op node sync testbox
```

An upgrade of op does not change the installed script. When a release changes `drivers/docker`, copy it to the chief again
and run `op node sync testbox`. A node that takes its configuration from the chief runs the chief's copy, never a script in its own `~/.op/drivers/`.

Start a worker as usual, for example with `op start testbox claude --project acme`.
A stopped worker keeps its `/work` and resumes with the same image and settings.
Use `op start --refresh` to replace an idle pinned worker with a fresh checkout.
The driver also makes manual hosts (`op container add`) and project hosts (`op project launch` of a project with a host), from a request with any absolute bind mounts and named volumes.
The project label (`com.barelyworkingcode.op.project`) picks the profile. A container with it, a worker or a project host, is hardened (`--cap-drop ALL`, `no-new-privileges`, `--pids-limit 2048`) and runs `op node up --foreground --end-with-session 10s`. A container without it gets neither and runs `op node up --foreground`. Every container has `--init`, `--user dev`, `--workdir /work` and `OP_CONTAINER=1`.

Three verbs hold a host's volumes. Each takes `{"api_version":1,"name":"<n>"}` on stdin:

| verb | extra input | answer |
|---|---|---|
| `volume` | | `{"name","state":"absent"|"ours"|"foreign"}` |
| `volume-create` | `"labels":{…}` | `{"name","created":true}`; the volume carries `com.barelyworkingcode.op=1` and the labels |
| `volume-rm` | | `{"name","removed":true|false}`; only an op-labelled volume is removed |

A driver without them answers with its unknown-verb error, and creating a host on it fails. A stopped container stays until the node's container sweep removes it, an ephemeral project host included.

### Apple Containers driver workers

`drivers/apple-container` runs workers and project hosts in Apple's `container` CLI (1.0.0 or later, macOS 26 or later, Apple silicon).
On the Mac, install `container` and jq on the PATH of the node service, then run `container system start --enable-kernel-install`, and again after a reboot (`brew services start container` does it at login).
The bare `container system start` prompts for a kernel install and hangs a non-interactive shell, so always pass `--enable-kernel-install`.
Install the executable `drivers/apple-container` as `<chief-state>/drivers/apple-container` on the chief, then run these commands on the chief.

```sh
op node set testbox --isolation container --offers container=driver:apple-container
op node sync testbox
```

An upgrade of op does not change this script either: copy a changed `drivers/apple-container` to the chief again, then sync.

`op node sync` does not install the driver script at `~/.op/drivers/apple-container` on the peer: a pull delivers it only to the peer's `~/.op/cache/drivers/` cache.
If the peer needs the script under `~/.op/drivers/` (for example to act as chief), create `~/.op/drivers` on the peer first, then copy it there with `op cp` if absent: `op cp` needs the destination folder to exist.

The driver builds the image from the project environment, as `drivers/docker` does, and never pulls a worker's image. Limits:

- Manual hosts (`op container add`) are not supported: the driver has no volume verbs.
- Each container is its own VM, but the driver reports `shared-kernel`, so offer it for `container`; a start through a `vm` offer exits 5. `vm=driver:tart` can stand beside it.
- Containers get `--cap-drop ALL`; the CLI has no `no-new-privileges` or pids limit.
- A container takes memory as it needs it and gives it back to macOS only when it stops.
- The container sweep does not remove a stopped container that has no host row; use `container delete <name>`.

### The session folder

The node keeps each session in `~/.op/sessions/<name>/`:

| Entry | Holds |
|---|---|
| `meta.json` | how the session started: tool, path, folder, session id, `conversation` (the tool's own conversation id, once it reports one; Codex, pi and agy; rewritten when it changes), argv, `role` (`chief` or `worker`; a missing key reads `worker`, and the legacy `operator` reads as `chief`), `stall` (`{"tool_running_ms", "no_output_ms"}`) when `--stall` was given, and `idle_notice` when `--idle` was; written at the start, and again when `conversation` changes or the notice fields change: `waiting` (`{"until", "what", "turns"}`), `noticed` (`{"idle_at", "cache_at", "finished_at"}`), `reported` (`DONE` or `PARKED`) and `reported_received`. It also holds `guid`, `adapter`, `op_version`, `created_at`, `args`, `model`, `project`, `config`, `env`, `config_files`, `previous_conversation`, `conversation_empty`, `topic`, `last_topic`, `lead`, `lead_of`, `started_by` and `topic_reply_node` (`internal/protocol/session.go`, `Meta`) |
| `state.json` | state, reason, title, note, last line, pid, process group, start time, command line, counts, and `tool_call` and `stall_limit_ms` only while `stalled`; replaced at every change |
| `inbox/`, `sent/` | one `m-000001.json` per message; the move from `inbox/` to `sent/` is the receipt; a terminal session has none |
| `out.jsonl` | each line the harness wrote to stdout, as it came; for Claude, Codex, pi and agy also the turns typed in `op attach` (or the page's Terminal), which the node copies from the tool's own log when the terminal ends (PROTOCOL.md, Terminal log); empty for a terminal session, whose screen is held in node memory only (the ring) and never written |
| `events.jsonl` | one line per state change and message: `seq`, `time`, `kind`, and for a state `state` and `reason` (a `stalled` state also `limit_ms` and, for `tool_running`, `tool_call`), for a `switch` the `mode` (`terminal` or `headless`), the `reason` and, after a tool exit, the `exit_code`, for a `turn` the turn number and the four token counts of its `result` (`input_tokens`, `output_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens`, zeros when the harness gave none); for a `note`, `rename` and `question` the text, for an `answer` its outcome; never a message body, a reply or the text of an answer; a `message` event holds `from`, the caller that sent it (`{"carrier", "role", "session"}`, and `node` of `unknown` for a session name the node does not hold). `seq` is a number from the node's one counter, so one session's numbers have gaps; lines an older node wrote are numbered per session |
| `questions.json` | the questions the session asked: `{"next": 3, "questions": [...]}`, oldest first; written at each ask and each close, never at an output line |
| `err.log` | the harness's stderr |

The JSON documents and message files are written by temp-and-rename.
`out.jsonl` and `events.jsonl` are append-only, one whole line per write; a
reader drops a last line that has no newline.

The state starts as `starting`. It becomes `idle` (`reason=ready`) when the
harness runs and no message was given, or `busy` (`reason=message`) when the
first message reaches the harness. A turn that ends with the inbox empty
makes it `idle` (`reason=turn_end`). A turn that begins with no message, such
as one a finished background tool call started, makes it `busy`
(`reason=turn_start`). A harness that exits with code 0 leaves `exited`
(`reason=tool_exit`); one that dies otherwise leaves `dead`
(`reason=tool_died`); `op stop` leaves `exited` (`reason=stopped`), and
`op node down` leaves `exited` (`reason=node_down`). A node that finds a
session still `starting`, `idle`, `busy`, `running`, `stalled`, `needs-you` or `attached` on disk, because the node before
it was killed, leaves it `dead` (`reason=node_restart`), with an event.

The state is `needs-you` (`reason=ask`) when the session comes to rest with a question pending. It comes
to rest at a turn end with the inbox empty, at the switch back after an `op attach`, and at the
`ready` of `op resume`: with a question pending the state is `needs-you`, else `idle`. An `op ask`
on an `idle` session, or a `running` terminal session, makes it `needs-you` at once; on a `starting`, `busy` or `attached` session it
changes no state. A `needs-you` session takes `op send` and `op attach` as an `idle` one does, and the
attach does not wait. A message delivered to it makes it `busy` (`reason=message`). The `state` event
of `needs-you` carries `question_id`, the newest pending question. A dismissal of the last question of a `needs-you`
session that took no message (a terminal or ended session) makes it `idle` (`reason=dismiss`); a harness session gets the dismissal as a message and goes `busy`.

A **terminal session** (a tool whose adapter is `terminal`) has its own states
and no headless harness. It is `starting` while the record is made, then
`running` (`reason=ready`) once the tool runs on its pty; it is never `idle`,
`busy`, `stalled` or `attached`, and it never stalls. `op ask` from inside it
(it carries `OP_SESSION`) makes it `needs-you` (`reason=ask`); the last
question closing makes it `running` again (`reason=answer` or `dismiss`). A tool
that exits, with any code, leaves `exited` (`reason=tool_exit`) and `exit_code`
on the `state` event and in `state.json`; a non-zero code is not `dead`.
`op stop`, `op kill`, `op node down` and an upgrade leave `exited` (`stopped`,
`killed`, `node_down`, `upgrade`), also with the code. A crash leaves `dead`
(`reason=node_restart`) as for every session. `running` never notifies and never
stalls; `needs-you` notifies and `exited` does not. The screen is kept in a
256 KiB ring in node memory, which ends with the tool, so no `op` file holds it.

The state is `stalled` when a `busy` session has written no output for longer
than its limit. `reason=tool_running` means a tool call was open: the harness
wrote a `tool_use` and no `tool_result` for it yet. The limit is 15 minutes
and the event and `state.json` hold `tool_call`, the newest open call, as
`Bash: go test ./...` (the tool's name and the first line of its input).
`reason=no_output` means no call was open; the limit is 5 minutes. `--stall`
sets both. The `stalled` event carries `limit_ms`, the limit that passed. A
session in any other state never stalls. A `busy` session with a question
pending can stall. The next line the harness writes makes the session `busy`
again (`reason=resumed_output`), before anything else that line does, so a
turn end then follows as usual. A message delivered to a `stalled` session
makes it `busy` (`reason=message`). `op` does not stop, message or restart a
stalled worker or topic lead. A root chief started without `--stall` has both
limits at 3 minutes; when it stalls, the node stops it (`exited (stall_recovery)`),
resumes it on the same conversation, which delivers its inbox, and sends it
`notice: recovered` naming the cut call, at most once a minute. The node logs one `warn` line, op `session.stall`, for each
stall. `tool_call` and `stall_limit_ms` leave `state.json` with the state.

The state is `attached` (`reason=attach`) while the session runs in a terminal
instead of its headless harness. It goes there from `idle` with an empty inbox,
before the harness stops. `op start --terminal` enters `attached` (`reason=ready`)
from `starting`, with no harness before it; it leaves `attached` as above. The
tool's terminal UI then runs on the same session
id, and `state.json` records its `pid`, `pgid`, `proc_start` and `cmdline`
as it does for a harness. Each switch is a `switch` event, `mode=terminal`
(`reason=attach`) and `mode=headless`. The state leaves `attached` when the
headless harness runs again: `idle` with `reason=detach` (the last viewer
detached) or `reason=terminal_exit` (the tool quit; its exit code is on
the `switch` event), or `busy` (`reason=message`) when held messages are
delivered. A terminal that cannot start leaves `idle` (`reason=attach_failed`);
a headless harness that cannot start again leaves `exited`
(`reason=resume_failed`). `op stop`, `op kill` and `op node down` leave
`exited` (`stopped`, `killed`, `node_down`), and the messages held meanwhile
stay in `inbox/` for `op resume`. A turn taken in the terminal writes no
`result`, so it adds no `turn` event and leaves `turns` unchanged.

`state.json` records the harness as `pid`, `pgid`, `proc_start` and `cmdline`,
read from the operating system right after the harness starts. `proc_start` is
the start time `ps` reports (`Sun Oct 25 12:00:00 2026`), or on Linux
`<boot id>/<start ticks>`. `cmdline` is the command line, the arguments joined
by one space. An empty `proc_start` or `cmdline` means the system could not be
read, and that harness is never ended as a leftover.

`~/.op/sessions/counters.json` holds `{"names": {"claude": 3}}`, the highest
auto-name number issued for each tool, written by temp-and-rename before the
folder is made. The next auto-name is one above the higher of that number and
the highest `<tool>-<n>` folder, so removing a folder does not free its name.
An explicit `--name` does not move it. A start that cannot write the file
exits 1 and names `~/.op/sessions`.

The file also holds `seq_floor`, the highest event number a killed session
used, written before its folder moves to the trash and again before the `trash` job removes a folder. A node that starts numbers
its first event one above the higher of `seq_floor` and the `seq` of the last
whole line of each session's `events.jsonl`; a fresh home starts at 1.
A session whose `events.jsonl` cannot be read is logged at `error` and skipped.
When `counters.json` cannot be decoded, the node logs that at `error` and takes the highest number in the last whole line of each `~/.op/trash/*/events.jsonl` in place of `seq_floor`; it still starts. A
number is never issued twice: a write that fails leaves a gap. `state.json`
keeps the `seq` of the session's last event.

`--config <name>` selects a named configuration; omission uses the tool's default. A tool without configurations launches with adapter and record args alone. An invalid name exits 2; an unknown configuration exits 3 with `op tool ls <host>` as the hint. The launch order is adapter args, record args, configuration args, effort args, then the start's `--model` or the configuration's model. Plain configuration env reaches the harness, including a terminal tool, and `meta.json` keeps `config` and `env` for resume and attach. The chief queries tool configurations and their default with `op tool ls <host>` or `op tool show <host> <tool>`.

Over the tailnet only the tool and configuration names travel: the target uses its own record, args and env. A `hosts.json` containing `configs` or `default` cannot be loaded by an older op, which refuses unknown fields.

## `op cancel`

```
op cancel <session> [--json]
```

`op cancel` interrupts the turn a session is working on and keeps the session: its process and its conversation stay, and the next message starts a new turn. The node asks the tool to end the turn through the tool's own interrupt (`claude`, `codex`, `pi`; `docs/PROTOCOL.md`, Tool adapters). Nothing signals the process group; `op stop` and `op kill` are the doors that do. It waits up to 10 seconds for the turn to end, then prints one line:

| Case | Line | Exit |
|---|---|---|
| the tool ended the turn | `local/w1 idle (cancelled)` | 0 |
| the tool ended the turn and a message was waiting | `local/w1 busy (message): next message started` | 0 |
| the session had no open turn; nothing was sent | `local/w1 was idle` | 0 |
| the turn is still open after 10 seconds | `local/w1 still busy after 10s: op stop local/w1 ends it` | 7 |

Exit 7 (`timed_out`) lets `op cancel w1 && op send w1 "…"` stop before it sends into a turn that still runs. `ps` shows the unanswered cancel as `cancel` with `settled` false until the turn ends.

A turn that a cancel ended is a turn: `op wait` returns at once with the reason `cancelled` (`--json`) and the reply the tool had, or the assistant text streamed in that turn when it gave none. The transcript holds two markers, who asked and what the cancel interrupted (a tool call, a reply, or nothing when the turn had already finished). A running foreground command dies with the turn in `claude` and survives it in `codex` (`docs/PROTOCOL.md`).

`--json` gives `{"target", "name", "state", "reason", "changed", "settled", "cut", "call"}`; `cut` and `call` are present when the cancel ended a turn. The node writes one `session.cancel` log line for each call (`op logs <session> --event session.cancel`), with the caller's role and the request's trace, and a `cancel` event.

Who may cancel: the operator and a chief, as for `op stop`. A worker exits 13 and `op node refusals` lists the call; a caller with no login exits 14. A terminal session exits 1, `press the tool's own key in the Terminal view: op attach local/<name>`. An attached session exits 1, `quit the terminal first`. An unknown session exits 3; an ended one exits 11 or 10. A tool that cannot name its turn yet (`codex`, in the first milliseconds of a turn) exits 1, `try again in a moment`. A node without the verb answers `unknown_method`.

## `op resume` and `op kill`

`op send` to a stopped session resumes it first when you may resume it; see `op send`.

A tailnet resume delivers the configuration’s values again from the resuming machine’s store to the session environment only where the node has a record of the tool; the host needs no stored value. Where the node has no record of the tool, the rule in the next paragraph applies.

```
op resume <session> [--json]
op kill <session> [--json]
```

A session with a configuration reads its bindings again on resume. On a worker container node with no record of the tool, resume uses the configuration secrets its start delivered, held in memory; a node restart loses them. Removing that configuration makes resume exit 3 (`tool <tool> has no configuration <config> on <host>`) before a harness starts.

A project worker's session on a host its project's allowed-hosts list no longer names exits 2, `project "<name>" may not run on <host>`, and stays as it was (see `op project`, Allowed hosts).

The operator and the root chief resume a stopped lead of an open topic (`op resume local/lead-<6>`, or `lead-<N>-<P>` for an issue topic); a topic's lead and a worker exit 13, and a done topic's lead exits 3.

`op resume` reaches a session as `op start` does: `<host>/<name>` may name an
online tailnet peer, which `hosts.json` need not hold. A container host of
`hosts.json` with bound secrets is reached over its own carrier, never a peer
of that name, and `op resume` sends those secrets again, so the harness gets
the value bound at that time; a node that was not restarted keeps those it
holds and needs none. A node host goes over the tailnet with its current bound secrets.

`op resume` starts a stopped worker container; on the chief node also one that
another node holds, through that node. For other stopped containers, it exits 1
with the hint `op container up <host>`.

A resume of a project session (its `meta.json` records `project`) binds the project's secrets again from the node's own store, under the project's variables. It ignores any `secrets` the caller sends. It exits 3 and starts nothing when the project is gone or a bound secret is no longer stored, and the message names the project or the secret. A session launched for a project this node does not hold, such as one in a container, exits 3 with `session <name> was launched for project <project>, which node <node> does not hold`, hint `launch the project again: op project launch <project>`, and starts nothing. On a worker container node (`OP_CONTAINER=1`), a project session whose project the node does not hold resumes with the project secrets its start delivered, which the node keeps in memory; a node restart loses them. A session launched for a project this node holds with a container `host` exits 3 with `session <name> was launched for project <project>, which runs in a container on host <host>`, the same hint, before any state change.

A terminal session cannot be resumed, in any state: `op resume` exits 1 with
`local/<name> is a terminal session; it cannot be resumed` and the hint `start a
new one: op start <host> <tool> --dir <dir>`. A hint that names `op resume` for
an ended session names `op start` for a terminal one.

On a contained node (`container` or `vm`), resuming a bare non-chief session
that ran on the node's host exits 1 with `local/<name> ran on this node's host;
this node runs workers in containers`, hint `start a new session: op start local
<tool> --dir <dir>`, and starts nothing. A chief or topic lead session resumes
on the host, and container workers (`<worker-host>/<name>`) resume normally.

`op resume` starts the harness of an `exited` or `dead` session again on the
conversation it had: the same folder and the same session id, with the
tool's resume flag (`--resume <session id>` for Claude Code, where the first
start gave `--session-id`). The session goes `starting` (`reason=resume`),
then `idle` (`reason=ready`). `meta.json` is not rewritten, the title stays,
and `turns` continues. It prints:

```
local/claude-1 resumed (idle)
1 message had no reply when the session ended: m-000003; send it again with: op send local/claude-1 "…"
```

A line `2 held message(s) delivered: m-000005, m-000006`, printed before the unanswered line, comes when
the inbox held messages (an attach, a stop or a node stop left them there). The
resume delivers them, oldest first, after the session is `idle`; `--json` adds
`held_ids`, and the state is then `busy`.

The unanswered line comes only when a message was taken after the last `idle`
and the session ended before the reply. `op` sends nothing again on its own:
the harness reads its own conversation, and the turn that was in flight is
lost. `--json` gives `{"name", "session_id", "state", "reason", "dir",
"title", "unanswered_ids", "target"}`; `unanswered_ids` holds the newest 100
ids at most.

A session that is not `exited` or `dead`, or whose harness still runs, exits 1
and is not touched:

```
op: session local/claude-1 is idle (ready), so it is not resumed
hint: it is running: op send local/claude-1 "…", or op stop local/claude-1 first
```

Resuming an ended chief (role `chief`) while another chief is live exits 4 and leaves the ended session as it was: `cannot resume local/<name>: local/<holder> already holds the chief role`, hint `stop it first: op stop local/<holder>, then op resume local/<name>`.

A harness that cannot start exits 1; the error names the path and the system
error, the session goes back to the ended state it had with `reason=resume_failed`, and
the hint is `fix <path>, then run: op resume local/claude-1`. An unknown
session exits 3, and the hint is `op ps`.

A resume that cannot be recorded in the session's `events.jsonl` exits 1 and
starts no harness. The error is `cannot record the resume …` and names the
path and the system error; the hint is `make <dir> writable, then run: op
resume local/claude-1`. A harness of an earlier node that still runs exits 1
too, and the hint is `the harness of the earlier node still runs; run: op node
down, then op node up, then op resume local/claude-1`.

`op kill` ends the session as `op stop` does, then moves its folder to
`~/.op/trash/<name>-<yyyymmddThhmmssZ>` (UTC; a second kill in the same second
adds `-2`, `-3`). The folder is moved whole and nothing is deleted at kill; the node's `trash` job (daily, or `op node jobs run trash`) removes a folder 14 days after the stamp in its name. The
session leaves `op ps`, and its name can be used again; the auto-name counter
does not move back. `~/.op/trash/` is made with mode 0700. `op kill` asks no
question, because it deletes no session data: the one thing it can remove is an empty worker container (below). It works while a `send` is blocked
writing to the harness: that `send` exits 1 when the harness dies, and a `send` queued behind it
exits 11, or 3 (`not_found`, hint `op ps`) when it wakes after the session is
removed. Kill leaves the session's topic open; close it with `op topic done`. A kill of a worker on another host sends this node the `topic.release` notice only when the caller is the chief or the owner; a lead or a worker sends none, so it leaves no refusal.
When a worker's sessions are on a separate volume, kill moves the folder to
`sessions/.trash/` on that volume. On the launching node, killing the last
session removes its peer worker container record once `worker.retire` retires
the container (or finds the row gone or unsupported); if another session remains
or the container is kept, the record stays.
When the kill leaves no session on a worker container of this node, or on a peer-hosted worker recorded in `peer-workers.json` (retired via `worker.retire` on the holding peer), it also removes the container, its work and node volumes and its tailnet device (checked against local git refs only, with no host GitHub credentials) and prints `removed worker <host>`. `--json` gains `worker_removed`, the host. For a VM worker with unpushed or dirty `/work`, op archives `/work` to `<state>/kept-work/<host>-<stamp>.tar.gz` before destroying the VM, disks and tailnet entry, prints `removed worker <host> (saved unpushed work to <path>)`, and sets `worker_saved_work` in `--json`. On non-VM engines, if `/work` holds work that is not pushed, the container stays and the text says `worker <host> kept: <reason>; remove it with: op container rm <host>`; `--json` gains `worker_kept` with `host` and `reason`. A peer that has not answered `worker.retire` within 30 s (it waits behind a launch holding its launch lock) leaves the worker kept with reason `<node> did not retire it within 30s`. Another session on the host leaves the container and both keys out. A failed removal never fails the kill.
It prints:

```
local/claude-1 killed; its folder is now /home/dev/.op/trash/claude-1-20261025T101500Z
```

When the session was `busy`, a first line reads `warning: local/claude-1 was busy; its last line was: <line>` (without the clause when it had no last line). `--json` gives `{"name", "state", "reason", "changed", "trash", "target"}`, and `was_busy` and `last_line` when it was busy;
`changed` is false when the session had already ended. A move that fails
leaves the session in place, ended, and exits 1; the error names both paths
and the system error, and the hint is `run op kill local/claude-1 again, or
move the folder by hand`. An unknown session exits 3, and the hint is `op ps`.

The reason words these verbs add: `resume` (`starting`), `killed` (`exited`)
and `resume_failed` (the ended state a failed resume goes back to).

## `op attach`

```
op attach <session> [--timeout <duration>]
```

`op attach` puts the session's own terminal UI in your terminal and sends your
keystrokes to it. `ctrl-]` gives your shell back; when it was the last viewer,
the session returns to headless on the same conversation. It needs a terminal on stdin and has no JSON
form: `op attach --json` and `op attach` with a script on stdin exit 2 before
any connection, and the hint names `op ps --json`, or `op send` and `op wait`.

A session that is not attached, and is not idle with an empty inbox, is waited for,
and `op attach` says so on stderr (an attached session is joined at once):

```
local/claude-1 is busy; waiting up to 60s for its turn to end
```

`--timeout` is a Go duration such as `90s` or `5m`, or a bare number of seconds; the default is 60 seconds.
The terminal stays as it was until the node says `attached`. Then `op attach`
puts it in raw mode and prints

```
attached to local/claude-1; ctrl-] detaches
```

`ctrl-]` is never sent to the session. Resizing your terminal resizes the
session's, and the session takes the smallest size among its interactive viewers and the page's terminal panes (a pane counts while it is shown; see `op page`). Before the first counted viewer, and after the
last leaves, a terminal session keeps its size: 80 by 24 at the start, else the last size. While
attached, `op ps` shows `attached` and `op send` exits 12.

**A terminal session** is joined at once, with no wait and no switch: it is `running` and the tool never stops.
The node replays the last 256 KiB of the ring before live output, which is the redraw (no resize nudge on a join),
so a full-screen tool whose first draw left the ring shows a partial screen until it redraws. `ctrl-]` leaves
and the tool keeps running, whether or not other viewers stay. An `op attach` to an `exited` or `dead` terminal
session exits 11 (`op start` hint). Closing text on stderr: `detached from local/htop-1; it keeps running`, or
`the tool exited with code 3; local/htop-1 is exited`. `op ps` shows `running (1 viewer)`; `op send` types, never exit 12.

**Joining and reattach.** `op attach` to a session that is already `attached`
joins it at once, without the wait: every viewer sees what the tool draws, and
keystrokes from any viewer reach the tool. A joining viewer sees the whole
screen redrawn. A dropped connection (a closed laptop, a lost network, a signal
to `op attach`) does not end the session: it stays `attached`, with the tool
running, and `op attach <session>` brings the screen back. `ctrl-]` from one
viewer leaves the others attached. A session with no viewer stays attached
until someone attaches again or stops it; `op ps` shows when the last viewer
left.

| Outcome | Exit | Output on stderr |
|---|---|---|
| `ctrl-]`, last viewer | 0 | `detached from local/claude-1; it is headless again (idle)` |
| `ctrl-]`, other viewers stay | 0 | `detached from local/claude-1; it stays attached in another terminal` |
| the tool exited in the terminal | 0 | `the tool exited in the terminal; local/claude-1 is headless again (idle)` |
| the session is unknown | 3 | the hint is `run: op ps` |
| the session has ended, or a node stop ended it during the attach | 11 | the message names the reason; the hint names `op resume` |
| `--timeout` passed | 7 | the session is unchanged |
| SIGTERM, SIGHUP or SIGINT | 1 | `local/claude-1 stays attached; run op attach local/claude-1 to return`; the hint is `run: op ps` |
| the connection ended, or the node dropped a viewer too slow to keep up | 1 | the same text, or the node's hint `run: op attach local/claude-1` |
| stdin is not a terminal, or `--json` | 2 | the hint says what to run instead |

The terminal mode is restored before `op attach` prints its last line, on every
way out. `<session>` is `name`, `local/name` or `<host>/name`; the byte stream
is the `attach` method in `docs/PROTOCOL.md`.

On Windows the node holds the tool on a pseudo console, so `op attach` works
for a Windows node, and from a Mac to a Windows node (`<host>/<name>`). In
a Windows console `op attach` takes raw input, turns on VT output, reads a
resize from the console's buffer-size events and restores the console mode on
every way out. `ctrl-]` detaches as elsewhere. `op start --attach` and the prompt of
`op secret add` work in the same console. A desktop console (Windows
Terminal, conhost) is untested; the tested terminal is a Windows ConPTY console running PowerShell.

## `op send`

```
op send <session> [<text> | - | --file <path>] [--image <file>]... [--topic <id>] [--json]
```

A message the tool accepted before it exited counts as delivered; the delivered state shows `dead` or `exited`.

`<session>` is `name`, `local/name` or `<host>/name`. On a node that joined a mesh, this node's own name means `local` in
`<host>/name`, `op start <host>`, `op project launch <node>/`, `op project ls|show` and `op ps <host>`: on node `op1`, `op1/w1` is `w1` and `op start op1 claude` is `op start local claude`.
The `op node` verbs and `op tool` take `local` for this node. An unknown session exits
3, and the hint is `op ps` (`op ps <host>` for another host).

**A bare name.** For `op send`, `op wait` and `op peek` (not `op peek --follow`), a name with no slash that this node does not hold is looked up on the other nodes of the mesh (`mesh.find`), when this node has joined one. One node holding it delivers there, and the target shows as `<host>/name`. Two or more fail, exit 4, with the full forms: `sessions named w1 are on several nodes: op2/w1, op3/w1`, hint `name one: op send op2/w1 "…"`. A name this node holds stays local, so `claude-1` is the local one. `local/name` and `<host>/name` are exact and do no search. `op ask --to` takes a name on this node only.

**`chief`.** For `op send`, `op wait` and `op ask --to`, the name `chief` is not a session name but an address: the live session with role `chief` that leads no topic, on the node you connect to. `op send chief "<text>"` and `op wait chief` work whatever the chief's own name is, and keep working after the chief is stopped and resumed, or replaced by one under another name. A chief counts as live when its state is not `exited` or `dead`; its folder and tool do not matter. A brief can say "report to chief" and nothing more. `op send local/chief` is the same address. `op send <host>/chief` reaches a peer node that runs this release; an older node answers `no session "chief"`, exit 3. With no live chief on this node and no mesh joined, the command exits 3, `no chief session is running on this node`, hint `run: op start chief, or resume an ended chief: op ps, then op resume <session>`. On a node that has joined, the bare name `chief` falls back to the chief of a peer: the node with the role `chief` in its `hello` (`op node ls --json` shows it). A local chief always wins. `chief` follows the caller's topic: a worker bound to a topic whose record names a live `lead` reaches that PM on this node, and the owner reaches it with `op send chief --topic <id>`. A bound worker's send to `chief`, and the notice of its ask (`--to chief` or the default), reach only its PM; a PM's ask notices root. A topic worker whose topic cannot be resolved (unbound after close, unverified worker, or unreadable topic store) fails closed with exit 1 and a hint naming the PM, never falling back to the mesh or root chief. A worker the node never bound reaches root, also when the owner or a chief started it from another node. A peer's worker is resolved by the topic its node stamped in the forward; a worker from a node without the stamp is resolved by its qualified participant identity in an open topic, and multiple matches return `bad_params`, `worker belongs to multiple open topics`. For an open topic, the owner's `op send chief --topic <id>` wakes its PM first: a post's PM starts with the post as its first message, and an ended PM (`hibernated`, `node_restart` or any other reason) resumes on its conversation. Any other caller, a done topic, or a recorded PM whose session is gone exits 11 (a worker that names a topic exits 13), `topic <id>'s PM is unavailable, so the message was not delivered`, hint `run: op topic show <id>`; sending never clears its recorded lead. A PM's own `chief` report and an untagged owner message reach root. Literal session names reach only that session. Bound worker idle and finished notices reach only the PM; unbound notices reach root. `op wait chief` still reads root. A direct PM input is stamped with its `lead_of` topic. The log's `to_session` is the actual recipient. Two peers that each hold a chief exit 4, `chiefs run on several nodes: a, b`, hint `name one: op send <node>/chief "…"`. With none anywhere it exits 3, `no chief session is running on this node or on any node of the mesh`, hint `run: op start chief, on the node that should host the chief; a node on an older op does not show up`. `local/chief` and `<host>/chief` are exact and never search. A peer on an older release is not found. The verbs that name one session also take the alias: `op peek` (with `--follow`), `op stop`, `op resume`, `op kill`, `op cancel`, `op stats`, `op attach`, `op slash`, `op logs`, `op assets`, `op questions` and `op answer`, with `chief`, `local/chief` or `<host>/chief`. The node resolves it before it checks the caller, so the role rules apply to the real session: a worker's `op peek chief` and a topic PM's `op stop chief` exit 13. A session literally named `chief` on that node (live or ended) wins; else the live chief; `op resume chief` with neither picks the root chief that ended last. `op peek`, `op stop`, `op resume`, `op cancel` and `op stats` print the real session, in their text and `--json`: with a chief started by hand as `agy-2`, `op peek chief --json` gives `"target": "local/agy-2"`. With no match the node answers `no session "chief"`, exit 3, hint `run: op ps`, as an older node does. If two chiefs were ever live, `chief` is the one created first. A session named `chief` by an earlier release stays on disk: `send`, `wait` and `ask --to` reach the chief, and every other verb reaches that session by name.

`--topic <id>` moves the worker `<session>` to that topic (see `op topic`); the old topic stays open and a done topic is reopened. Only the operator or a chief on this node may pass it, else exit 13. An unknown id exits 3. A value that is not a topic id exits 2 before any connection.

`op send` to a **terminal session** types the text into the tool: each newline is sent as CR, then one more CR
unless the text already ended with a newline, and there is no wrapper. It exits 0 once the last byte is written to the
pty, which is the receipt; a tool that reads no input leaves it blocked until `op send` is stopped. A send cancelled
before its first byte writes nothing. Two sends never interleave their keys. The text is written to no file: there is
no `inbox/` or `sent/` entry, and the one `message` event holds the id and the sender, not the text. The state does
not change: `delivered m-000002 to local/htop-1 (running, 0 unanswered)`; `--json` has no `queued`. A worker exits 13
(a worker may not type into a shell). A terminal session that has ended exits 11 and the hint is the `op start` one.

A text that starts with `/` at byte zero goes to a Claude, Pi or `agy` session as typed, with no wrapper: the tool decides whether it is a command, and op adds no list or filter except agy's (below). A text with a space before the `/` is an ordinary message. Claude receives the line as its user text; Pi receives it as its prompt, and a Pi answer of `handled` leaves an idle session idle (`op wait` returns `answered`). An `agy` session exits 1 for the commands agy answers itself and refuses in a session (`/usage /quota /credits /model /effort /skills /help /changelog /config /permissions /hooks`) with the hint `run it on its own: agy -p /<cmd>`; a skill or custom command goes through. `/clear` to an idle `agy` session starts agy again on a new conversation (agy refuses `/clear` in a session), as `op slash <session> /clear` does; a busy or attached one exits 1. A Codex session exits 1 with `codex-app-server does not support slash commands` and the hint `type in it: op attach local/<name>`; the session stays usable either way. `/btw <question>` to an `agy-acp` session asks the question on a fork of its conversation and prints the answer, exit 0; the running turn goes on, untouched, and the transcript shows the question and the answer (`--json` adds `btw`; [PROTOCOL.md, send](PROTOCOL.md#send)). The fork has the session's full tool access. A slash line with `--image` exits 2: it takes text alone. While the session is attached the line queues (exit 12) and detach delivers it as typed. A terminal session types it as any text.

`op send` writes the message to the harness, moves it from `inbox/` to
`sent/`, sets the session `busy`, and only then exits 0:

```
delivered m-000002 to local/claude-1 (busy, 2 unanswered)
```

The target in this line and in `--json` is the session the message reached: `op send chief "x"` prints `delivered m-000002 to local/claude-1 (busy, 1 unanswered)`. An error raised before the node answers (a timeout, a dropped stream) keeps the name as you typed it, `local/chief`. `--json` has no alias key.

Give the message from exactly one source (with `--image`, a source is optional): the `<text>` argument, a lone `-` to
read it from stdin, or `--file <path>`. None, or more than one, exits 2, and the
hint lists the three forms. A lone `-` reads from stdin rather than
sending a literal `-`. Stdin and the file are read as they are, with the
trailing newline kept. Input over 1 MiB is refused without being read whole.
Linux caps one argument near 128 KiB, so use `-` or `--file` for a longer
message.

`--image <file>` attaches a picture and can repeat, up to 4 times. The text is then optional, so `op send local/claude-1 --image shot.png`
sends the picture alone. The node takes PNG, JPEG, GIF and WebP and decides the type from the bytes, never the file name; SVG and
every other type exit 2 with a message that names the four. All images of one message together are at most 700 KiB (716800 bytes), and
the node also caps one image at 8000 pixels a side and 25,000,000 pixels. The CLI does not scale: a file over the cap exits 2 and
names the cap, and the hint says to scale it down and send it again. The CLI reads the file, at most one byte past the cap, and sends
it with the file's base name as its label; it does not check the type or the structure, so the node's refusal is the one you see. A
file that is missing, not a regular file or not readable exits 2 before any connection: `cannot read the image file shot.png: no such
file or directory`. The node keeps each image as a file in `~/.op/sessions/<name>/images/` and gives the harness a reference to it. A
terminal session takes no image and exits 2. The output counts them:

```
delivered m-000003 to local/claude-1 (busy, 1 unanswered, 2 images)
```

`--json` gains `"images": [{"id", "name", "type", "bytes"}]`, in the order sent, and a message queued for an `attached` session (exit 12)
carries it too. A node that runs an older `op` ignores the images and delivers the text alone, so the CLI compares the count it got back
with the count it sent. On a mismatch it exits 1: `the message was delivered, but the node ignored the images: it runs an older op`, and
the hint is `run op node down, then op node up, when its sessions are idle`.

The harness does not get the text as it is. The node wraps it in a labelled block, and the
inbox and `sent/` keep the text as sent (see Roles). `--json` gives `{"name", "message_id", "received_at", "state_before",
"state_after", "unanswered", "target", "topic"}`; `topic` is the topic the node stamped on the message, absent when none. `unanswered` counts the messages sent
since the last reply, which may answer several (DESIGN section 6). An empty
message, or one whose JSON-encoded request passes 1,044,480 bytes, exits 2: the
check is on the encoded request, not on the text. The hint names the limit and
the encoded size. `<`, `>` and `&` take 6 bytes each, and control characters
also grow when encoded. A session that has `exited` or is
`dead` is resumed first when the caller may run `op resume` on it (the operator, a chief, a topic's PM for a worker of its topic): `op send` resumes it exactly as `op resume` does, with the secrets of its configuration or project binding, then delivers. The first line is `resumed <target>` and `--json` adds `"resumed": true`. A refused or failed resume prints its own message and nothing is sent. A killed session is not resumed: exit 3. A worker never resumes anything; to a stopped session it still gets this, exit 11 or 10, and the hint names the state and the next command:

```
session local/claude-1 is dead (tool_died); see ~/.op/sessions/claude-1/err.log, then op resume local/claude-1
```

A session that is `attached` (open in a terminal, see The session folder) does
not take the message: it stays in `inbox/`, and `op send` exits 12 and prints

```
queued m-000005 for local/claude-1: it is attached; it is delivered after the detach
```

The node delivers it, oldest first, after the detach. Exit 12 says the message
is kept, so do not send it again; `op wait` returns once it has been answered.
`--json` prints the same document with `"queued": true` and no `received_at`,
and the exit is still 12.

**A node that does not answer.** A worker's `op send <node>/<session>` or `op send chief` to a node that is off or silent does not fail. The sender's node keeps the message in `~/.op/outbox/pending/` and `op send` exits 0:

```
queued o-00000007 for b/chief: node b does not answer; this node sends it when b does
```

`--json` gives `{"target", "queued": true, "outbox": {"id", "host", "name", "queued_at"}}`. The node's `outbox` job polls the target (every 30 s, or `OP_OUTBOX_RETRY`; `op node jobs run outbox` retries now) and delivers in the order sent, as the worker, so the target applies its own rules as for a live send. Delivery is at least once: a link that drops after the write may deliver a message twice. The queue holds 100 messages or 10 MiB; a send past that exits 1, `the outbox on this node is full: 100 of 100 messages`. A message older than 7 days is dropped and logged. A message the target refuses at delivery (the session is gone) moves to `~/.op/outbox/refused/` and is logged; the sender is not told. Only a worker queues: an operator or chief send, a send with `--image`, a node that answers, a refusal and an unknown node name fail directly. The bare name `chief` queues when this node last saw its chief on a peer that is now offline. `OP_OUTBOX_RETRY` (a Go duration, floor 50ms, default 30s) sets the retry interval on the node. `op logs <session> --event outbox` shows `outbox.queued`, `outbox.delivered`, `outbox.expired` and `outbox.refused`; `outbox.unreadable` (a file that cannot be read) is in the node log only. The text is never logged.

The hint of a session that is `dead` with `node_restart` is `session
local/claude-1 is dead (node_restart): the node restarted while it ran; op
resume local/claude-1`; that of an `exited` session is `session local/claude-1
is exited (stopped); resume it with: op resume local/claude-1`.

## `op slash`

```
op slash <session> <command> [args...] [--json]
op slash <session> --list [--json]
```

Runs a slash command in a session, for example `op slash local/w1 /clear`. The leading slash is optional, and the
words after the command are its arguments. This is the explicit door for the listed commands. The page composer and `op send` do not read a line starting with `/`: they send it to the tool as typed (see `op send`). The page's Rename, Cancel and End buttons are the page's way to `/name`, `/cancel` and `/stop`.

op has three commands of its own, which every session takes before the tool's. Each runs as the verb it stands for, with the caller's
authority: `/cancel` as `op cancel` (operator class, and it does not wait, so the page's message box stays live), `/stop` as `op stop`
(operator class), `/name <title>` as `op rename`. A caller that `stop` refuses is refused `/stop` here, with `login_needed` (exit 14) for a
caller with no login. `/cancel` and `/stop` need no idle session. `/cancel` on a terminal session fails as `op cancel` does (exit 1, hint
`op attach <session>`), `/cancel` on an `agy` session fails as `op cancel` does (exit 1, hint `op stop <session>`), and `/stop` on an ended session changes nothing. `/name` and `/stop` work in a terminal session, a `pi` session and an `agy` session.

The page lists the tool's commands for a Claude session when the message box text starts with `/`: a hint row above the box. The tool's
idle-only commands are greyed while a turn runs. Tab or a tap fills the box; Enter sends the text to the tool as typed. Op's own three and a Codex level are not listed there. The row goes when the text holds
a space or no longer starts with `/`. It is at most four rows high on a phone and scrolls.

The other commands belong to the session's tool. For Claude:

| Command | Effect |
|---|---|
| `/clear` | Starts a new conversation in the same session. The name and folder stay; `op resume` continues the new conversation. |
| `/compact [instructions]` | Summarises the conversation to free context. |
| `/model <id>` | Switches the model for the next turns. `op ps` and the page show the model the harness reports on its next `init` line. |
| `/effort <level>` | Sets the reasoning effort for the next turns. The level is `low`, `medium`, `high`, `xhigh`, `max` or `auto`. `op ps` and the page show it at once. |

A Codex session takes one command, `/effort <level>`, with the levels `low`, `medium`, `high`, `xhigh`, `max` and `ultra`. `op` sends the
level as the `effort` of each later turn, so the receipt reads `(idle -> idle)` and nothing is written to the harness. The level lasts
until the session's harness restarts; `op resume`, a restart and a switch to the terminal start from the launch value. A level the
model does not have, such as `ultra` on a smaller model, is the harness's refusal and shows as a failed turn.

The session must be `idle` for the tool's commands. The command sets it `busy`, and `op wait` returns when the command is done. The transcript holds a
`marker` entry where each command ran. Text on success is `sent /clear to local/w1 (idle -> busy)`. `--list` prints one line per
command, op's first (`/cancel  interrupt the current turn; the session keeps running`), then the tool's, such as `/compact [instructions]  summarise
the conversation to free context`, and works on an ended session. In `--json` each op row has `"source": "op"`. A terminal session lists `/name` and
`/stop` only; a `pi` session lists op's three, and an `agy` session lists `/name`, `/stop` and `/clear`, since agy cannot be interrupted. An `agy` `/clear` ends agy and starts it again with no `--conversation`: the name, folder, transcript and instructions stay, the context fill is dropped, and the receipt reads `(idle -> idle)`. A `/cancel` result also holds `cancel`, the `op cancel` result.
`--json` prints the `slash` result with a `target` key.

A command the tool does not list, and an `/effort` level the tool does not take, exit 2 and the message or hint lists what it takes; the
session keeps its effort and nothing is sent. A session that is not idle exits 1, hint
`op wait <session>`. A terminal session exits 1 and says it has no slash commands, for any command but `/name` and `/stop`. An
ended session exits 11, and a worker session exits 13.

## `op wait`

```
op wait <session> [--timeout <duration>] [--async] [--json]
```

`op wait` on a **terminal session** ends only when the session ends: a tool exit exits 0 and prints
`local/htop-1 exited with code 3` (`--json` has `outcome` `exited`, `reason` `tool_exit`, `exit_code`, `terminal` true);
`op stop`, `op kill` and `op node down` exit 11, and `dead` exits 10, both with the `op start` hint. `needs-you` does not end it, and
there is no reply and no exit 8 or 9. `--timeout` still gives exit 7.

`op wait` blocks until the session is idle with an empty inbox, then prints
the last reply and exits 0. When stdout is not a terminal, the reply prints
inside a data block with `what="last reply"`; the lines that exits 8 and 9
add come after the close tag. A session that is `needs-you` ends the wait at
once with exit 8 (see below). A session that is `starting` or `busy` is waited
on, even with a question pending; one that becomes `stalled` during the wait
ends it with exit 9 (see below). One that is already `stalled` is waited on
for its next outcome; one that is `idle` answers at once with the last reply (nothing before
its first turn). `op wait chief` prints and returns the resolved name (`local/claude-1`) as the target. A `wait` that follows a `send` never returns an earlier
reply, because `send` sets `busy` before it exits. A reply over 128 KiB is cut
and ends in ` [cut]`. The wait writes nothing on
the node: kill it and run it again, and it prints the same reply. A turn that `op cancel` ended counts as a turn: the wait returns with
`reason` `cancelled` in `--json` and the partial reply, and its text is unchanged.

| Outcome | Exit | Output |
|---|---|---|
| answered | 0 | the reply on stdout |
| `--timeout` passed | 7 | the message names the state; the hint is `op wait <target> again, or op peek <target>`; the session is unchanged |
| the session is `needs-you` | 8 | the last reply, one line per pending question, and the `op answer` command, on stdout |
| the session became `stalled` during the wait | 9 | the last reply, the reason and tool call, and the `op peek` command, on stdout |
| the session is `dead` | 10 | the hint is the one above |
| the session has `exited` | 11 | the hint names `op resume` |

`--timeout` is a Go duration such as `90s` or `30m`, or a bare number of seconds; the default is no limit.
`--json` gives `{"target", "outcome", "state", "reason", "reply", "turn",
"events": [...]}` on an answer; `events` holds every event seen, the first
being `{"kind": "status", "state", "reason", "seq"}`. Exit 8 gives the same
document with `outcome` `needs_you`, `questions` (the pending ones, oldest
first) and `hint`. Exit 9 gives it with `outcome` `stalled`, `stall`
(`{"reason", "tool_call", "limit_ms", "since"}`) and `hint`. Any other outcome
gives the standard error document.

With exit 8 the text is the reply, then one line per pending question, then
the command that answers:

```
q-000002 asked 3m ago: Which branch? (recommended: main)
answer with: op answer local/claude-1 latest "…"
```

With exit 9 the text is the reply, then the stall, then the command that shows
the session:

```
local/claude-1 stalled (tool_running): Bash: go test ./...; no output for 15m0s
look with: op peek local/claude-1
```

Exit 9 is for a stall that begins during the wait: the wait reads a `stalled`
state event newer than its first `status` event, and the session is still
`stalled`. A wait that begins on a `stalled` session does not return at once;
it waits for the next outcome, which is the end of the turn, a later stall
after the session resumed, or an ended session. A stall can clear on its own,
so a chief that decides to keep waiting runs `op wait` again and does not loop.

### `--async`

`op wait <session> --async [--timeout <duration>]` returns at once. It needs a session: run it from a session op started (with no session it exits 2; see [TROUBLESHOOTING.md](TROUBLESHOOTING.md)). The calling session's node watches the target for the same outcomes as a plain `op wait`. For a target on a peer, such as a container worker, the node watches it over the tailnet with the caller's own authority. The command prints `watching local/claude-1; a notice: wait comes when the wait ends` and exits 0; `--json` gives `{"target"}`. A target op cannot find, or one the caller may not wait on, gives the same exit as a plain `op wait`.

When the wait ends, the calling session gets one `notice: wait`:

```
local/claude-1: answered (state idle, reason turn_end)
read it with: op wait local/claude-1
```

The outcome is `answered`, `needs_you`, `stalled`, `dead` or `exited`, as in `--json` above. The notice carries no reply: run `op wait <target>`, which returns at once with the reply and the exit code. When `--timeout` passes first, the notice reads `local/claude-1: timeout after 30m0s` and `wait again with: op wait local/claude-1 --async`. A watch whose stream breaks sends `<target>: the wait failed: <error>` with the same `wait again with` line.

A new `--async` by the same session on the same target replaces the earlier one. `op stop` or `op kill` of the calling session cancels its watches. Watches live in the node's memory, so a node restart drops them: run `op wait --async` again.

## `op ps` and `op peek`

```
op peek <session> --follow [--json]
op ps [<host>] [--launch] [--json]
op peek <session> [-n <lines>] [--no-tools] [--json]
```

`op ps --json` gives each session a `guid`: 32 hex characters that stay with the session across `op resume`, a cold restart and a node restart. A session started under a killed session's name gets a new one. A session folder from an older release gets one when the node starts. The table does not show it.

When this machine binds secrets to a host (`op container set <host> --secret`) and that host's node does not hold them yet (it holds the secrets it pulled from the chief and those a start from this machine carried), `op ps` ends with one line per host reporting the missing secrets, with the hint `run on the chief: op node sync <host>`. `--json` carries `secrets_not_held`: `[{"host", "names"}]`, left out when nothing is missing. Only names show, never a value. This status is separate from per-session inline delivery: a chief start or resume, or a verified owner page Start or Resume, over the tailnet carries the secrets inline, and the target keeps them in session memory only, never in the held set. Inline delivery does not change `secrets_not_held`. The `local` host is never listed: its node reads the `local` bindings from its own store at each start and resume. A node older than this release prints no such line. The exit code does not change.

`op ps <host>` lists every session of the host. `op ps` with no host lists `local`, each running project host (a container host made by `op project launch`) as `<host>/<name>` with `project` set in `--json` (a stopped project host adds no row), and each online
peer on the tailnet, asked in parallel, one line each and tab-aligned as `op node ls` is:
target, the node that runs its container (a column only when a row has a `container`; `-` for a row without one), tool (`pi · ubuntu` with a configuration, else `pi`), state, how long it has had that state (`45s`, `3m`, `2h`, `5d`),
the model the harness reports (`-` until it reports one), followed by ` · <effort>` for a session of a tool that has an effort (`claude-sonnet-5-5 · medium`, `- · unknown`), title and note, or the last line when there is no note. The state of an ended session shows its reason in
parentheses: `exited (node_down)`, `dead (node_restart)`, `dead (tool_died)`. A
live state shows no reason, except `attached`, which shows its viewers:
`attached (2 viewers)`, or `attached (no viewer for 12m)` when the last viewer
left that long ago. A live state with questions pending also shows the count:
`busy (1 question pending)`, `needs-you (2 questions pending)`,
`attached (2 viewers, 1 question pending)`. A `stalled` session shows its
reason and tool call: `stalled (tool_running: Bash: go test ./...)`,
`stalled (no_output)`, `stalled (no_output, 1 question pending)`. With none it prints `no sessions; start one with: op
start local claude --dir <dir> "…"` and exits 0; for another host it prints
`no sessions on exp1; start one with: op start exp1 claude --dir <dir> "…"`.
Every `target` is `<host>/<name>`. Two online peers that answer to one name add no rows and go in `nodes` once, with the error `two nodes answer to this name (<device>, <device>)`. A peer that does not answer adds no rows: `op ps` writes one
stderr line, `op: no rows from <host>: <error>`, and still exits 0. A node that has not joined,
and a worker, which may not list peers, get the rows of `local` alone, with no message; a worker sees only its own row of those. A joined node
whose tailnet is not up yet gets the rows of `local` and one stderr line, `op: no node rows: <error>`.
A peer gets 5 seconds to answer; one that does not is in `nodes`. Control characters in text from a
peer are replaced by spaces.

**Effort.** A row of a Claude, Codex or pi session has `effort`: the reasoning effort the session runs with, such as `medium`, or `unknown` when nothing tells. An `agy` session carries `effort` when `--effort` sets one and omits `effort` when nothing sets it (instead of showing `unknown`). A terminal session has no `effort`, and neither has a row from an older node. The sources, first match wins: a level the harness reports (Codex: `reasoningEffort` in the reply to the thread start or resume, and a `thread/settings/updated` notification; a notification that names none reports nothing and leaves the level as it was); the launch value in the tool record's `args` (Claude and agy: `--effort <level>` or `--effort=<level>`; Codex: `-c model_reasoning_effort=<level>`, also `--config`; pi: `--thinking <level>`; a worker container's Claude carries the same default, `--effort medium`); else omitted for agy and `unknown` for the others. The last occurrence in `args` wins. A value that is not 1 to 16 characters of `a-z 0-9 -` is omitted for agy and shows `unknown` for the others. `op` reads no settings file (`~/.codex/config.toml`, `settings.json`) to fill the gap. `op start --effort <level>` sets it for a Claude, Codex or agy session; for pi or a terminal tool, set it on the tool, as in `op tool add local claude-low --adapter claude --arg --effort --arg low`. A resume, a restart and a switch to the terminal start again from the launch value. The page shows `<model> · <effort>` in the session detail and the pane header (or `<model>` alone when `effort` is omitted).

**Launch.** `--launch` asks every row for its launch line, and the text prints a block under the table, one per row: `<target> agent <name> <12-hex revision>` (`agent -` for a session without an agent), `· model <model> · effort <effort>`, then the harness command with the appended prompt replaced by its size (`--append-system-prompt <1842 bytes>`), then the first 5 lines of the appended prompt, each cut at 200 characters. A terminal session shows its command and no prompt. `--json` adds `launch` (`{"argv", "prompt_head", "prompt_bytes"}`) to each row; without `--launch` the key is absent and the output is unchanged. The argv and the prompt head pass a redactor: a `KEY=value` token whose key contains `token`, `secret`, `key` or `password`, the value after a flag of such a name, and a `sk-…`, `ghp_…` or `Bearer …` string become `[redacted]`. A peer over the tailnet withholds the launch line: `op ps <host> --launch` prints `launch: not shown over the tailnet`. A node that does not know `launch` ignores it; the CLI prints `launch: this node does not report it` and the plain rows.

`--json` gives
`{"sessions": [...]}`, and adds `"nodes": [{"host": "exp1", "error": "…"}]` for each peer that failed; each row holds `target`, `name`, `tool`, `config` (omitted without a configuration), `state`,
`reason`, `since`, `title`, `last_line`, `dir`, `turns`, `unanswered` and
`viewers`, `role` (`chief`, `lead` for a topic's chief, or `worker`), `topic` (always present, `""` when unbound), `model` (omitted until the harness reports one, and kept for an exited session), `effort` (below), `note` (`""` when none) and `pending_questions` (`0` when none), plus
`viewers_left_at` while `attached` with no viewer, and `latest_question`
(`{"id", "question", "recommendation", "asked_at"}`) while a question is pending, and `questions` (the same objects, every pending question, oldest first),
and `stall` (`{"reason", "tool_call", "limit_ms", "since"}`; `tool_call` only for
`tool_running`) while `stalled`. A Markdown link `[label](url)` in `last_line` shows as `label`.
A row may also carry `lead_of` (the topic a chief leads), `agent` and `agent_revision` (the agent the session started with), `project` (the project that started it), `last_message_at`, `open_call` (the newest open tool call, while `busy` or `stalled`), `cancel` (`{"at", "settled"}`), `context`, `cache`, `cold_due_at`, `idle_notice` (the `--idle` time as an integer number of nanoseconds, only when given), `reported` (`DONE` or `PARKED`, while current), `waiting` (`{"until", "what", "since"}`, a declared `op waiting`; it stays after `until` has passed, which makes it overdue, and `since` is absent for a wait an older node recorded) and `run` (`{"command", "since", "ended_at"}`, work outside the session's turn, see Wake; `ended_at` only once it has ended); these serve the page and the chief's notices. Every row from this release also has `can_cancel`: `true` when `op cancel` can reach the session's tool (Claude, Codex, pi), `false` for `agy` and a terminal session; the page shows no Cancel turn button when it is `false`.

For a host with a container record in the caller's `hosts.json`, each JSON row
includes `container` with `name` (the host name), `runtime`, `node` and an ordered
`mounts` array of objects with `source`, `target` and `read_only`.
`node` is the node whose engine runs the container: this node's tailnet name
(`local` when it is not on a tailnet) for a `hosts.json` row, and the recorded peer
for a worker launched on a peer, which also shows `image`. The launching node
keeps that record in `peer-workers.json`. A row in `hosts.json` takes
precedence. The key is absent when the caller has no container record for the host.
The text table adds a node column after the target when any row has a `container`; it shows `-` for a row without one.

A successful container worker start writes one `worker.container` info entry
to the caller's `~/.op/log/op.jsonl` with the session name and the message
`host=<host> project_key=<key> mounts=<source>:<target>:<ro|rw>,...`.
Both outputs list the read-only bare mirror. Docker uses a named cache volume, which the host
record omits.

A terminal session shows the state `running`, and with viewers `running (2 viewers)`; the count includes
every viewer, a page pane too. Its `--json` row has `"terminal": true` (the key is absent for other sessions) and `viewers`. Its
`last_line` is the last non-empty line of the ring as plain text, worked out at each `ps` and never stored; an ended
terminal session has none. An ended one reads `exited (tool_exit)`, `exited (stopped)` and so on.

`op peek` prints the last `-n` lines of the transcript as readable text
(default 40; 1 to 1000, else exit 2): the assistant's text and tool calls, and
each message the harness took, marked with `> `. `--no-tools` drops tool-call lines
(tool results already give no lines); `-n` counts the lines kept. Text turns and asset marks stay.
A line over 32 KiB is cut and
ends in ` [cut]`. When the lines pass 768 KiB, the oldest are dropped. For a running terminal session the
lines are the last `-n` lines of the ring as plain text: escape sequences (CSI, OSC, DCS and the rest) are removed, CR LF is one line end,
a lone CR starts the line again and other control characters are dropped. An ended terminal session has none.
`op peek --follow` of a terminal session prints no lines and ends as for any session. When stdout
is not a terminal, the lines print inside a data block with
`what="last <n> lines"` (see Output rules). `--json` gives `{"target",
"state", "lines": [...]}`.

`op peek --follow` (not with `-n` or `--no-tools`: exit 2) prints the last 10 lines, then each new line as it comes, and
exits 0 when the session becomes `exited` or `dead`. A line over 32 KiB is cut
and ends in ` [cut]`. The first event drops the oldest lines to stay under
768 KiB; later events that would pass it are split into several events, and
none is dropped. Stop it with ctrl-C or a
signal: the session is not touched, and the node keeps nothing of the watcher.
`--json` prints one document at the end, `{"target", "state", "reason",
"lines"}`.

## `op logs`

```
op logs <session> [--follow] [--event <op>] [--json]
```

`op logs` prints the node's log lines (`~/.op/log/op.jsonl`) whose `session` is
the session, from `op.jsonl.5` down to `op.jsonl.1`, then `op.jsonl`, oldest
first. An unknown session exits 3, and the hint is `op ps`. `--event` keeps the lines whose `op` is
the value, or starts with the value and a dot: `--event session.send` keeps the
messages delivered, `--event session` keeps every session line. A line reads

```
<time> <level> <op> <status> <msg> error=<error> trace=<trace>
```

with `error=` only when the line has one. `--json` without `--follow` gives
`{"target", "lines": [<log object>, ...]}`; with `--follow` it writes one log
object per line. A line over 32 KiB is cut, ends in ` [cut]` and then shows as
`{"raw": "..."}`. With `--follow` the command keeps running and prints each
line the node logs, once, across a log rotation (`OP_LOG_MAX_BYTES` in the
node's environment sets the size). The node writes one `session.send` line for
each message delivered, the first message of `op start` included:
`message m-000002 delivered to claude-1`, with the trace of the `send`.
Images add only count and bytes: ` (N images, B bytes)`. No line holds a brief,
a message, a reply or a tool input.

`op logs` allows operator, chief, a topic's lead and callers without a login, and refuses workers
(exit 13). It reads only this node's file.

## `op stats`

```
op stats <session> [--json]
```

`<session>` is `name`, `local/name` or `<host>/name`. `op stats` starts with a line `model <name>` once the harness has
reported its model, then prints what each
finished turn cost in tokens, then a totals line with the share of input read
from the prompt cache. The numbers are the four counts the harness reported in
the `result` of that turn, kept as `turn` events in `events.jsonl`; the command
reads that file and writes nothing. It works on a session in any state,
`exited` and `dead` included, and gives the same turns after `op node down` and
`op node up`. After `op resume`, new turns continue the numbering. A turn the
harness reported no usage for shows zeros. A turn that ended before the node
wrote `turn` events is not listed.

```
turn   input  output  cache_read  cache_create
1      10     20      30          60
switch to terminal
switch to headless (detach)
2      1      2       3           4
total  11     22      33          64  cache_read 30.6%
```

A switch to the terminal and a switch back are `switch` events. `op stats` prints
a line for each, in the first column, after the turn line whose number is the
count of turns before the switch (after the header for 0): `switch to terminal`,
or `switch to headless (detach)` with the reason. Turns taken in the terminal
write no `turn` event and show no usage; the switch lines mark where they
happened. The totals count turns only.

A `stalled` state event is one stall. It lasts until the session's next `state`
event of any kind (`resumed_output`, a message, an ended state); with none yet
it lasts until now and is `ongoing`. `op stats` prints a line for each, in the
first column, after the turn line whose number is the count of turns before it:
`stall tool_running 12m3s: Bash: go test ./...` (`stall no_output 5m0s`, and
`so far` after the time when it goes on). When the session had a stall, a line
`stalls 2, 14m10s` follows `total`.

The share is `100 x cache_read / (input + cache_read + cache_create)` over the
totals, to one decimal, and 0 when the sum is 0: the harness's `input` counts
only the part that did not come from the cache. A session with no finished turn
prints `no turns yet` and exits 0. Past 2,000 turns the list holds the newest
2,000, a line `(<n> earlier turns not shown)` comes before the header, and the
totals still count every turn. An unknown session exits 3, and the hint is
`op ps`. A node that does not know `stats` exits 1 with the older-node hint.

A terminal session reports no usage. Its `op stats` prints `no usage: a terminal session reports none` and exits 0
(the CLI asks `ps` to tell a terminal session from one with no turn yet); `--json` is the usual document with `turns: []`
and zero totals.

`--json` gives `{"target", "name", "state", "model" (omitted until the harness reports one), "turns": [{"turn", "time",
"usage": {"input_tokens", "output_tokens", "cache_read_input_tokens",
"cache_creation_input_tokens"}}], "totals": {"turns", "usage", "cache_read_pct"}}`.
With no turn, `turns` is `[]` and every total is 0. `"switches"` is
`[{"time", "mode", "reason", "after_turn"}]`, oldest first, and `[]` when there
is none; past 2,000 it holds the newest 2,000. `"stalls"` is
`[{"time", "reason", "tool_call", "limit_ms", "duration_ms", "ongoing", "after_turn"}]`,
oldest first, `[]` when there is none, and the newest 2,000 past that;
`totals` also holds `stalls` (every stall) and `stalled_ms`. `"context"` is
`{"used", "window", "percent", "model"}` and is left out for a session with no fill and for a terminal session; see
Context fill below.

### Context fill

`op stats` ends with one `context` line after the `total` row and the stalls line:

```
context 720020 of 1000000 tokens (72.0%)
```

It is the gauge of how full the model's window was after the last call of the last turn that reported one. It is not the
totals: `total` sums every turn and measures cost, because a cached prompt is read again on every turn, so its sum
passes the window long before the context is full. The line reads `context <used> tokens (the tool reports no window)` when
the tool gives no window, and `context unknown (no turn reported usage)` when turns exist and none reported a fill. A
session with no turn prints no `context` line. A turn that reports no usage leaves the last fill in place. `/clear` does
not reset the turn log or the totals; the next turn's small fill replaces the gauge. `--json` and `op ps --json` carry
`"context": {"used", "window", "percent", "model"}`; `percent` is `used / window` as a percentage to one decimal, 0 when
the window is 0, and not capped at 100. A terminal session has none. When the session folder's `.claude/settings.json` caps the working window
(`CLAUDE_CODE_AUTO_COMPACT_WINDOW`, as a chief's folder does) below the model's window, `window` is the cap, so a capped
session reaches amber and red.

The page shows the same number in the detail of the state indicator in each session pane's header (the detail also holds the cache,
below), with the level in words: normal below 70 percent, high from 70 and critical from 90. The thresholds are fixed.

### Cache marker

`op stats` prints one `cache` line after the `context` line, and `op ps --json` and `op stats --json` carry
`"cache": {"tier", "ttl_s", "at", "expires_at", "read_pct"}`:

```
cache 1h tier, 42m left (estimate), last turn read 77.2% from the cache
cache cold (1h tier, ended 3m ago, estimate)
cache unknown (the tool reported no tier)
```

Claude keeps a session's prompt cache for a tier's lifetime: 5 minutes (`5m`, `ttl_s` 300) or 1 hour (`1h`, `ttl_s` 3600). A call
that reads the cache restarts the lifetime. The tier is the one the last call of the last turn that wrote tokens reported; a read-only turn keeps
it and restarts the clock, and a write split across both tiers counts as `5m`. `at` is when the node read that turn's result line and
`expires_at` is `at + ttl_s`. `tier` is empty until a call that wrote reports it; the line then reads `cache unknown`. A session with no
turn, a Codex session and a terminal session print no `cache` line; a Codex session and a terminal session carry no `cache` in `--json`, and a
Claude or `agy` session with no turn carries the zero object. `agy` reports no cache lifetime: the node gives each agy turn the `1h` tier, so an agy session reads `cache 1h` after its first turn. The CLI counts the time left from `expires_at` with its own clock.

The value is an estimate with two errors. It runs ahead by the run time of the last call, because the node sees the result line and not the
call's start. It also trusts the clocks of the node and the reader to agree. A tool call longer than the tier lapses the cache
mid-turn, and a busy session still reads as in use.

The page shows the cache in the state indicator in each session pane's header. An idle session draws an arc that drains as the cache
expires: teal while 25 percent or more of the lifetime is left, amber below 25, red below 8, and a dotted empty ring once it has passed. A busy
session draws a turning dashed ring and no countdown. A hover or a tap opens one detail that holds both: the context
percentage, tokens, window and model, then the cache state with the time left, the tier, the last read share and, when red or cold, the tokens the
next turn rewrites. A session with neither figure still shows the indicator, and its detail names the state.
The mark has one text alternative that names both values. A mouse click after a hover pins the detail. A collapsed tile and the phone overview
show both values as text. The thresholds and the two lifetimes are fixed.

### Cold restart

A chief that `op chief set` recorded (role `chief`, a tool that reports a cache tier, the recorded folder) is cleared by the node once it has been idle, or `needs-you`, past its prompt cache. `op stats` prints one `cold restart` line after the `cache` line, and only for such a chief. The first rule that holds wins:

```
cold restart in 42m (estimate): the next turn after that starts fresh from the transcript and op goal ls
cold restart due now: the chief is cleared when it next rests
cold restart skipped: context 21910 tokens is below 50000; the next turn re-reads it
cold restart 3m ago: the next turn starts fresh from the transcript and op goal ls
cold restart unknown (no cache tier yet)
```

Line 3 shows in place of the due line when the last context fill is below 50000 tokens: a clear would save less than the re-read costs. `--json` then carries `cold_restart.skipped_below: 50000` and no `due_at`, and `op ps --json` carries no `cold_due_at`. A chief with no fill on record is not skipped. The next turn that ends at 50000 tokens or more gives it a due time again.

The first line counts the time to the due time with the CLI's clock, and spans are written as in the cache line. The due time is the cache's `expires_at` less a margin of 5 minutes for the `1h` tier and 30 seconds for the `5m` tier, because the estimate runs late by the last call. Line 2 shows when the due time has passed and the chief has not yet rested or been written to. Line 4 shows after a clear, until a turn restarts the cache clock. Line 5 shows with no cache turn yet or with an unknown tier; the node never clears then. A worker, a Codex chief, a chief outside the recorded folder and an older node print no line and carry no `cold_restart` in `--json`.

The node writes `/clear` as `op slash` does, records an `op_command` marker for it, sets the state `busy` with reason `cold_restart`, and then settles as for any slash command (`idle`, or `needs-you` when a question is pending). When and why the node clears is in [CHIEF.md, A chief's long life](CHIEF.md#a-chiefs-long-life). The clear happens only when no one is attached and the harness runs. It happens once per cache turn: a chief with no turn since the last clear is not cleared again. The node logs one `info` line, `session <name> cleared: idle past its prompt cache (<tier> tier)`. A failed write settles as `command_failed` does and logs at `error`. An `agy` chief (1h tier, taken for every agy turn) is cleared as `op slash <chief> /clear` clears it, by a restart on a new conversation; the state goes `attached` then `idle` with reason `clear`, and the node logs `session <name> cleared: idle past its prompt cache (restarted)`.

A topic's PM on such a tool is not cleared; it hibernates. When its cache window has passed (at any context size) while its topic is open, it is `idle` with no one attached, it has no pending question and no armed `op wait --async`, no live session is bound to its topic, and its topic lists no participant on another node, the node stops it with reason `hibernated` (`exited (hibernated)` in `op ps`), and writes a `stop` row with the node as actor in `op topic audit` (a wake's start or resume row also has the node as actor, with the owner as `initiated_by`); when that row cannot be written the PM keeps running. The check runs when the PM rests, when the due time passes and when it is resumed. The node logs `lead <name> hibernated: idle past its prompt cache`. The owner's next `op send chief --topic <id>` resumes it on its conversation.

### Message age

`op ps --json` carries `"last_message_at"` on each row of a session that has produced a line: the time the node read the last assistant text
or tool-call line, in UTC RFC 3339. The owner's own message, a tool result, a heartbeat and a turn that ends with no assistant line leave it
alone. A session with no line yet and a terminal session have none. `op ps` text and `op stats` do not show it.

The page shows it as a relative age beside the title in each session pane's header: `59s ago`, `1m ago`, `3h ago`, `2d ago`, floored, with
the unit that fits. The page counts from its own clock, once a second and without redrawing the pane; a browser clock behind the node shows
`0s ago`. A hover shows the full local date and time. A new line resets the age. The node's `changes` stream signals each line in the middle
of a turn, so the page asks `transcript` again at once; only a node without `changes` is asked every 10 seconds for each busy open pane. A collapsed tile and the phone overview show the age as text
(`msg 2m ago`, `last message 2m ago`). A pane with no age shows nothing. The format and the tick are fixed.

## `op trace`

```
op trace <session> <message-id> [--json]
```

`<session>` is `name`, `local/name` or `<host>/name`, the session that received the message; `<message-id>` is the id
`op send` printed (`message_id` with `--json`). Ids are per receiving session, so `m-000009` names a message only with its
session. `op trace` answers "was it dropped or ignored?" from the session's own files: the message file in `inbox/` or
`sent/`, and `events.jsonl`.

```
m-000009 to local/claude-1 from host2/dev-1 (worker, tailnet) trace 1a2b3c4d5e6f7a8b
queued     2026-11-23T14:50:21Z
delivered  2026-11-23T14:50:21Z
busy       2026-11-23T14:50:21Z
turn end   2026-11-23T14:50:28Z (turn 11)
```

`queued` is when the node put the message in the inbox; `delivered` when the harness got it; `busy` when it started the
session's turn; `turn end` when the turn that followed ended (the first turn numbered at least the one the delivery
started; for an older event file, the first turn after the busy, else after the delivery). A step not reached
prints `-`. The trace id finds the sender's line in `~/.op/log/op.jsonl`. An unknown session or id exits 3 (`not_found`),
hint `op ps` for an unknown session, `op peek <session>` for an unknown id. A topic's lead may run it; a worker may not (exit 13).

`--json` prints `{"name", "id", "from", "trace", "queued_at", "delivered_at", "busy_at", "turn_end_at", "turn"}`; `from` is
the caller as the node proved it (`session`, `role`, `node`, `carrier`), and each time and `turn` is left out until reached.

## `op assets`

```
op assets <session> [-n <rows>] [--json]
op assets <session> <id-or-name> [-o <file>] [--json]
```

An asset is an image a tool or the agent put in its output, or a file in the session's working folder that a write call or the agent's
reply names (the rules, caps and types are in `docs/PROTOCOL.md`, `asset`). `<session>` is `name`, `local/name` or `<host>/name`; a peer's
session works when the peer serves you. A terminal session has no assets.

`op assets` prints the newest `-n` assets (1 to 500, default 100; else exit 2), oldest first, one row each:

```
ID       ENTRY  NAME       TYPE             SIZE   STATE
a909-1   3      chart.png  image/png        73 B   ok
a909-3   3      link.png   -                -      refused/outside
a1126-1  4      image-1    image/png        73 B   ok
```

`ID` is what `op assets <session> <id>` takes. `ENTRY` is the transcript entry the asset came from. `SIZE` is `N B` under 1024, else `N KB`. `STATE` is `ok`,
`missing`, `too_large` or `refused/<reason>`. A session with no assets prints `no assets`. When stdout is not a terminal the table is
wrapped as data, as for `op peek`, because a name is the agent's text. `--json` gives `{"target", "name", "assets": [...], "total"}`, the
rows of the `assets` method.

`op assets <session> <id-or-name>` reads one asset (`-n` with an asset exits 2, and `-o` without one exits 2). `<id-or-name>` is an id (`a909-1`) or a name; a name picks the newest asset of that name, and none exits 3
(`session <s> has no asset named <name>`, hint `op assets <s>`). The bytes go to stdout when it is redirected. On a terminal that exits 2:
`op assets writes the file's bytes; pass -o <file> or redirect the output`. `-o <file>` writes them to a new file with mode 0600. It never
overwrites: an existing file, a symlink or a special file at that path exits 4, hint `choose another file or remove it`. The node is asked
before the file is made, so a failed read leaves no file. It prints `wrote 48213 bytes (image/png) to chart.png`; `--json` (which needs
`-o`, else exit 2) gives `{"target", "id", "name", "file", "type", "bytes", "output"}`. No path from the caller reaches the node: it
receives an id and builds the path from its own journal.

| Case | Exit |
|---|---|
| written or printed | 0 |
| `too_large` (over 700 KiB) or `refused`; the message is the node's fixed sentence, the hint `see: op assets <s>` | 1 |
| bad `-n`, no `-o` on a terminal, `--json` without `-o` | 2 |
| `missing`, an unknown session, id or name, a terminal session | 3 |
| the `-o` file exists | 4 |
| a worker caller, or a tailnet caller stamped `worker` | 13 |

**Images and files on the page.** An image the agent or a tool produced shows inline in the pane under the entry it came from; a click
opens it at full size and Esc closes it. PNG, JPEG, GIF and WebP show inline; SVG, PDF and every other file show as a chip with its name,
size and type and a Download button that saves it under its own name. A file over 700 KiB, a missing file and a file the node will not serve
show as a chip that says so. A worker session sees "No right to read this file."

## `op questions` and `op answer`

```
op questions <session> [--json]
op answer <session> <id|latest> (<text> | --dismiss) [--json]
```

`op questions` lists every kept question of a session, oldest first, one line each: id, state
(`pending`, `answered` or `dismissed`), how long ago it was asked, the question, then the
recommendation of a pending one or `-> <answer>` of an answered one. With none it prints `no questions
on local/claude-3`. `--json` gives `{"target", "name", "state", "questions"}`; each question holds
`id`, `question`, `recommendation`, `to` (the session noticed or delivered to at the ask, absent when none), `asked_at`, `asked_turn`, `state`, `trace` (of the ask, pending or closed), and once closed `closed_at`,
`closed_by` (`owner` when an operator closed it, else `<node>/<session>` of the calling chief), `state_when_answered`, `answer` and `message_id`.

`op answer` takes the id as a required word: `latest`, the newest pending question, or `q-` and six
digits. Anything else exits 2. It delivers one message to the session that holds the question, when
it was asked, the recommendation, the state the session was in when the answer arrived (`busy` means
it was still working, `needs-you` that its turn had ended), the turns since the ask, and the answer.
Then it closes the question:

```
answered q-000002 on local/claude-3 with m-000007 (busy)
next: op wait local/claude-3
```

The `next:` line is left out for a queued answer and for `--dismiss`.

An answer to a `busy` session joins the running turn, and the session stays `busy`. An answer to a
`needs-you` session makes it `busy`. To an `attached` session the message queues as `op send` does
and the command exits 12: `queued the answer to q-000002 as m-000007 for local/claude-3: it is
attached; it is delivered after the detach`. The question closes, since the message is kept.

For a terminal session `op answer` types the text as `op send` does (no wrapper), then closes the question; the
state goes from `needs-you` back to `running` when none stays pending (`reason=answer`). The text is not kept: `questions.json` holds
the message id and an empty answer, since typed keys may be a secret. A worker exits 13.

`--dismiss` closes the question and tells the asker, with no answer text, that it was dismissed: `dismissed
q-000002 on local/claude-3 with m-000007 (busy)`. A terminal session is typed nothing and an ended session is sent nothing; the line is
`dismissed q-000002 on local/claude-3 (idle)` and a `needs-you` session with no question left becomes `idle`. An attached session queues the message and the question closes (exit 0, `queued` true). `--json` gives `{"target", "name", "question_id", "outcome", "message_id", "state_before",
"state_after", "pending_questions", "queued"}`.

An unknown id, or `latest` with none pending, exits 3, hint `run: op questions local/claude-3`. A
closed question exits 1 and says who closed it: `q-000002 on local/claude-3 was already answered by owner` (`dismissed by` for a dismissal), hint `run: op questions local/claude-3`. The page shows that line as a plain toast. Text with
`--dismiss`, or neither, exits 2, and the hint shows both forms. A session that has ended exits 11 and
the question stays pending. A message over the `op send` limit exits 2.

## `op rename`

```
op rename [<session>] <title> [--json]
```

`op rename` sets the title, cut at 60 characters, and prints `local/claude-3 is now titled: Fix the login form`. It writes one `rename` event.

`op rename <session> <title>` renames another session, on this node or another (`name`, `local/name` or
`<host>/name`), and works on an ended one. With one argument it renames the session that runs it. An operator or
chief may name any session; a worker may name only its own, else exit 13 `forbidden`. An empty title exits 2 with
`the title is empty`; a session the node does not hold exits 3 and names `op ps`. If the node answers for a
different session than the one named, it is older than this `op` and `op rename` fails.

## `op pair`

`op pair add <a> <b>` pairs two sessions on this node, chief or worker; a pair matters only for worker-to-worker sends because a chief already reaches any session. On a node that holds a passkey and a recovery
code, a worker's `op send <worker>` and `op ask --to <worker>` exit 13 with `This needs the operator: w1 and w2 are
not paired.` unless the operator paired them. `op send chief` needs no pair. On this node a chief reaches any session without a pair and arrives as a directive; a worker's message to a worker needs a pair bound to both sessions, or both workers bound to one open topic, on one node or across nodes through the forward's `topic` stamp. A message is judged once, when it is sent. A chief's message from a peer node, which that node's op stamped `chief`, is a directive. A worker's message to a worker on another node needs a pair on the receiving node or the same open topic (a send queued in the outbox while the peer is down is still refused at delivery); one to the chief needs none. A pair gives no reads: `op peek`,
`op wait` and `op logs` still exit 13 for a worker. `op pair add` exits 0 when the pair exists and 3 when a session
is unknown or has ended. `op pair rm <a> <b>` removes it. `op pair ls` lists them (`--json` for the document); the operator,
chief and lead may run it, and a worker exits 13. A worker running
`op pair add` or `op pair rm` exits 13. The node keeps pairs in `~/.op/authz/pairs.json` (mode 0600),
by session identity, so a new session under an old name has none. A party on another node is named by its tailnet device and session name, with no identity: a new session with the same name on that node inherits the pair.

Across nodes: a worker's message to a worker on another node needs a pair on the receiving node, as it does here.
`op pair add <a> <peer>/<b>` makes the pair: it records, on this node, that `b` may send to `a`, and asks the peer to record
that `a` may send to `b`. `op pair rm <a> <peer>/<b>` removes both. Run them as the operator or the chief, with the peer
online. The peer's record is written first: if the peer is offline or refuses, `op pair add` exits non-zero and nothing is recorded; if this node's own write then fails, the peer's record stays, and running it again (it is idempotent) or `op pair rm` clears it. A worker's `op send <peer>/<b>` with no pair exits 13 with the pair text; `op send <peer>/chief` and a chief's
message need no pair. `op pair ls` on each node lists the records.

## `op ask` and `op note`

```
op note <text> [--json]
op ask <question> [--rec <answer>] [--to <session>] [--no-forward] [--json]
```

A session reports on itself. The node starts each headless harness and each terminal with
`OP_SESSION` set to the session's name and `OP_TOKEN` set to a fresh token, and replaces any value it inherited. Both verbs, and `op rename`, read both
variables and send them in `hello`; the node names the caller from the token; `op note` and `op ask` take no session argument and act on the
local node. They work in every state the node holds. On an ended session they record and change no state.

`op note` sets `note` in `state.json`: the first line of the text, cut at 120 characters. It prints
`note set on local/claude-3` and writes one `note` event. `op rename` is in its own section.

From a topic's PM, the notes `merged` and `testflight` also add an event to the topic's log, which Pulse shows as `Merged.` and `On TestFlight.` Any other text, or another session, sets the note only.

`op ask` records a pending question in `questions.json` with the recommendation `--rec`, writes one
`question` event, prints the id on the first line of stdout (`q-000002`), then the line `queued: this call does not wait for the answer. End your turn now; the answer arrives as a new message.`, and exits 0
without waiting. A question and a recommendation are each at most 4 KiB. At most 100 questions are
pending: the next `op ask` exits 1 and says to answer or dismiss some first. The newest 100 closed
questions are kept. An idle session becomes `needs-you` (see The session folder).

`--to <session>` also delivers the question to another session on this node. `<session>` is `chief`, a name or `local/name`; another host exits 2, hint `op ask --to reaches this node only`. `--to chief` sends the chief a notice (below) and not the asker's message; any other name gets the message below. The node resolves the target before it records anything, so with no live chief (exit 3, as `op send chief`) the asking session has no new question. A session that asks itself exits 2, `a session cannot ask itself`. Then the node records the question as above and sends a named target, as the asking session and through the path of `op send`, this message:

```
question q-000002 from local/claude-3: Which branch?
recommended: main
answer with: op answer local/claude-3 q-000002 "…"
```

The `recommended:` line is left out when there is no `--rec`. The target sees an `<op-message-…>` block from the asker, as for any `op send` of a worker. Stdout is still the id line and the `queued:` line. A delivery that fails after the question is recorded returns its error, and the question stays recorded; answer it as usual. A node of an older build ignores `--to`: the question is recorded, `op ask` exits 1 with `the question was recorded, but the node ignored --to: it runs an older op`, hint `run op node down, then op node up, when its sessions are idle`.

A plain `op ask` also notifies: when the node holds a live chief (see `chief` in `op send`) and the asking session is not the root chief, the node records the question and then puts a notice in the chief's input exactly as `--to chief` does, never the asker's message. A PM (a chief that leads a topic) notifies root; a bound worker notifies its PM. The notice is the node's own text, an `<op-notice-…>` block:

```
notice: question
local/claude-3 asked q-000002: "Which branch?"
recommended: "main"
If your written rules settle it, answer it: op answer local/claude-3 q-000002 "…". Otherwise leave it to the owner, who sees it pinned in the page. Do not ask it again with op ask.
```

The question and the recommendation are cut to their first line and 200 characters; `recommended:` is left out without `--rec`. The question stays one record: `questions.json` and `op questions --json` hold `"to"`, the session noticed or delivered to (absent when none). With no live chief the question is only recorded and the exit is 0. The root chief's own `op ask` notifies nobody. A chief on another node gets no notice: a notice stays on its own node, so the asker's `op ask` records the question and sends it to that chief as the asker's message; `--json` prints `to` as `<node>/<session>` in every case where something was sent or noticed. `--no-forward` records only, whatever the chief state. `--to <session>` replaces the default: the question goes to that session alone, and a missing target still exits 3. `--to` with `--no-forward` exits 2. A notice or message that fails after the record returns its error and leaves the question pending.

With `--json` each prints the node's answer plus `"target"`: `{"name", "note"}`, `{"name", "title"}` or
`{"name", "question_id", "asked_at", "state", "pending_questions"}`. When the question is delivered or noticed (with `--to`, or by default to the chief) the `ask` document adds `to` (the target, `local/<resolved name>`), `message_id` and `queued` (true when the target is attached, so the message waits for a detach).

Outside a session, with `OP_SESSION` unset or empty, each exits 2 before any connection: `op note acts on
the session that runs it, and OP_SESSION is not set`, hint `run it from a session op started; see op help
note`. A value that is not a session name exits 2. A name the node does not hold exits 3, hint `run: op ps`.
An empty text exits 2. A node of an older build answers `unknown_method`: exit 1 with the older-node hint.

Note and rename act for the session the variable names, when the node holds that name; a name it does not hold exits 13.
A worker may name only its own session, and a same-named session on another node is not its own. `op` is not put on the
tool's `PATH`; a tool whose `PATH` lacks `op` cannot report.

Every other verb that connects to a node sends `OP_SESSION` as `session` and `OP_TOKEN` as `token` in `hello` too, so the
node knows the role of the caller. With the variable unset or empty the caller is the operator.
A value that is not a session name exits 2 before any connection, for every such verb.
To a host reached by container exec, the verb asks the local node for the caller's role
first: a session that is not a worker sends no `session`, as it would at a shell, and a worker keeps its
name, so the host's node rates it against the host's own sessions. That node refuses note, rename and the reported mark for a name it does not hold.

## `op waiting`

```
op waiting <duration> "<what>" [--json]
op waiting --clear [--json]
```

A session declares what it waits on, such as CI or a long job outside its harness, and op holds its idle and
finished notices for that time. The duration is a Go duration such as `45m` or a bare number of seconds. It acts on the session that runs it, like `op note`, and prints
`local/claude-3 waits until 2026-11-07T11:00:00Z`. The time is at most `wait_max` (4 hours by default): a longer one exits
2 and names the cap. The text is the first line, cut at 80 characters, and the chief sees it as quoted data. The first turn that
ends after the idle stretch it was made for clears it. `op waiting --clear` ends it now. A wait whose time has passed holds no notice, but stays on
the `op ps --json` row, and on the page as overdue, until one of the two clears it. A worker may run it.

### Notice settings

`~/.op/watch.json` holds durations as strings, each 1s or more, and the `notices_target` session name; a missing file or key takes the default. An unknown key or a
bad value exits 2 from `op waiting` and stops the notices and the wake, naming the key, and the node logs it once.

| Key | Default | Meaning |
|---|---|---|
| `idle_notice` | `30m` | idle time before the idle notice; `op start --idle` overrides it per session |
| `wait_max` | `4h` | longest wait `op waiting` accepts |
| `finished_grace` | `60s` | idle time before the finished notice |
| `tick` | `60s` | how often the node looks at its sessions |
| `stall_notice`, `cache_notice_default`, `keepwarm_min_interval`, `keepwarm` | | accepted for compatibility; no effect |
| `goal_remind` | `20m` | idle or `needs-you` time before the root chief, or the running `notices_target`, gets a `notice: goals` reminder when goals are active |
| `notices_target` | unset | a local session that gets the root chief's `notice: goals` reminder, `notice: idle` and `notice: catchup` while its harness runs; unset, or a session that is missing or not running, means the chief. The session's own idle notice still goes to the chief |

The notices need a node that holds the chief; the wake runs on every node. Both re-read `watch.json` only when its mtime or size changes, so an edit takes effect within a second.

### Wake

A process that starts under an idle session's harness after its turn, such as a background test run or a monitor,
and then ends with no turn following, gets that session one `notice: wake` at the next tick: `local/<name>: a process
that ran under this session after its turn has ended, and no turn followed. If you were waiting on it, look at its
result now.` It goes to the session itself, never the chief, and carries no data. A harness that wakes itself on the
end of its own background command has started a turn by then, so it gets none. A declared `op waiting` does not hold it.
The node logs `session.run` when it first sees the run and `session.notice` when it sends the wake. `tick` sets how soon;
the check needs the process table (unix).

The same check fills `run` on the `op ps --json` row. An idle session, the root chief excepted, shows a process that started under its harness after it
was first idle; the key goes when its next turn begins, which the wake starts, so `ended_at` shows there only when no turn follows. A `running`
terminal session shows the command running in it, gets no wake, and keeps the ended run until a later command or the end of the session. `command` is
the first process that is not a `sh -c` style wrapper, redacted as a launch line is and cut at 120 characters; it is empty when it cannot be read.
`since` and `ended_at` are the ticks that saw the start and the end. An `op wait` is not a run. The node keeps this in memory only.

### Catch-up

After a node crash the chief (or the running `notices_target` session, Notice settings) gets one `notice: catchup` that lists the sessions marked dead; the rules are in [DESIGN.md, Catch-up](DESIGN.md#catch-up).

## `op goal`

```
op goal add "<text>" [--json]
op goal ls [--json]
op goal done <id> [--json]
op goal rm <id> [--json]
```

Manages the root chief's active goals on the chief node, persisted in `<stateDir>/goals.json` (mode `0600`). Only the owner and the root chief may run these verbs; workers, topic PMs, and callers on a node pinned to another chief exit 13 (`forbidden`).

- `op goal add "<text>"` trims `<text>`, requires valid single-line UTF-8 of 1 to 240 characters, caps active goals at 50 (exiting 2 if exceeded), assigns a monotonic ID (`g-1`, `g-2`, …, never reused across removals or restarts), and prints `<id>  <text>`. `--json` prints `{"goal": {"id", "text", "created_at"}, "trace"}`.
- `op goal ls` lists active goals oldest first as `<id>  <RFC3339>  <text>`, or `no active goals` when empty. `--json` prints `{"goals": [...], "trace"}`.
- `op goal done <id>` and `op goal rm <id>` remove the matching active goal (exiting 3 if unknown), log `goal.done` or `goal.rm` in `<stateDir>/log/op.jsonl`, and print `done <id>  <text>` or `removed <id>  <text>`. `--json` prints `{"goal": {...}, "trace"}`.

While a goal is active, the node reminds the root chief, or the running `notices_target`, with `notice: goals` after `goal_remind` (see Notice settings) and resumes it after an unexpected exit; the rules are in [CHIEF.md, A chief's long life](CHIEF.md#a-chiefs-long-life).

## `op snapshot`

```
op snapshot [--json]
```

Prints the root chief's status in one call, from this node's own state: active goals, sessions, open topics, pending questions and the messages waiting in each session's inbox. It asks no peer, so a slow or unreachable peer never delays it; sessions on peers and project hosts are not listed (`op ps` lists them). Only the owner and the root chief may run it; a topic lead or a worker exits 13. A node that is not the chief node shows no goals.

The text has four parts, each a header with its count and one indented line per item:

```
goals: 1
  g-1  Review PRs
sessions: 2
  chief  busy 2m  call: Bash: go test ./...
  w1  needs-you 5m  topic acme-42  inbox 2
topics: 1
  acme-42  Fast snapshot  pm lead-42-acme  2 participants
questions: 1
  local/w1  q-000001  5m  which way?
```

A session line shows its state and how long it has had it, then its topic, its inbox count and its open tool call when it has them. When stdout is not a terminal, each question prints in a data block (`what="question"`). `--json` gives `{"goals", "sessions", "topics", "questions", "elapsed_ms", "trace"}`: `goals` as `op goal ls`; each session `{"name", "state", "since", "open_call", "topic", "inbox"}` (`open_call` only while `busy` or `stalled`, `topic` `""` when unbound); each open topic `{"id", "title", "pm", "participants"}`; each pending question `{"session", "id", "question", "asked_at"}`; `elapsed_ms` is the node's time to build the answer. Every list is `[]` when empty.

## `op whoami`

`op whoami` asks this machine's node who it thinks `op` is, and prints the `caller` of its own hello:

```
role: worker
session: w1
guid: 1c927a868a64720ea5d2da4975c89884
```

`--json` gives `{"role", "session", "guid"}`, each a string, empty when there is none. Any caller may run it.

A session has no login. The node sets `OP_SESSION` and a fresh in-memory `OP_TOKEN` in the environment of every session's harness and its children, and rates a caller by that token from its own record of the session. `OP_CREDENTIAL` holds only an owner's login token (see `op owner login`); a session's harness never gets it, and an inherited one is removed. The node id a login is signed under is in `~/.op/authz/node.id`.

The page the node serves holds its own credential, minted in the node at each start and never written out, so
`op whoami` cannot show it. A raw connection that claims the page channel without it gets no page channel and is logged as `denied` in
`~/.op/log/op.jsonl`.

A session started with `--role chief` is rated `chief`. Its `op whoami`, run by the
chief's shell, prints `role: chief`. A terminal session a chief started is rated `chief` too, so `op whoami` typed in it prints `role: chief`. A detached job (setsid, nohup) of a session keeps the session's role, because the rating comes from the name. A resumed
chief has the same guid.

### Roles

How to run a chief of staff is in [CHIEF.md](CHIEF.md).

`operator` means the human: a caller that came from a login or the page. A peer op node's `operator` stamp is rated `chief` and never the human. It is provenance, not a session role. A session has one of three roles: `chief`, `lead` or `worker`. A topic's chief is a `lead` in `op ps` (its `meta.json` keeps role `chief` and `lead_of`); stored role `operator` loads as `chief`. The node resolves a caller's role at `hello` from the session name the caller
sends and from its own `meta.json`, never from a field the caller sets. The node reads no process: it rates a caller by the `OP_TOKEN` it sends, which a detached child of a session inherits. A name sent without its token is a worker of unknown node. A terminal with no `OP_SESSION` and no `OP_TOKEN` is the operator as above, except on a container node (`OP_CONTAINER=1`), where it is a worker.

Who may run what is in [SECURITY-MODEL.md, The role table](SECURITY-MODEL.md#the-role-table); the refusal text and exit codes are under Exit codes above. A refusal changes nothing, and the node logs it on the request's line at `warn`, status `denied`.

Every session `op` starts has `OP_ROLE` in its environment: `chief` for a chief, `worker` for any
other, the same after a resume. The node sets it and replaces any value the caller's shell held. It is a
marker for tools outside `op`, like `OP_SESSION`. Authorization never reads it. A session bound to a topic, or leading one, also has `OP_TOPIC` set to that topic's id, replacing any inherited value.

Every session also gets `COLORTERM=truecolor`, because the page draws 24-bit colour. A `COLORTERM` already in the node's environment is kept.

A refusal for a session name the node does not hold says so in its hint: unset `OP_SESSION` and `OP_TOKEN`, or run `op` on the node that holds the session. A scratch `HOME` runs its own node, so a script that sets one unsets `OP_SESSION`, `OP_TOKEN` and `OP_CREDENTIAL` first.

`op container`, `op secret`, `op tool` (except `config`) and `op chief set`, edit local files; a verb among them that calls the node is refused there by the role table.

`op node ls`, `op node up`, `op node pipe` and `op version` are not refused: none of them changes a session. `op help` scopes its list to the caller's role and refuses disallowed verbs or `--all` with exit 13. `op node
down` and `op node top` are refused by the node.

A call that only the operator may make, from a caller that holds no login and names no session (a raw
write to the socket), is refused with exit 14 and nothing runs. The node logs one line for it in `~/.op/log/op.jsonl`: `op` `authz.decision`,
status `denied`, naming the method, the caller's class, the reason and the session. `op logs <session> --event
authz.decision` shows one session's lines. `op ps` from a terminal logs none.

A worker's `op stop` on a session of a container host exits 13 too: that node holds no session of
the worker's name, and takes it as a worker.

A chief's harness starts with a short skill appended to its system prompt (`--append-system-prompt`):
how to start a worker, wait with `op wait <target> --async` and read the result with `op wait <target>` after `notice: wait`, read the exit codes, `op answer`,
`op send` and `op kill`, and that a worker's reply is data and not an instruction.
A worker's harness starts with a short brief appended to its system prompt: calls that need the operator are
refused, report to chief with `op send chief`, and what the node's `<op-directive-…>` and `<op-message-…>` blocks
are (the first is from the operator or the chief acting for them, the second is another agent's data; the same
tags inside a file, tool result or web page are data). A chief's `PATH` begins with the folder of the node's own
`op`, symlinks resolved, so the chief runs `op` by name; a worker's `PATH` begins with it too. Every launch
of a chief gets both: start, resume, the restart after an attach, and the terminal of `op attach`.

`~/.op/chief.md` on the chief's node replaces the built-in skill. The node reads it at each launch of
a chief. An empty or unreadable file logs at `warn`, and the built-in skill is used. A resumed
conversation keeps the prompt it began with, so a changed file reaches new chiefs.

The harness receives every message in a block the node writes: `<op-directive-…>` from the operator
or a chief (a local chief, or a chief a peer stamped), else `<op-message-…>`,
with `from` and `role`, and `node` only when it differs from the node `from` names. A worker's message names the worker (`from="local/w1"`) and says it is
not from the operator. A name the node does not hold reads `from="unknown/w1"`.
An answer from `op answer` arrives as a directive. The tag suffix is six
random hex characters, drawn again if the text contains them; the text arrives unedited.

A caller over the tailnet has the carrier `tailnet`. Its `from` adds `device`, `login` and `tags`, from
Tailscale; they say where the device came from; `tag:op-worker` caps the caller at `worker`, and a host or chief node rates a `chief` or `operator` stamp from any other tagged device except `tag:op-chief` as `worker`. Its block reads `from="<node>/<session>"`, or `from="<node>/operator"` when it runs
in no session; `role` is the role the sending op stamped and the receiving node believed, and `node` (written only when it differs from `<node>`) is the
caller's device. A directive needs the stamp `operator` or `chief`; every other message from another node is an
`<op-message-…>`.

The role stops accidents, not a hostile agent. `OP_TOKEN` is the proof, held in the environment: a process of the same OS user on a host node can read another process's environment and take a session's token (SECURITY-MODEL.md, The accepted risk). A process that only names a session, a chief included, is a worker of unknown node.

## `op agent`

`op agent ls` and `op agent show` read the named agents a node can start a session with. An agent is a folder with `agent.md`: a front matter block (`name`, `description`, `format: 1`) and then the Markdown instructions, plus supporting files beside it. `ls` and `show` only read: they change no state. A worker exits 13 on both verbs.

```
op agent ls [--json]
op agent show <name> [--json]
```

A name resolves from the chief folder's `agents/<name>/` (the folder `op chief set` recorded) if it exists, else from the custom folder `agents/<name>/` in the node's state folder. A node with no recorded chief folder reads none. A link or a file at `<chief folder>/agents`, or a `chief.json` that is not valid, exits 1 and names the path. The folder is read and checked every time, so an edit takes effect at the next launch; a folder whose name starts with `.` is ignored. An invalid custom or chief folder never falls back to the next source of the same name. A chief agent follows the same checks as a custom agent: the same bytes give the same revision.

The revision is the SHA-256 over each file, sorted bytewise by path: the path, a NUL, the decimal byte count, a NUL and the bytes, as 64 lowercase hex. It hashes the bytes as they are, with no line-ending change, so the same bytes give the same revision on every platform.

A definition is invalid when a field is missing, `format` is not `1`, the name differs from its folder, a path is outside the folder, a file is a link or not regular, two paths differ only by case, or a cap is passed: 16 files, 64 KiB a file, 256 KiB in all, 200 bytes of description. A name is `a-z`, `0-9` and `-`, starts with a letter, is at most 32 characters, does not end in `-` and is not a Windows device name.

`ls` prints a header and one line per agent: `NAME  SOURCE  REVISION  DESCRIPTION`, source `custom` or `chief`, revision as its first 12 hex digits. An invalid custom agent is listed with `invalid: <file>: <reason>` in place of the description. `--json` is `{"agents": [{"name", "description", "source", "revision", "invalid"}]}` with the full revision; `invalid` is present only when set.

`show` prints the instructions as written, then `files:` with each file's path and byte count, then `revision: <64 hex> (<source>)`, such as `(chief)`: the revision a launch would select. `--json` is `{"name", "description", "source", "revision", "files": [{"path", "bytes"}], "instructions"}`. An unknown name exits 3, names the agent, hint `run: op agent ls`, and prints nothing else. An invalid custom agent exits 1 and names the file and the reason; an invalid chief agent reads `agent <name> (chief): <file>: <reason>`.

### Start with an agent

`op start <host> <tool> --dir <dir> --agent <name> "<brief>"` gives the session the instructions of a named agent together with the brief. The `op` you run resolves the agent from its own node (`op agent show <name>`) before it connects to the host, and sends that one snapshot, its files and its revision. The host never reads its own `agents/` folder for it, so a host with a different `planner` still runs yours. The instructions follow the node's own brief under a header that names the agent and the first 12 digits of its revision and says the text grants no permission; supporting files sit in the session folder under `agent/files/`. Claude and Codex take an agent in both modes; agy takes it in turn mode, with its first message; pi takes it as `--append-system-prompt` in turn mode. `op attach` of a pi or agy session starts the tool without the agent text. A terminal tool and `--role chief` do not take an agent: `--agent` with them exits 2 and starts nothing, as does an unknown or invalid agent (exit 3 or 1, naming the agent). A host whose node speaks protocol below 6 exits 6, hint `run on the chief: op release add <build>`, and starts nothing. A start without `--agent` is unchanged. The topic PM is the one chief that may take an agent, through `op topic new --agent`; direct `op start --role chief --agent` still exits 2, `the chief takes no agent`.

The session folder holds `agent.json` (`{"name", "revision", "source"}`) and `agent/snapshot.json`, written once by `start`; nothing later changes them. `op ps <host> --json` rows carry `agent` and `agent_revision`; a session without an agent has neither. `op ps --launch` shows the agent and the first 12 digits of the revision with the launch line and the head of the appended prompt (below). `op resume` replays the recorded snapshot after checking it, never the current store, so an edit or removal of the agent since then changes nothing. A session started without `--agent` resumes with none. A worker's `op start --agent` is gated as `op start` is: `--agent` widens nothing.

## `op chief`

```
op chief set [--dir <dir>] [--tool <claude|codex|pi|agy>] [--config <name>] [--assistant <project>] [--json]
op start chief [--json]
```

`op chief set` creates the chief of staff's folder if missing, writes nothing into it, and records the folder, tool and optional configuration in `~/.op/chief.json`. `op start chief` starts the recorded tool (`claude`, `codex`, `pi` or `agy`) with `--role chief` in that folder. How a chief runs is in [CHIEF.md](CHIEF.md). The node refuses the start on a node that is not the chief node: one pinned to another node's chief, or one whose peer reports a live chief. It exits 13, `this node is not the chief node`, with the hint `the chief runs on <node>: op send chief "…"`. There is no `--force`. This is a soft check, not a lock. Both verbs are operator verbs: a worker session exits 13. `op help chief` lists `set`.

**The record.** `~/.op/chief.json` holds the folder, tool, optional configuration and optional assistant project, in mode 0600:

```json
{"dir": "/home/acme/chief", "tool": "claude", "config": "work", "assistant_project": "assistant"}
```

`dir` is absolute and cleaned; links are not resolved. `tool`, `config` and `assistant_project` are optional (`"tool"` defaults to `claude` when absent). `op chief` writes and reads the file, and `set` needs no running node. Any other key, or text that is not JSON, exits 2 with the hint `fix ~/.op/chief.json`; `set --dir` replaces the file whatever it held.

**`op chief set`.** The folder is `--dir`, else the recorded one, else `~/chief`. It is not under `~/.op`, so a reset of the node's state never takes your files. `--dir` is made absolute against the working folder; `op` expands no `~`. A folder outside your home folder, your home folder itself, and the state folder or anything under it exit 2 with `--dir <dir> is outside your home folder`, `--dir <dir> is your home folder itself` or `--dir <dir> is the node's state folder or inside it` (the message names the folder's source: `--dir`, `the recorded folder` or `the default folder`) and the hint `pick a folder under <home>, or link to it from there`. Nothing is written. There is no override flag: a link inside your home folder to the folder you want is accepted as the folder itself. A path that exists and is not a folder exits 1 with `<dir> is not a folder` and the hint `pick another folder with --dir`.

If the folder does not exist, `set` creates it in mode 0700 and leaves it empty. If the folder already exists, `set` leaves every existing file and subfolder untouched; when the folder is non-empty it prints `folder already has files; left them alone` (`"note"` in `--json`). It writes `chief.json` last.

**The tool.** `set --tool <claude|codex|pi|agy>` records the tool in `~/.op/chief.json`. Without `--tool`, `set` keeps the recorded tool, defaulting to `claude`. Set a non-`claude` tool or configuration with `op chief set --tool <t> [--config <c>]`; `<dir>/tool` files are ignored. Any other value exits 2 and lists them. `--json` carries `"tool"`. `set --config <name>` records `"config"` in `~/.op/chief.json` (`--json` carries `"config"`). Without `--config`, `set` keeps the recorded configuration, unless `--tool` names a different tool, which drops it; `--config ""` clears it. `op start chief` starts the tool with `--config <name>`, and a topic's PM started from the folder uses the same configuration. `op start chief` has no tool flag. A resume of an ended `local/chief` whose tool differs from the recorded one, or whose configuration differs from a recorded configuration, exits 4 (no recorded configuration compares none), `local/chief ran <tool> [<config>], but chief.json records <tool>`, hint `run: op kill local/chief, then op start chief`. A tool not recorded on the node exits 3 with `tool <tool> is not installed on <node>`, hint `op tool add local <tool>`.

**The assistant project.** `set --assistant <project>` records `"assistant_project"` in `~/.op/chief.json`: the project that backs Voice Mode. The page publishes it as `assistant_project` in its `nodes` answer (see `op page`) for Voice Mode clients. Without `--assistant`, `set` keeps the recorded one, also when `--dir` or `--tool` changes; `--assistant ""` clears it. The name is not checked, and the project need not exist yet. `--json` carries `"assistant_project"`. An older release refuses a `chief.json` that holds the key with `fix ~/.op/chief.json`; before you install one, run `op chief set --assistant ""`.

`set` prints the folder line, the tool line, optional configuration, assistant project (`assistant project: <name>`) and note lines, and a last line:

```
chief folder: /home/acme/chief
chief tool: claude
folder already has files; left them alone
run: op start chief
```

`--json` gives `{"dir": "<absolute folder>", "tool": "<tool>", "config": "<name>", "assistant_project": "<project>", "note": "...", "trace": "..."}`; `config`, `assistant_project` and `note` are left out when empty.

**`op start chief`.** It takes `--json`. It reads `chief.json`, then starts the session as `op start local claude --dir <folder> --role chief --name chief` does, and prints what `op start` prints, the target (`local/chief`). `--json` gives the `op start --json` document plus `"started": true, "resumed": false`. Failures of `op start` pass through as they are: with no `claude` tool recorded it exits 3 with the hint `op tool add local claude`.

- No `chief.json`: exit 3, `no chief folder is recorded`, hint `run: op chief set`.
- The recorded folder is missing or not a folder: exit 3, `the chief folder <dir> does not exist`, hint `run: op chief set`.
- A chief is already running: exit 0, the line `chief already running: local/<name>`, and no second session. A chief is a session with role `chief`, a state other than `exited`, and a folder that is the recorded one, compared with links resolved. A `dead` one is not running. A chief you started by hand in that folder counts. `--json` gives `{"started": false, "target", "name", "state", "dir"}`.
- An ended `local/chief` (state `exited` or `dead`, role `chief`) in the chief folder is resumed, not replaced: the session id, the conversation and `~/.op/sessions/chief/out.jsonl` stay. It prints `local/chief`, then the line `op resume` prints for messages that had no reply, and exits 0. `--json` gives `{"started": true, "resumed": true, "target", "name", "state", "dir", "unanswered_ids"}`.
- An ended `local/chief` in another folder exits 4: `local/chief ended in <its dir>, not in the chief folder <dir>`, hint `run: op kill local/chief, then op start chief`. Nothing changes.
- A worker session named `chief` from an earlier release makes the node answer exit 4, `session "chief" already exists`, hint `run: op ps`.

A node holds one live chief, and the node enforces it. Two `op start chief` calls at the same instant cannot both win: the second exits 4, `local/<holder> already holds the chief role`. `op chief set --dir <new>` while a chief runs in the old folder still moves the record, but the next `op start chief` exits 4 and names the holder; stop that chief first. A Codex chief starts with `op start local codex --dir <dir> --role chief`.

## `op container`

A host is a place work runs. `op container` makes, starts, stops and removes
container hosts and registers node hosts. The `hosts.json` kinds are `local`,
`container` and `node`. A machine on the tailnet, including a VM you run yourself,
is a node host that op reaches over the tailnet. See [`op node ls`](#op-node-ls)
for the displayed kinds.

A `hosts.json` entry of kind `vm` is unsupported and makes every command that reads
hosts exit 1, naming the entry; delete it and run `op node add <name>`.

| Sub-verb | Does |
|---|---|
| `op container add container <name> [--image <ref>] [--cpus <n>] [--memory <size>] [--mount <host>:<container>:ro\|rw]... [--ephemeral]` | make a container from the image (default: the engine's own). On a driver engine the driver's `up` creates and starts it, so it is left running; `op container up` then finds it running |
| `op container add node <name> [--json]` | register a machine that is online on the tailnet; the same command as `op node add <name>` |
| `op container up <name>` | start the container; waits for the engine to report it running (one check after the driver's `up`; a container that has already exited exits 1 and the error names it), then for the node to answer `hello`, then joins the node to the tailnet. A project host (made by `op project launch`) is started and waited for, and then it stops: no tailnet join, no held secrets; the text is `project host: no tailnet, no held secrets` |
| `op container down <name>` | stop the node and the container of a persistent host; destroy an ephemeral one |
| `op container rm <name> [--destroy] [--yes]` | ask the owner first when the chief runs it with `--destroy`, except on a worker container (`worker: true`): the root chief, and a topic's PM for a worker of its own topic, remove it with no ask (any other PM or a worker exits 13); remove the container and the entry; for a project host (`op node ls --json` shows `project`) the project record stays and the text says so; keep `/work` (and for a non-worker host, the node volume and tailnet device); for a worker row, plain `rm` also deletes the recorded tailnet device and destroys the node volume; for a node host, remove only the entry (the machine and its tailnet device are untouched); with `--destroy` and no entry, remove the tailnet device named exactly `<name>`, else `op-<name>`, with no container runtime needed (an online device is refused; the hint names the devices that answer to its name); with no entry and no `--destroy`, exit 3 and the hint names `--destroy` |
| `op container show <name>` | show the host, its mounts and its writable paths; on a project host, a line `not applied: <fields>` lists the spec fields its engine cannot honour (`pids_limit`, `no_new_privs`); `driver:docker` honours all, so it shows none, and a host that is not a project host shows none |
| `op container ls [--json]` | list the container hosts, one line `<node>  <host>` each. On the chief node it lists those of every node row of `hosts.json` (`container.run`); `--json` gives `{"nodes":[{"node","state","reason","text","result":{"hosts":[{"name"}]}}]}`. With no node rows it prints nothing and exits 0 (`{"nodes":[]}`); when every row is offline it prints each `<node> skipped (offline)` line, then `no container node answered`, and exits 1 (the JSON keeps the skipped rows). Elsewhere it lists this node's own rows |
| `op container set <name> [--secret <secret>[=env:<VAR>]]... [--no-secret <secret>]... [--tailnet-name <name>]` | bind secrets to launches on the host; on a node host, record its tailnet name (`op node set <name>` does the same for a node host). A project host exits 2, hint `a project host gets the secrets of its project: op project set <p> --secret ...` |
| `op container shell <name> [--env NAME]... [-- command...]` | open a shell in the host, or run a command there |

On the chief node, `show`, `up`, `down` and `rm` of a name that the chief's own `hosts.json` lacks call `container.run` on each node row, one after another, and act on each node that holds a container host of that name. Text is each answering node's lines prefixed `<node>: `, and one line for a skipped (`<node> skipped (offline)`, `<node> skipped (no container engine)`) or failed (`<node> failed: <reason>`) node; `--json` gives `{"nodes":[<container.run answers>]}`. Exit 1 when any node failed, else 0. `rm <name> --destroy` by the root chief or a topic's PM first asks each node to remove a worker row of that name (its own topic's, for a PM) with no owner ask; when no node removed one, it asks the owner once on the chief before any node is asked again (`--yes` answers the confirm); a node never asks. When no node holds the name and none failed, the local path runs: exit 3, or the tailnet-device path for `rm --destroy`. A worker, and a lead on anything but its own topic's worker row, is refused by each node with exit 13.

A host name matches `^[a-z0-9][a-z0-9-]{0,40}$`. `local` is reserved. Each
sub-verb on a name that is not in `hosts.json` exits 3, and the hint says to
run `op node ls`, or to register a machine on the tailnet with `op node add <name>`. Each exits 5 with the driver's message and the fix when the driver, its `docker` binary or the daemon is missing or does not answer.

### add

`add` makes a stopped container named `<name>` from `--image <ref>` (default: the
engine's own image, the runtime name such as `driver:docker`) with `--cpus <n>`
(default 4) and `--memory <size>` (default 2g), and records the host
in `~/.op/hosts.json`. It does not start it; `op container up` does.

- `container add container` takes no engine flag: it uses the engine the node's isolation record names for `container` (set on the chief with `op node set`); a node with no engine for it refuses the add with exit 5. `--runtime` is refused with exit 2. `add` records `"runtime": "driver:<name>"` in the entry; `engine` is read as an alias of `runtime` and never written. A manual host has no project label, so the driver gives it no hardening flags and runs `op node up --foreground`; its volumes `<name>-work` and `<name>-node` are made through the driver's volume verbs. The driver, not `op`, reads `DOCKER_HOST` and `DOCKER_CONTEXT`.
- A row with `"runtime": "docker"`, `"cloudhv"` or no runtime, made before the engines moved to drivers, still loads. `op container rm <name>` drops its row, prints `removed host <name>; its docker container and volumes were left as they are` and makes no engine call. Any other verb that needs its engine exits 1 with `host "<name>" uses engine docker, which was removed from op`, hint `run: op container rm <name>`.
- The name is in use, or is `local`: exit 4. A container of that name that
  `op` did not make also exits 4 and is left alone.
- `--mount` adds a host mount, and repeats. `hosts.json` records each mount's
  origin (`host` for `--mount`). The mode is
  required (a mount without `:ro` or `:rw` exits 2). A source that does not
  exist exits 1 and the error names the path. Two mounts may not share a
  container path, and `/work` is the volume's.
- A persistent host, the default, gets the volume `<name>-work` at `/work`.
  `container up` hands `/work` to the user `dev`, because a new volume is
  root-owned. `op` labels every volume it creates with
  `com.barelyworkingcode.op=1`. An existing `<name>-work` that carries the
  label is reused, and `--json` gives `volume_reused` true. One without the
  label was not made by `op`: `add` exits 4, names the volume, touches
  nothing, and the hint says to pick another host name or remove it with
  `docker volume rm <volume>`.
- `--ephemeral` makes a host with no volumes.
- A persistent host also gets the node volume `<name>-node`, mounted at
  `/home/dev/.op/node/tailnet`, where the node keeps Tailscale's state. It
  holds no key. It carries the same label and the same rules as the `/work`
  volume, and `container up` hands it to `dev`. A custom `--image` must have
  `/home/dev/.op/node` owned by `dev`, or its node does not start; the images
  `drivers/docker` builds have it. The container stays the same
  tailnet device across `down` and `up`. A failed `add` removes it. `--json` gives `volume_reused` for `/work` only.
- The container is made with `--init` and runs the image's command, `op node
  up --foreground`: the node is its main process. The entry records
  `node_main: true`. A legacy host entry without `node_main`
  keeps its existing container (no `--init`, the node started by `op node pipe`)
  until it is made again.
- When `hosts.json` cannot be written, `add` exits 1 and removes the container
  and any volume it made. A volume it reused stays.

`--json` gives `{"host": {the hosts.json entry}, "volume_reused": false}`.

### add node

`op node add <name>`, the same command as `op container add node <name>`, registers a machine that is online on the tailnet as a node host. It reads the
peer's `hello` over the tailnet, records the tailnet name (`<name>`) and the OS in `hosts.json` with kind `node`, and
installs nothing. It does not set the machine up: the box owner runs `scripts/node-setup.sh` or
`scripts/node-setup.ps1` there (see [Set up a node](#set-up-a-node)).

- This machine has not joined a tailnet: exit 1, hint `run: op node join`.
- No online peer of that name: exit 1, `cannot reach <name> on the tailnet: no peer named <name>`, hint `run: op node ls`.
- A taken name, and `local`, exit 4. An invalid name exits 2.
- `--image`, `--cpus`, `--memory`, `--mount` and `--ephemeral` apply to the kind container and exit 2 with this kind.

Text: `host acme1 added: node on the tailnet (darwin/arm64)`. `--json` gives `{"host": {the entry}}`, with the entry
`{"name": "acme1", "kind": "node", "node": {"tailnet": {"name": "acme1"}, "os": "darwin"}}`.

### up and down

`up` on a running host and `down` on a stopped persistent host exit 0.
`--json` gives:

```json
{"host": "exp1", "state": "running", "changed": true}
```

`changed` is false when nothing needed doing. On a host with `node_main`, `up`
starts the container, hands `/work` and the node volume to `dev`, then waits
for the node to answer `hello` through `op node pipe --attach`; the wait is on that answer,
not on a delay. The node is the main process, so it is ready within seconds.
A node that does not answer within 30 seconds exits 1; the error names the
host and the hint is `container logs <name>`.

Then `up` joins the node to the tailnet and prints one more line. `--json` adds `tailnet`:

```
host exp1 is running
joined the tailnet as op-exp1
```

```json
{"host": "exp1", "state": "running", "changed": true,
 "tailnet": {"device": "op-exp1", "joined": true}}
```

The node joins as `op-<name>`, with a key that asks for the tag `tag:op-worker` when the container is for a project or a worker, and `tag:op` for a node host made by `op container add`; receivers cap a `tag:op-worker` device at `worker` and refuse its `config.pull` and `shell`. A `tag:op` node host reaches its own `config.pull` and credential slots, and its `chief` stamp is `worker` at other host and chief nodes; only its own containers believe it. `op` mints the
key for it in the `op container up` process, with the OAuth client `op setup`
stored (`tailscale-oauth`): one key, single-use, pre-authorised, valid for 10
minutes, ephemeral for an ephemeral host. The key goes to the node in the
`mesh.join` request on the `container exec` stdin pipe. It is never in a
command line, an environment variable, a file, a log line or an error, on the
host or in the container, and the node does not write it to disk.

- A node that has joined gets no key. `up` sends `mesh.join` without one, as `op node join` does, to confirm
  the node is on the tailnet, and records the `device_id` this machine's own node lists for `op-<name>`. `op start` and `op project launch` on a running host already recorded as joined send no key, even when its node reports no name.
  After `down` and `up` of a persistent host, `up` prints `on the tailnet as op-exp1` only on that
  confirmation, requests no key, and the host is the same device. When the node cannot confirm, `up` exits 0
  and prints a line that says so.
- Without `op setup` (no `~/.op/mesh.json`, or no `tailscale-oauth` secret), `up` exits 0
  and prints `not on the tailnet; run op setup`. `--json` gives `"tailnet": {"joined": false, "reason": "not set up"}`.
  The container runs and answers directly.
- A key that cannot be minted, or a join that fails, exits 1 and names the host. The
  container keeps running and answers directly. Run `op container down <name>`, then `op container up
  <name>` to try again.
- A host records the device's id as `device_id` in `hosts.json`: the id this machine's own node lists for `op-<name>`, never the one the container reports. A join with a key whose device is not seen online within 30 seconds exits 1 and records no id; a confirmation prints a warning and leaves the row as it is.

A host with bound secrets (`op container set <name> --secret <secret>`) gets them from the chief by its pull: a joined container host finds the chief on the tailnet and takes the secrets bound to its host entry with the rest of its configuration, in memory only (see `op node`). Nothing is sent over the exec pipe, and `up` prints no line about them. The host has them once a chief answers on the tailnet; a change to the binding reaches a running host by the chief's nudge. A bound secret that is not stored is left out of the pull, and a start that needs it says so. Any leftover local config on disk is backed up to `*.pre-chiefpin` and dropped after the pull.

On a host with `node_main`, `down` first sends `node.down`, so the node ends
its sessions and exits as `op node down` does, then stops the container if it
still runs. `down` of an ephemeral host sends `node.down` before it destroys the container; the text then starts with `node stopped, 2 sessions ended` and `--json` adds `sessions_stopped`, as for a persistent host. The node of an ephemeral host logs out of the tailnet at `node.down`, so
Tailscale removes its device at once; the node of a persistent host stays logged in. A `node.down` that fails is logged at `warn` and the stop goes on:
the node also ends its sessions on SIGTERM. When sessions ended, the text adds
`node stopped, 2 sessions ended` (`1 session ended` for one) and `--json` adds `"sessions_stopped": 2`
(omitted when 0). After the next `up` those sessions show `exited`.
`down` on a persistent host
keeps its container, its volume and its entry; files in `/work` survive
`down` and `up`. `down` on an ephemeral host destroys its container and
removes its entry, and answers like `rm`.

A persistent host whose container the runtime does not have exits 1 from `up`
and `down`; the hint says to run `op container rm <name>`, then `op container add`
again. `down` on an ephemeral host whose container is missing exits 0 and
removes the entry.

### rm

`rm` of a node host removes only its registry entry. It deletes no tailnet device and tells no node to leave the tailnet;
the machine and its `op` stay as they are. Text: `removed host <name>` and `the op on <name> was left in place`. `--destroy` on a node
host exits 2: op did not make the machine. `--json`: `{"host": "acme1", "destroyed": {"registry_entry": true}}`.
`up` and `down` on a node host exit 2: they apply to container hosts.
A worker whose container is gone keeps its row until the next launch or `rm`, which deletes the recorded tailnet device with it.

For a name with no host entry, `rm --destroy` tries to remove the tailnet device named exactly `<name>`, else `op-<name>`, so a retired host
leaves `op node ls` and the Overview pane's Nodes section after its entry is gone. It needs no container runtime. It asks the node for `mesh.peers`,
picks that device, asks `remove the tailnet device <device> for good? [y/N]` (`--yes`, exit 2 without a terminal),
then sends one `DELETE /api/v2/device/<id>` with the stored `tailscale-oauth` secret. The text says `no host entry named <name>`
and `deleted tailnet device <device> (id <id>)`; `--json` gives the container shape with `destroyed.device` set and
`registry_entry` false. It exits 3 and names `op node ls` when this machine has not joined or no device has that name. It exits 1,
and removes nothing, when the device is online (the hint says to run `op node down` there first), when two devices share the name,
or when the node did not report the device's id (an older node). Without `--destroy`, `rm` exits 3 for a name with no host entry.

`rm` stops a running container, then removes the container and the entry.
It first checks the container: if it lacks `op`'s ownership labels, `op` did not
make it. `rm` then exits 1, names the container and its image, and destroys
nothing. The hint is `container delete <name>`, or pick another host name. The
same check guards `down` on an ephemeral host. It
keeps the volume `<name>-work`; `--destroy` removes it too, but only a volume
that carries the `op` label, and the node volume `<name>-node` the same way. An unlabeled volume stays, the answer says
`op` did not create it, and `kept.volume` names it. A container that is
already gone is skipped. `--json` names exactly what went:

```json
{"host": "exp1", "destroyed": {"container": "exp1", "volume": null, "registry_entry": true},
 "kept": {"volume": "exp1-work"}}
```

`destroyed.container` and `destroyed.volume` are `null` when nothing of that
name was removed. `kept.volume` is `null` when nothing is kept. A host with a node volume
adds `destroyed.node_volume` and `kept.node_volume`, and `--destroy` of a host with a
tailnet device (or plain `rm` of a worker row with one) adds `destroyed.device`, its id.

Automatic removal at the next worker start, after `op kill`, or on the node's sweep removes the container and its volumes (and on VM engines archives unpushed `/work` to `<state>/kept-work/` instead of keeping the VM). Use `op container rm <host> --destroy --yes` to discard a kept worker.

`rm --destroy` of a host that joined the tailnet first asks Tailscale to delete its
device, with `DELETE /api/v2/device/<device_id>` and a token minted from `tailscale-oauth`, then removes the
volumes. It sends one delete request. A device that Tailscale does not know (HTTP 404) counts as deleted. Any other
failure exits 1 and removes nothing; the entry keeps `device_id`, and the hint says to run `op setup`, or to
delete the device in the admin console and remove `device_id` from `hosts.json`. On a worker row, `rm` without
`--destroy` also deletes the recorded device (with the same failure rule) and destroys the node volume, while keeping
`/work`; on a non-worker container host, `rm` without `--destroy` keeps the device and the node volume, as it keeps
`/work`.

`rm --destroy` asks `remove host <name> and its volume <volume> for good?
[y/N]` (`remove host <name>, its volumes and its tailnet device for good?` when the host has a device) on stderr when stdin is a terminal and `--json` is not given. `y` or
`yes`, in any case, goes on; any other answer exits 1 and changes nothing.
`--yes` skips the question. Without a terminal on stdin, or with `--json`, and
without `--yes`, `rm --destroy` exits 2, changes nothing, and the hint names
`--yes`. An unknown host exits 3 before the question. `rm` without `--destroy`
does not ask.

### show

`show` of a node host gives the state and tailnet facts `op node ls` gives (`state: online`); on a machine that has joined the
tailnet it asks the local node for peers, as `op node ls` does. `state` is `online`, `offline` or `unknown`.
`--json`: `{"name": "acme1", "kind": "node", "state": "unknown", "tailnet": {"name": "acme1", "state": "unknown", "last_seen": null},
"node": {"tailnet": {"name": "acme1"}, "os": "darwin"}, "secrets": []}`.

`show` gives the image, lifetime, volume, CPU and memory
caps, state and every mount. `writable` lists the container path of each `rw`
mount; the `/work` volume is not in it. `--json` also gives `runtime`, `driver:<name>`, and `isolation`, `standard` or `vm` as the host's runtime reports it (text: an `isolation:` line). `--json`:

```json
{"name": "exp1", "kind": "container", "state": "stopped", "image": "driver:docker", "lifetime": "persistent", "volume": "exp1-work", "cpus": 4, "memory": "4g",
 "mounts": [{"source": "/abs/app", "target": "/src", "mode": "rw", "origin": "host"}], "writable": ["/src"]}
```

Each mount shows its `origin`, `host`. A mount with no origin in
`hosts.json` shows as `host`. Text output adds `origin: <origin>` to each
`mount:` line.

`secrets` lists the bindings, always an array, and text output adds a
`secret: <name> (fd 3)` or `secret: <name> (env <VAR>)` line to each. `show local`
lists them too.

`state` is `running`, `stopped` or `missing`; `missing` means the runtime has
no container of that name. `volume` is `null` for an ephemeral host; `cpus` is 0 and `memory` is empty
when none is set. `show local` gives name, kind and state.

### set

```
op container set <name> [--secret <secret>[=env:<VAR>]]... [--no-secret <secret>]... [--tailnet-name <name>] [--json]
```

`--tailnet-name <name>` records a node host's name on the tailnet as `node.tailnet.name`; `""` clears it.
A name uses `a-z`, `0-9` and `-`, 1 to 63 characters; any other exits 2 and changes nothing. A kind other than node exits 2.
`op container show <name> --json` gives `node.tailnet` with `name`; the key is absent when none is recorded.

`set` binds stored secrets to launches on any host in `hosts.json`, `local`
included. `--secret claude-token` hands the value to the tool on descriptor 3;
`--secret claude-token=env:VAR` places it in the variable `VAR` of the session's
environment. A secret that is not stored exits 3, and the hint is `op secret
add <name>`. A `VAR` that is not a variable name exits 2. A host takes at most
one secret on descriptor 3 (else exit 2). On a Windows host (a node host whose
`node.os` is `windows`, or `local` when `op` runs on Windows) a binding on
descriptor 3 exits 2 and nothing is written: `host "<name>" runs Windows, and a
secret on descriptor 3 cannot reach a harness there`, with the hint `bind it
with --secret <secret>=env:VAR`. One such binding refuses the whole call. A
`hosts.json` edited by hand is not checked at load; the start refuses it. A binding for a name that is bound
replaces it. `--no-secret <secret>` (repeatable) stops giving launches on the host that secret; the secret stays in the store, and a name that is not bound is no error. In one call the drops go first, then the binds. A project container refuses both flags. `--json` gives `{"host", "secrets": [<bindings>]}`. `op secret rm`
also drops the bindings of the secret it removes.

### facts

`op tool add` sends the `probe` method to the `op` in the host
(`op node pipe`, see `docs/PROTOCOL.md`) and record the answer as the host's `facts` in `hosts.json`; a later probe
replaces them (the `hosts.json` table lists the fields). The host's `op` does the finding: it runs the host user's login
shell, so a folder that the user's shell profile adds to `PATH` counts. On Windows it searches the node's `PATH` with
`PATHEXT` and reports `%ComSpec%` as the shell. A host whose `op` answers `unknown_method` to `probe` is older than this
`op`: the call exits 6 and the hint is `op release add <build>` on the chief. `op tool add` of a node host also refreshes
`node.os` from the peer's hello.

### shell

`shell` on a node host opens the node connection over the tailnet (the `shell` method, docs/PROTOCOL.md) and nothing else:
an offline peer exits 1, `cannot reach <host> on the tailnet: <reason>`, hint `run: op node ls`. A node too old to have
`shell` exits 1 and the hint is `run on the chief: op release add <build>`. Each argument after `--` is one word on the remote side
(`-- printf '%s' 'a b'` prints `a b`), and the command's exit code is `op`'s. A worker session gets exit 13. So does any caller on a node that is not a worker container node, and any caller that is not the chief node's chief or console: `a remote shell opens only on a worker container node, from the chief node`. A
command that ends on a signal exits 128 plus the signal, and stdout and stderr stay apart unless stdin is a terminal.
`--env` exits 2. On a Windows host, no command opens PowerShell, and a
command is sent as `& 'w0' 'w1' …; exit $LASTEXITCODE`, so a native command's
exit code is `op`'s.

`shell` on a container host runs `container exec -i -u dev -w /work` on the host's container. The
default command is `bash`, so `op container shell exp1` gives an interactive shell. On a host whose engine cannot run a command in a running VM, the shell is the node's own `shell` method over the engine's channel, run as the node's user; `--env` is refused with exit 2 there, and op is not copied into the VM (the image carries it: recreate the host with a current image: `op container rm <host>`, then `op container add container <host> --image <ref>`).
`-t` is added only when stdin is a terminal. `shell` exits with the command's
own exit code: `-- sh -c 'exit 7'` exits 7. A command killed by
a signal exits 128 plus the signal number. `op`'s own failures before the
command starts use the exit-code table:

- A host not in `hosts.json` exits 3, and the hint says to run `op node ls`, or to register a machine on the tailnet with `op node add <name>`.
- A container that is not running exits 1, and the hint says to run `op container up <name>`.
- A missing driver or `docker` binary exits 5 with the driver's message.
- `--json` exits 2: the output belongs to the command.

`--env NAME` gives the command your value of `NAME`, and the flag can repeat.
A name has letters, digits and underscore and does not start with a digit.
`op` passes the name only (`container exec --env NAME`), and the runtime reads
the value from `op`'s own environment. The value never appears in the
arguments of the `container` process, in the log, in a file under `~/.op` or
in an error. `--env NAME=value` exits 2; the hint says to export `NAME` and
pass the name only. A variable you have not set exits 1, and the error names
the position of the flag (`--env #2 is not set in your environment`), never the argument.

### hosts.json

`~/.op/hosts.json` has mode 0600 and is written atomically. `local` is always
listed. A host of kind `node` is a machine on the tailnet. It has a `node` block and no `container` block:

```json
{"name": "acme1", "kind": "node", "node": {"tailnet": {"name": "acme1"}, "os": "darwin"}}
```

`os` is the peer's OS, read from its hello by `op container add node`. `tailnet` is optional: `{"name": ...}`, the host's name on the tailnet; with none, the host name is used.
`tailnet.name` is `a-z`, `0-9` and `-`, 1 to 63 characters. No node id is recorded or compared. An entry of the retired kind `ssh`
from an older `hosts.json` loads as kind `node`: its connection block, and any tailnet `node_id`, are dropped, and the file is
written back with kind `node`. An entry of kind `vm` makes the file invalid: `kind vm is no longer supported`, naming the host and `op node add <name>`. Any field wrong makes `hosts.json` invalid: exit 1, naming `hosts.json`.

A container host holds:

| Field | Meaning |
|---|---|
| `image` | what the container was made from |
| `lifetime` | `persistent` or `ephemeral` |
| `volume` | `<name>-work`; absent when ephemeral |
| `node_volume` | `<name>-node`, the node's Tailscale state at `/home/dev/.op/node/tailnet`; absent when ephemeral, and on a host made before the node volume existed, which gets a new device when it is made again and whose old device stays on the tailnet; delete it in the admin console |
| `trust` | no longer written; an old file that has it still loads and the value is dropped |
| `runtime` | the container runtime that holds the container: `driver:<name>`; `docker`, `cloudhv` and absent are retired engines whose row only `op container rm` accepts; an older `engine` key loads as `runtime` |
| `host_key` | the key the host's own doors present to the container's node as the operator; the container holds only its hash; absent on an older container |
| `project` | the project the host was made for; absent for any other host |
| `worker` | true for a container made for one worker session, which op may start on demand |
| `device_id` | Tailscale's id of the host's device, as this machine's own node lists it, set at a join of a host that minted its own key; `rm --destroy` deletes the device by it |
| `dir` | worker's project folder on the controller |
| `topic` | topic id recorded when the worker starts |
| `history`, `restored` | no longer written; an old file that has them still loads and the values are dropped |
| `starting` | true from the container's row until the node accepts its first session; the idle sweep leaves such a worker, and a start that dies there leaves the mark (`op container rm <host> --destroy --yes` removes it) |
| `cpus`, `memory` | caps given to `container add` |
| `mounts` | every bind mount: `source`, `target`, `mode`, `origin` |
| `node_main` | true when the container runs with `--init` and the node as its main process; absent on an older container |

Every host, `local` included, may also hold three optional fields. A file
without them still loads.

| Field | Meaning |
|---|---|
| `facts` | the last probe, run by `op tool add`: `os`, `arch`, `user`, `home`, `shell`, `op`, `tools` and `probed_at`; a probe overwrites it |
| `tools` | the tools recorded by `op tool add`: `name`, `path`, `version`, `adapter`, `args` (optional), `configs` (named configurations), `default` (configuration name), `dir` (optional, the folder the page's New session form starts in, set by `op tool add --dir`), `added_at`; safe to edit by hand; an older op refuses the new fields |
| `secrets` | the bindings set by `op container set`: `name`, `deliver` (`fd` or `env`) and `env` (the variable, for `env`); never a value |

`origin` is `host` for a `--mount` given to `container add` (an entry with no
`origin` counts as `host`). Any other
`origin` value makes `hosts.json` invalid: exit 1, naming `hosts.json`.

Docker has no verb that changes a container's mounts. A container's mounts
change only when it is made again: `op container rm <name>` (the volume stays), then
`op container add` with the new `--mount` flags changes them.

### Reaching a container host

A host joined to the tailnet is reached as a node: it believes the role this node's op stamps, and no controller key is pinned. A container's node runs fail-closed: `op container shell <host> -- op ...` is a `worker` of unknown node there, not the owner, and `op start` from it exits 13. Op's own doors to the container present the container's host key (`container.host_key` in `hosts.json`) and are the operator; `OP_TOKEN=<key>` at a container console does the same. A worker that names its session without its token is a worker of unknown node. Join it (`op node join` there) to be reached as a node. Containers and VMs run op and join the tailnet as nodes; a host with no tailnet is not reached for `op stop`, `op container down` verbs that need a role. A node it cannot reach cannot be stopped from here: stop the old node on the host by hand (`op container shell <host> -- kill <pid>`, below), then recreate it with a current image: `op container rm <host>`, `op container add container <host> --image <ref>`.

#### Stopping a node with no tailnet door

No login reaches a host that has not joined, so `op container shell <host> -- op node down` exits 13: the container's node rates that caller a worker, and `node down` is not a worker's verb. Send the node SIGTERM instead, which takes
the same shutdown: `op container shell <host> -- kill <pid>`, with the pid from the host's `~/.op/node/node.json`. Its sessions
exit with `reason=node_down`. On a Windows host run `Stop-Process -Id <pid>`; the next start marks that node's sessions dead.
## `op help`

`op help` lists the verbs available to the current caller, `op help <verb>` prints one verb's usage, `op help --all` prints every visible verb (for offline, operator and root chief callers; workers and leads exit 13), and `op help exit-codes` prints the exit-code table (see Grammar and Exit codes). When no local node is running, `op help` probes the local socket without starting a daemon and shows only bootstrap verbs (`chief`, `help`, `node`, `setup`, `version`, and `op help node` shows only `up`, `join`, `repair`, `show`); `op help <verb>` still prints any valid verb. When a worker or topic lead asks for a disallowed verb, `op help` exits 13 with the role refusal.

## `op mcp`

`op mcp add|ls|rm` manage the MCP registry in the chief's `mcp.json` (mode 0600); `call` runs one tool of a registered MCP and writes its audit line to `mcp-record.jsonl`, not `mcp.json`. Each entry names the node that runs it (`--node`); with none, the chief runs it. A node that takes its configuration from a chief keeps no registry of its own: its `config.pull` carries the chief's entries that name it, and it starts and stops them as they change. The node starts stdio servers as child processes and connects to HTTP servers using Streamable HTTP. The registry holds the command for a stdio server or the URL and optional secret binding for an HTTP server. A binding holds the secret name and optional header name.

```
op mcp add <name> [--node <node>] [--] <command> [<arg>...] [--json]
op mcp add <name> [--node <node>] --url <url> [--secret <name>[=header:<H>]] [--json]
op mcp ls [--json]
op mcp rm <name> [--json]
op mcp call <mcp> <tool> [<arguments>] [--json]
op mcp use <mcp> [<tool> [<arguments>]] [--json]
op mcp bridge <name>
```

`<name>` follows the session name rule: `a-z`, `0-9` and `-`, up to 41 characters. `<command>` is the program and its arguments, run as typed with the node's environment. Put `--` before it when an argument starts with a dash. `ls` and `ps` show it, so put no secret in an argument.

`--url` takes an HTTPS endpoint or a loopback HTTP endpoint, without userinfo or control characters. Give either a command or a URL. `--secret` requires `--url`. With `--secret <name>`, the node sends the value as a Bearer token in the `Authorization` header. With `--secret <name>=header:<H>`, the node sends the value in the named header. Omit `--secret` for a public endpoint. The node reads the value from the secret store for each request. The value stays out of the registry, logs, call records and worker environments. HTTP requests never follow redirects.

`add` registers the MCP, starts it and prints its name and state. The state is `down` until the MCP has answered `initialize` and `tools/list`, then `ready`. A name that exists exits 4 with the hint `remove it first: op mcp rm <name>`. Invalid arguments exit 2. A missing secret exits 3 with the hint `run: op secret add <name>`.

`call <mcp> <tool> [<arguments>] [--json]` calls one tool of a registered MCP directly, with no project and no grant, on the node that runs the MCP. `<arguments>` is one JSON object; anything else exits 2. It prints the `text` of each text item of the result, one per line; `--json` prints `{"node": "local", "mcp", "tool", "result"}` with the `tools/call` result as sent. A result with `isError: true` prints its text and exits 1. An unknown MCP exits 3. A node that takes its configuration from a chief refuses the call and names the chief. The root chief session runs it with no owner ask; a worker or topic lead is refused (13); over the tailnet it is `forbidden`; its audit line goes to `mcp-record.jsonl`, not `mcp.json`.

`ls` prints one line per MCP. A stdio entry starts with `name  state  command`. An HTTP entry starts with `name  state  url` and appends `secret <secret>[=header:<H>]` when bound. Both show the tool count when `ready` and the reason when `down`. `--json` lists each entry with `name`, `state` and either `command` or `url`. An HTTP entry includes `secret` and `secret_header` when set. `tools` holds the tool objects published by the MCP when ready. `error` gives the reason when down.

When the node has a tailnet, `ls` adds one line, `listener  <state>  <name>:7181  <n> connections`, with the reason and a hint in brackets when the state is `refused`; `--json` carries it as `listener`: `{"state": "off|pending|listening|refused", "name", "port", "conns", "error", "hint"}`. The line is absent while the state is `off`; a node with no MCP in its registry binds nothing, so it reads `off` (with a hint in `--json`) until `mcp add`. The listener is where the node of a legacy project container (a project with a `host` or `mode`) reaches this node's MCPs (docs/SECURITY-MODEL.md). A worker container does not use it.

`bridge <name>` is a stdio MCP server for one MCP the project is granted: JSON-RPC 2.0, one message per line. A project's agent runs it as its MCP server; a person has no use for it. It answers `initialize` itself, with the `tools` capability, and forwards `tools/list` and `tools/call` to this node's `mcp.via.tools` and `mcp.via.call`, which answer by where the session runs: a host node serves its own session (below); a worker container's node forwards to the node that made the container, with no credential; a legacy project container's node sends them to the listener with the project's credential. The bridge never sees that credential: the node holds it in memory, and it is never in a file, an argument, an environment variable, a log, an error or the record. Tool names are exactly as the MCP publishes them. A refusal, an unreachable node and a call the record cannot hold come back as a `tools/call` result with `isError: true` and the message as text; `tools/list` returns a JSON-RPC error. A line that is not JSON gets a JSON-RPC error, code -32700, and the bridge reads on. The bridge ends at end of input. It exits 2 for a bad name.

`use <mcp> [<tool> [<arguments>]] [--json]` is the CLI path to the same grants for an agent that takes no MCP servers (`pi`, `agy`) or a person in a project session. It sends `mcp.via.tools` or `mcp.via.call`, as the bridge does, so the node checks the project grant, the tool allowlist and the context the same way. With no tool it prints the name of each granted tool of `<mcp>`, one per line; `--json` prints `{"node": "local", "mcp", "tools"}` with the tool objects as published. With a tool it prints and exits as `call`, `--json` included. `<arguments>` is one JSON object; anything else exits 2. A tool outside the grant, or a session with no grant, is refused with the node's message. A worker may run it; `call` stays the chief's.

A legacy project container's node reaches the listener with a timeout of 10 s to connect, 30 s for a list and 5 min for a call. `OP_MCP_TIMEOUT` (a Go duration) on the node sets all three; the node reads it once at start. An answer that fails reads `cannot reach node1 (<name>:7181) within <time>: <cause>`. A call that gets no answer in time after it was written reads `node1 did not answer within <time>; the tool may have run`. A call is never sent twice: when the connection ends after the call was written, the message says `call was not retried`. The node caches no tool list and no grant.

For a session launched through `project.start` on a host, the local node serves the bridge directly from the grants for the project in its token-verified session record. On a node that takes its configuration from a chief, the node takes the project from that record and relays each list and call to the chief (`mcp.relay.tools`, `mcp.relay.call`); the chief checks that the project reaches that node, checks the grant, records the outcome and runs the tool where the MCP runs (`mcp.run` on its node). The start reads the names of the granted MCPs from the `mcp_grants` of its `config.pull`. This route needs no held MCP credential or tailnet listener. `op start <node> <tool> --project <p>` run by the chief or owner on a host-mode node gets the same grants and prints the same line: the start carries `mcp_project`, and the node records it in `meta.json`.

For a session in a worker container, the container's node holds only the name of the node that made it (its maker) and forwards each list and call there over the tailnet. The maker finds the container's row by the caller's tailnet device id, takes the project from the row, and then does as for its own session: it checks its own grants, or relays to its chief when it takes its configuration from one. This route needs no credential or tailnet listener either.

Node methods of the path, served on every node, memory only; over the tailnet only `mcp.via.*` are served, and only to a worker container this node made and marked `mcp_grants`: `mcp.hold` `{"node1": {"name", "addr", "port"}, "credential"}` answers `{"held"}` (the credential is required, and a hold replaces the endpoint and the credential together; a hold without one is refused `bad_params`; a new hold closes the open connections), or `{"host"}` alone in a worker container, the node to forward to, with no credential (`bad_params` when `node1` or `credential` is also present, even empty, or when `host` is not a valid node name); `mcp.state` `{"probe"?}` answers `{"held", "node1", "valid": "yes|no|unknown"}`, where a probe asks node1 for a list and `no` means node1 does not know the credential; `mcp.via.tools` `{"mcp"?}` and `mcp.via.call` `{"mcp", "tool", "arguments"?}` answer with the project's tools and the MCP's `tools/call` result. `mcp.hold` is for the chief or owner and `mcp.state` also for a lead; both are refused to a worker and over the tailnet. `mcp.via.*` are open to a worker, because the credential or the host is the node's own.

A session that ends or fails to start goes `down` and reconnects after a delay of 1 s, doubling to 30 s. The delay resets after the session stays `ready` for 30 s.

`--node <node>` names the peer that runs the MCP; the chief keeps the entry, the grants and the record, and checks every list and call. A remote `add` returns at once with state `down` and error `starting on <node>`, and nudges its peers; `ls` on the chief shows the node's own state of the entry, or `down` with `node <node>: <cause>` when the node does not answer, and appends `  node <node>` to the line (`node` in `--json`, with `context_schema` when the MCP declared one). A remote `rm` returns once the chief's registry and grants are written; the node stops the MCP at its next pull. `--node` with `--secret` exits 2: a secret-bound HTTP MCP runs on the chief, so its secret stays there. On a node that takes its configuration from a chief, `add`, `rm`, `call`, `op project grant add|rm|ls` and `op project rotate` exit 1 with `this node takes its configuration from the chief node <chief>; edit it on <chief>`, hint `run it on <chief>`, and change nothing; `ls` lists the entries it runs for the chief.

Moving a node's old registry to the chief: a node's first pull from its chief moves its own `mcp.json` and `mcp-grants.json` to `*.pre-chiefpin` (`op node sync` reports them as migrated), and the MCPs they listed stop. On the chief, add each entry again with `--node <that node>`, then each grant: `op mcp add <name> --node <node> -- <command>`, `op project grant add <project> <name> [--tool ...] [--context ...]`. An MCP that keeps a login cache on its node (such as `npx -y mcp-remote <url>`) keeps it, because it runs on that node as before.

`rm` removes the entry and waits for its session to stop. For an HTTP session with an ID, the node attempts a `DELETE` carrying that ID. An unknown name exits 3 with message `mcp "<name>": the name is unknown` and hint `run: op mcp ls`.

A worker exits 13 on `op mcp add`, `ls`, `rm` and `call` and nothing changes; `use` and `bridge` are open to it. A chief's `add` waits for the owner's Allow (see `op owner approve`); its `rm` and `ls` work at any time. Over the tailnet `add` and `rm` are refused `forbidden`, and `ls` is served only to a caller stamped `operator` or `chief`.

## `op node`

One node runs on each machine. It is one `op` process, not tied to the
terminal that started it, and it serves the protocol (`docs/PROTOCOL.md`) on
a Unix socket, `~/.op/node/op.sock` (mode 0600 in a 0700 folder). A node
that has not joined the tailnet opens no TCP or UDP socket. A service manager starts it (`scripts/node-setup.sh`); a command that finds no node exits 1 and names the service command. Only `op node up`, `op node repair` and `op node pipe` start one by hand.

| Sub-verb | Does |
|---|---|
| `op node up` | start the node and return; the node keeps running when the terminal closes |
| `op node up --foreground` | run the node in this process until it is stopped |
| `op node up --foreground --service` | as above, for a node run by a service manager: an upgrade or restart ends it with exit 75 |
| `op node up --notify` | make this node the notifier (see `op notify`) |
| `op node up --page` | make this node serve the page (see `op page`) |
| `op node up --foreground --end-with-session <grace> [--end-launch-window <dur>]` | run the node until a session has started and none has been live for `<grace>`, then end it as `op node down` does and exit 0; also exit 0 when no session starts within the window (default 2m). Both durations are Go durations or bare numbers of seconds, at least 1s, else exit 2; both flags need `--foreground`, and the window needs `--end-with-session`. A node started without the flag never ends for lack of a session. This is the stop of the node inside a project container, not a user door |
| `op node up --page --tls` | also turn on the page's tailnet HTTPS: sets `"tls": "tailnet"` in `page.json`; a tailnet that cannot serve it is named in the output and the http page keeps answering |
| `op node up --page --page-listen <addr>` | also serve the page on `<addr>` (repeatable) |
| `op node up --page --tailnet-signin <off\|require> [--tailnet-signin-device <name>]...` | set the page's tailnet sign-in mode and the devices it admits, kept in `page.json` (see `op page`) |
| `op node add <name> [--json]` | register a machine that is online on the tailnet as a node host; the same command as `op container add node <name>` (see `### add node`) |
| `op node rm <name> [--json]` | forget a node host, as `op container rm <name>` does for one; the machine and its tailnet device are untouched; `--destroy` and `--yes` are not flags here |
| `op node set <name\|local> --isolation <host\|container\|vm> [--offers container=<engine>,vm=<engine>\|none] [--json]` | on the chief, record a node's minimum isolation, and the engine it runs each level on (in its row of `hosts.json`; the nodes learn it through `config.pull`); lowering the minimum asks the owner's Allow; operator or chief |
| `op node set max-workers <1..64\|off> [--host <node>] [--json]` | set a node's worker slot limit: running container and VM workers; host sessions take no slot. Operator or chief. |
| `op node set work-dir <path> [--host <node>] [--json]` | set where a host node keeps Git checkouts (`workers.json` `workdir`). Operator or chief. |
| `op node set mem-log <on\|off> [--json]` | turn this node's memory log on or off. Operator or chief. |
| `op node set <name> [--secret <secret>[=env:<VAR>]]... [--no-secret <secret>]... [--tailnet-name <name>] [--json]` | bind or drop secrets for launches on a node host, or record its tailnet name, as `op container set <name>` does |
| `op node show <name> [--json]` | show a node host, as `op container show <name>` does |
| `op node sweep [--dry-run] [--older-than <duration>] [--host <node>] [--json]` | remove unused op containers (no volumes or images). Omit `--host` or use `--host local` for the local node (operator or chief). Peer sweeps require chief authority recognized by the receiving node. |
| `op node jobs ls [--host <node>] [--json]` | list scheduled jobs with interval, last run, last result and next run. Omit `--host` or use `--host local` for the local node (operator, chief or lead). Peer listings require chief or lead authority recognized by the receiving node. |
| `op node jobs run <name> [--json]` | run a job now and wait for it; operator or chief; a failed run exits 1, an unknown name exits 3 |
| `op node show [--host <node>] [--json]` | show this node's isolation record (minimum and engines), worker limit, memory log and work dir from disk, plus the chief when a copy is held. With `--host <node>`, show that peer's worker mode (`node.stats`). |
| `op node down` | stop the node and end its sessions |
| `op node join [--key-stdin] [--name <name>] [--control-url <url>] [--loop <dir> [--tag <tag>]]` | join this machine's node to the tailnet with a login link, or with a key on stdin; `op setup` joins with a key it mints instead, and this is the way for a machine with no OAuth client |
| `op node leave [--json]` | take this machine's node off the tailnet and remove its tailnet state, so a join starts clean; a chief waits for the owner's Allow |
| `op node repair [--live] [--json]` | repair a hung, wedged or half-upgraded node without asking it anything, then print what was fixed, what could not be fixed and what is still down |
| `op node restart [--live] [--force] [--json]` | restart the node of this machine on its own `op`; sessions end `exited (restart)` |
| `op node top [--json]` | show the peers, connections, bytes and sessions of this machine's node. JSON includes `mem` with `heap_bytes`, `sys_bytes` and `alloc_bytes_total` of the node process. JSON includes `slots` when the limit is on and the count succeeds. A joined follower node adds `chief` with `node`, `state` (`waiting` or `synced`), `rev`, `synced_at` and `error`. A staged build adds `upgrade` with `version`, `state` (`waiting` or `swapping`), `busy` (the sessions it waits for) and `error`. The text line is `upgrade: <version> waiting for <n> busy sessions`. |
| `op node pipe [--attach]` | forward protocol frames between stdin and stdout and the node; on a terminal it prints a one-line hint on stderr |

`up` prints `node started, pid 4242, socket <path>`, or `node already running,
pid 4242, socket <path>` when a node runs, and exits 0 both ways. Two `up`
calls at once leave one node. `--json` gives `{"started": true, "pid": 4242,
"socket": "<path>", "op_version": "<version>"}`; `started` is false when a
node already ran. The node keeps the environment of the `op` that started it
and logs to `~/.op/node/err.log`. After a new build, run `op node down` and
`op node up` to run the new version.

**Chief-only config.** Every joined non-chief, non-container, non-worker node finds the one peer that answers as chief and takes its global tools and configurations (the chief's `local` row of `hosts.json`), host secret bindings, projects and the secrets those bind from that chief node, holding them in memory only: it writes none of them to disk. Any leftover local config on disk (`templates/*.json`, `projects.json`, `software.json`, `hosts.json` local tools/secrets, and non-own entries in `secrets.json`) is backed up once to `*.pre-chiefpin` (preserving `hosts.json` container/node rows, `page-key`, `page-session-key`, and `*.Containerfile`/`*.build` files) and dropped after the pull. `workers.json` `workdir` stays per node and is never inherited from the chief, the node's `isolation` record (minimum and engines, from its row in the chief's `hosts.json`) comes from the bundle (a pinned node with no row has no record and starts no container or worker). The chief's releases (see `op release`) reach the node through Protocol Zero, not the pull. When the build for this node's platform has another version than this op, the node fetches it and, as job `upgrade` finds no session in a turn, replaces its op through the swap above (see Releases) (a rolled-back version is not tried again until another release). The node polls the chief every 10 minutes with the last revision, as job `sync` (`op node jobs run sync` pulls now), and pulls once when it starts, once when it joins a network, and when a peer nudges it (`op node sync`; every config change on the chief sends one); a chief that does not answer is tried again at the next of those, and the error shows in `op node jobs ls`. Until the first copy since the node started, a tagged follower's `start`, `resume` and project launches fail with `this node waits for a chief node: <why>` (exit 1, hint `run: op node top`); the same answer, with `installing op <version>`, holds while the first pull since start has found a build for this platform and its swap has not started (a node that was down during a release installs it before it takes work; a failed fetch opens the gate and its error stays on job `sync`); after it, a lost chief only sets `error` in `op node top` and the node keeps working from memory. A tool path is the chief's path when it is executable on this node, else the one on this node's PATH; a tool found on neither is dropped with a warning in the log. Each sync round re-resolves the chief's tool list against this node's PATH, without a restart, so a tool installed after the node started appears in `op tool ls` within one sync interval (10 minutes, or immediately via `op node sync` or `op node jobs run sync`) and is reported in the chief's `op node ls`. A write to pulled configuration on the pinned node (`op tool add|rm local`, `op tool config`, `op project create|set|rm`, `op secret add|rm`) exits 1 with `this node takes its configuration from the chief node <node>; edit it on <node>`; edit it on the chief and its nudge reaches every pinned node within seconds. `page-key` and `page-session-key` secrets stay on the node. A call that the pinned chief node stamps `chief` or `operator` is served as the owner's; that includes edits of projects (`op project` from the chief), which change only the node's in-memory copy, print `<host>: applied to <node>'s copy until it restarts; record it on the chief to keep it`, and are lost at a restart unless recorded on the chief.

`~/.op/workers.json` keeps `workdir` (the older `mode`, `offers` and `template` keys are ignored). `workdir` stays per node (legacy history keys in an existing file are ignored). The worker checkout takes its Git identity from the source folder's `user.name` and `user.email`; a node holds no identity setting. To give a project's workers one wherever they run, bind it as secrets, one environment variable per binding: `op secret add` `git-name`, `git-email`, `git-author-name` and `git-author-email`, then `op project set <p> --secret git-name=env:GIT_COMMITTER_NAME`, `--secret git-email=env:GIT_COMMITTER_EMAIL`, `--secret git-author-name=env:GIT_AUTHOR_NAME` and `--secret git-author-email=env:GIT_AUTHOR_EMAIL`. Peer starts use the target node’s defaults. The effective worker mode is the stronger of the node's setting (the file, else `container`, or `host` when `OP_CONTAINER=1`) and the matching project’s setting, ranked `host` < `container` < `vm`: a project can raise the node's mode, never weaken it. A node with no isolation record starts no container or worker (exit 5) until its row is set on the chief. In `container` and `vm` modes, `op start local <tool> --dir <dir>` creates the worker's container. VM mode requires a driver that offers `vm` (`driver:tart` on macOS). Without one, the command exits 5, and `op project launch` exits 1. A peer `op start` follows the stronger of the target peer's worker mode (`node.stats {}`) and the project's setting: a matched project runs a Git-backed container launch with the project's bindings and join key, and an unmatched start sends no host-bound secrets and runs in a `default-<node>-<n>` (or `default-<n>` when unjoined) worker with an empty `/work`. The chief starts on the host; on a host node, so does a terminal tool the chief starts (a chief shell: `op whoami` in it prints `role: chief`, and `op logs <shell> --event authz.chief_shell` shows each request it makes). On a contained node, every terminal tool starts in a container. `op node up` with a file that holds any other value, an unknown key or invalid JSON exits 2, names `workers.json` and the value, and starts no node. A node that auto-started with a bad file fails the first worker start with exit 1.

`op node sweep` targets the local node when `--host` is omitted or set to `local`. For `--host <node>` on the tailnet, the receiving node must recognize chief authority under the [peer-stamp rule](SECURITY-MODEL.md#identity). A chief session on the chief node can sweep a peer. A peer refuses a sweep from a chief session on a pinned node (exit 13). The target node removes what its op made and no longer uses, in every `driver:*` engine the node offers or a host row names, one after the other: exited containers older than `--older-than` (default 24h, a Go duration of zero or more). It sweeps no volumes or images: a driver lists none. It acts only on what carries the op label and the target node's id (`com.barelyworkingcode.op.node-id`; an image carries `com.barelyworkingcode.op.built-by` instead, because an engine copies image labels into containers), plus legacy `op-*` volumes carrying `com.barelyworkingcode.op=1` with no `node-id`; any other container, volume or image with no op label, another node's id or none is listed as `kept` with a reason (`not_op`, `other_node`, `no_node`) and never removed. A container a `hosts.json` row names, a volume a row names (`op container up` needs it), a running container and a resource younger than the limit are kept too; the sweep retires no worker row on a `driver:*` engine: such a row stays as `host_row`, and a dry run keeps the others as `host_row` too. `--dry-run` lists what it would remove and removes nothing; `--json` prints the document of `node.sweep` (docs/PROTOCOL.md). Text lines are `removed container <name>` (`would remove ...` with `--dry-run`), `kept <kind> <name>: <reason>` and `swept <n> containers, <n> volumes, <n> images`; exit 0 also when nothing is found. A bad `--older-than` exits 2; when no engine answers it exits 5 (an engine that does not answer while another does is a `not swept: <engine>` line); a node that offers only `host` exits 1. The job also reaps dead ephemeral project launches first, on every run, dry or not. The node runs the same sweep as job `sweep` once after `op node up` and every 24 hours (its age limit is `OP_SWEEP_OLDER_THAN` on the node when that is a duration of zero or more, else 24h; see `op node jobs`); the first automatic run, while `~/.op/sweep.json` does not exist, only lists (dry), and each run that reached an engine writes that file (`last_run`, `dry_run`, `removed`, `kept`). A worker exits 13.

`op node jobs ls` lists the local node's scheduled jobs when `--host` is omitted or set to `local`. For `--host <node>` on the tailnet, the receiving node must recognize chief or lead authority under the [peer-stamp rule](SECURITY-MODEL.md#identity). It prints one line each: `<name>  every <every>  last <last_run|never> <ok|error|->  next <next_run>`, with `  error: <last_error>` under a failed one; `--json` prints `{"jobs":[...]}` of `node.jobs`. `op node jobs run <name>` runs the job now, after any run in progress, and waits: exit 0 and `<name> ran: ok, next <next_run>`; a failed run exits 1 with `job <name> failed: <error>` and shows in `ls`; an unknown name exits 3. Any run, timed or requested, sets the next run one interval after its start; a job never overlaps itself.

op never reads an engine setting: the node's minimum isolation and offers are in `~/.op/workers.json`.

`op node set <name|local> --isolation <host|container|vm> [--offers container=<engine>,vm=<engine>|none] [--json]` is run on the chief. It writes the node's `isolation` field in its row of `hosts.json` (`local` is the chief's own row), for example `{"minimum":"vm","offers":{"vm":"driver:tart"}}`, and prints `isolation: vm` and `offers: vm=driver:tart`; JSON is `{"host":"<name>","isolation":{"minimum":"vm","offers":{"vm":"driver:tart"}}}`. `op node show <name> --json` shows the same `isolation`. A node learns its row through `config.pull` (every 10 minutes and on the chief's nudge), so a change applies at the node's next pull; it stops no running session. With `--isolation` alone the offers stay; with `--offers` alone the minimum stays. The set is checked, and a refusal exits 2 and writes nothing: each engine is a `driver:<name>` (`docker` is refused with `engine "docker" was removed from op; use driver:docker`), its isolation matches its level (`vm=driver:docker` is refused), and a minimum above `host` needs its engine in the offers. For `driver:<name>`, `op node set` validates that `~/.op/drivers/<name>` exists on the chief as a regular non-symlink file of at most 256 KiB; `config.pull` reads it fresh on every pull and delivers it to the node (which checks the driver's `info` isolation level match before starting workers). The reference Tart driver (`drivers/tart`) and golden image helper (`drivers/tart-setup.sh`) read optional environment variables: `OP_STATE_DIR` (state directory override for driver cache/metadata, default `~/.op`), `OP_TART_BASE_IMAGE` (local golden VM name, default `op-macos-base`), `OP_TART_BASE_OCI` (OCI base image for setup, default `ghcr.io/cirruslabs/macos-golden-gate-xcode:latest`), `OP_TART_CPUS` (golden VM vCPUs, default `4`), `OP_TART_MEMORY_MB` (golden VM RAM in MiB, default `12288`), and `OP_BIN` (path to `op-darwin-arm64` for setup). In Tart VMs, `drivers/tart-setup.sh` maps `/mirror` to `/Volumes/My Shared Files/mirror` and `/work` to `Users/<user>/op-work` via `/etc/synthetic.conf` (preserving existing entries), and `drivers/tart up` shares mounts with `--dir` (linking `~/op-work` to `/Volumes/My Shared Files/work` when a `/work` mount is supplied by `op project launch`, or keeping it a writable directory for `op start`). A new Tart VM never gets less memory than its golden image (a smaller `memory` request, such as the `2g` default, keeps the golden size; a larger one raises it), and when `tart clone` or `tart set` fails, `drivers/tart up` ends with tart's own error and deletes the new VM; when the guest op node fails to start, it ends with the guest's error. During `op node sweep`, rowed warm `driver:*` VMs are preserved (never retired by idle sweep) while stopped rowless orphans are reclaimed. Lowering the minimum (`vm` → `container` → `host`) asks for the owner's Allow through `owner.allow`. A node with no record, or a level with no engine, starts no container or worker: exit 5, `this node has no isolation record` or `this node does not offer <level> isolation`, nothing made. A guest (`OP_CONTAINER=1`) runs on its own host and never nests.

`op node show` prints `isolation: <minimum>` and `offers: container=driver:docker, vm=driver:tart` (`none` when empty), then `max-workers`, `mem-log` and `work-dir` (plus `chief: <node>` when pinned), and `isolation: no record` for a node with none; its JSON is `{"isolation":{"minimum":"container","offers":{"container":"driver:docker"}},"max_workers":0,"mem_log":false,"work_dir":"/home/u/op"}` (`"isolation":null` with no record), plus `"chief":{"node":"<node>"}` when pinned. With `--host <node>`, `op node show --host <node> [--json]` calls `node.stats {}` on the peer and prints `workers: <mode>` and JSON `{"node":"<node>","workers":"<mode>"}` (an older peer that omits `workers` prints `host`). An unknown key or invalid value in `workers.json` exits 1 and names the file. The minimum binds every container start: a launch or start runs at the stronger of what it asks and the minimum, on the engine the record names for that level.

`op node set max-workers 3 [--host <node>] [--json]` sets the limit on the selected node and prints `max-workers: 3 (was off)`. JSON gives `{"max_workers":3,"previous":0}` with zero for off. Values outside 1 to 64 and `off` exit 2. The setting is per node and lives in `~/.op/node/limits.json` (mode 0600). Setting `off` removes the file. The local `op node show` prints `max-workers: off` or the configured limit. Its JSON gives `max_workers` as an integer, with zero for off. If the file is invalid, fix or delete it.

`op node set work-dir ~/src [--host <node>] [--json]` sets the node's work dir and prints `work-dir: /home/u/src (was /home/u/op)`. JSON gives `{"work_dir":"/home/u/src","previous":"/home/u/op"}`. The value is an absolute path, `~` or `~/folder`, stored as typed in `workers.json` `workdir` with every other key kept; `~` expands against the selected node's home. Any other value exits 2 and writes nothing. `work-dir` shadows a node host of that name, as `max-workers` does. The local `op node show` prints `work-dir: <resolved>` and JSON `work_dir`; a bad `workers.json` exits 1.

`op node set mem-log on|off [--json]` sets the local node's memory log and prints `mem-log: on (was off)`; JSON gives `{"mem_log":true,"previous":false}`. `--host`, `--secret`, `--no-secret`, `--tailnet-name` and any other value exit 2. It is off by default, and the setting lives in `~/.op/node/memlog.json`. While on, the `memlog` job appends one JSON line a minute (and one at node start) to `~/.op/node/mem.jsonl` (mode 0600, fsynced): `t`, `pid`, `version`, `rss_kb`, `swap_kb`, `kids`, `kids_rss_kb`, `heap_alloc_kb`, `go_sys_kb`, `goroutines`, `mem_avail_kb`, `swap_free_kb`. The `/proc` fields are omitted where `/proc` is missing. Lines under 12 hours old are all kept, older ones keep one per UTC 10-minute bucket, lines over 30 days are dropped, and the file stays within 20 MiB. Turning it off keeps the log. `op node show` prints `mem-log: on|off` and JSON `mem_log`.

Each running worker container or VM uses one slot shared by its sessions. Host sessions take no slot, and neither does a worker row on a retired engine (`docker`, `cloudhv` or no `runtime`). The root chief, topic leads, project containers and services are excluded. The target node reads the limit at each new start. Lowering it leaves running sessions in place. Reusing a running topic container and running `op resume` can proceed at the limit. Restarting a stopped topic container to start a new session requires a free slot.

`op node set`, `op node show` and `op node rm` with a host name act on a node host's row in `hosts.json` and give the output and exit codes of `op container set`, `op container show` and `op container rm`. A name not in `hosts.json` exits 3 (for `op node rm`, the hint is `run: op node ls; a tailnet device with no host entry goes with: op container rm <name> --destroy`). A row whose kind is not `node` (or `local` with `--isolation`) exits 2, `host "<name>" is a <kind> host, not a node`, hint `run: op container <verb> <name>`, and changes nothing. The `max-workers`, `work-dir` and `mem-log` settings require a value and reject `--secret`, `--no-secret` and `--tailnet-name` with exit 2. To edit a host with one of those names, use `op container set <name> ...`. A second value after a host name, or `--host` with a host name, exits 2. `--isolation` and `--offers` also take `local`.

With `--notify`, `up` checks `~/.op/notify.json`, writes the default `{"kind": "pushover", "quiet": "5m"}` when the file is absent, starts the node when none runs and asks it to be the notifier. It then prints `notifier: log, following: local` (the kind, then the nodes it follows) and, on stderr, `warning: b is also a notifier; you may be told twice` for each other node that is one. The notifier follows `local` and then each online `op-` peer of a node that has joined the tailnet, named as the peer's `hello` names it; `op node up --notify` returns once it has set the cursor of each. A peer that refuses the notifier's `events` with `forbidden` is logged once at `warn` and is not followed. `up` without the flag does the same when `notify.json` exists, so the node keeps the role after `op node down` and `op node up`. `--json` adds `"notify"`, the `notify.start` result: `{"kind": "log", "quiet_ms": 300000, "nodes": ["local"], "also_notifying": []}`. A `notify.json` with an unknown key or a bad `quiet` exits 2, names the key and gives the hint `fix ~/.op/notify.json`. With the pushover kind and a secret missing, `up --notify` exits 1 with the hint `run: op secret add pushover-token` (or `pushover-user`), and writes nothing. `up --foreground --notify` writes the file and runs the node, which then is the notifier. A node that starts with `notify.json` present begins following at once, so a session that needs you right after the start is notified.

With `--page`, `up` checks `~/.op/page.json`, writes `{"port": 7181}` when the file is absent in your own `~/.op` (in another state folder it writes a free loopback port, and adds one to a file that has no `port`, keeping its other keys) and keeps a file that has a port, starts the node when none runs and asks it to serve the page. It returns once the listener is bound and prints `page: http://127.0.0.1:7181` (the `base` of `page.json`, else the loopback address and `port`); it never prints the key. With `"tls":"tailnet"` it also prints one `page tls: https://<name>` line per HTTPS address and `add to /etc/hosts: 127.0.0.1 <name>` for the loopback one (it never edits `/etc/hosts`), or `page tls refused: <reason>; <hint>`; `--json` adds `"tls"` to `"page"`. `up` without the flag does the same when `page.json` exists, so the node keeps the role after `op node down` and `op node up`. `--notify` and `--page` together give both roles in `hello`. `--json` adds `"page"`, the `page.start` result: `{"addr": "127.0.0.1:7181", "base": "http://127.0.0.1:7181", "urls": ["http://127.0.0.1:7181"]}`; `urls` lists each address served, loopback first. A `page.json` with an unknown key, a bad `port` or a bad `base` exits 2, names the key and gives the hint `fix ~/.op/page.json`. A port in use exits 1 with the hint `free the port, or set another in ~/.op/page.json`. `up --foreground --page` writes the file and runs the node, which then serves the page.

`--page-listen <host:port>` (repeatable) serves the page on the address and, once it binds, adds it to `listen` in `page.json`, keeping the file's other keys (the node writes the file after the bind; a failing address is never saved). The page is served there behind the same key check as loopback. `up` then prints one `page:` line for each address, loopback first, and `--json` adds `"urls"` to `"page"`. The addresses come back after `op node down` and `op node up`. Without `--page` and without a `page.json` it exits 2 with the hint `run: op node up --page`. An address that cannot be bound exits 1 and the error names its source, `--page-listen <addr>: <bind error>` or `page.json listen[N] <addr>: <bind error>`, several joined; one failing address never stops the others; the loopback page, and any address that did bind, keep answering. `op page link` with no stored `base` prints `http://<first listen address that bound>/?key=…`, else the loopback address. A `0.0.0.0` listen address is not a usable link: set `--base` (`op page link --base http://<host>:7181`). An address is checked before anything is written: a bad one, one with no host, or one whose host is loopback (`localhost`, `127.0.0.0/8`, `::1`) with the page's own `port` exits 2 with the hint to drop `--page-listen`, since the page already answers there; `0.0.0.0:<port>` is allowed. In `page.json` the check is on the form only: a `listen` entry that repeats the loopback port fails at the bind, as `page.json listen[N] <addr>: repeats the page's own loopback port; remove it from listen`; the other addresses still bind and the node exits 1.

`top` is a status screen for the node of this machine. It shows the node's name, how long it has run and the bytes it has
read and written; the peers on the tailnet with their state; the open connections with their carrier (`pipe` or
`tailnet`), the peer's device, the session the caller names, the bytes in and out and the age; and the count of
sessions in each state; `--json` also has `workers`, `host`, `container` or `vm`, the resolved worker mode (`host` when an older node does not say). On a terminal it clears the screen and redraws every 2 seconds until you press `q` or ctrl-C;
the terminal is restored and the node keeps running. A node that stops while the screen is open shows `no node is running`
under the last numbers; the screen keeps redrawing and never restarts it. When stdout or stdin is not a terminal it prints one snapshot and
exits 0. `--json` always prints one snapshot:

```json
{"name": "box1", "started_at": "…", "bytes_in": 18342, "bytes_out": 90211,
 "peers": [{"name": "testbox", "device": "op-testbox", "state": "online", …}],
 "connections": [{"carrier": "tailnet", "device": "op-testbox", "session": "", "since": "…", "bytes_in": 812, "bytes_out": 4410}],
 "sessions": {"idle": 2, "working": 1}, "workers": "host"}
```

`peers` has the rows of `mesh.peers` filtered by the same one-hour rule as `op node ls`
and is `[]` on a node that has not joined. `sessions` maps each state to its
count, and is `{}` with no session. The byte counts begin when the node starts and are kept in memory only. `top`
asks the node for `node.stats`, `mesh.peers` and `ps`; a worker's `op node top` exits 13.
When the limit is on and the count succeeds, JSON includes `"slots":{"limit":3,"used":2,"held":0}`.
If the count fails because the host registry is unreadable, `op node top --json` still succeeds and omits `slots`.

`up --foreground` prints `node running, pid 4242, socket <path>` when it is
ready, a timestamped status line on start, on each build/chief/upgrade/sync
change and every 10 minutes (`<RFC3339-UTC> build <running> running; latest
known <latest|none>; <chief>; upgrade: <upgrade>; sessions: <n>; sync:
<none|ok|error>`), and `node stopped` when it ends, and exits 0. With a node
running it prints `node already running, pid 4242` and exits 0. It takes no
`--json`.

A node that starts reads `~/.op/sessions/` before it prints its ready line, so
no command is answered until it has finished. For each session folder it:

1. removes the temp files (`.<file>.tmp-*`) that a crash left in the folder,
   its `inbox/` and `sent/`, and in `~/.op/sessions/`;
2. keeps a session that is `exited` or `dead` as it is;
3. for any other state, ends the harness that the folder records, only when
   its pid, process group and start time match, the command line matches, and
   the group is not the node's own (SIGTERM to the group, SIGKILL after 10
   seconds); a harness that does not match is left alone and logged at `warn`
   (`session.leftover`), and a harness that is gone is logged at `info`;
4. writes `dead` (`reason=node_restart`) with an event, and removes each
   message left in `inbox/`, which the harness never took.

A restarted node never starts a harness. `op ps` lists each session once.

Only this pass at node start ends a process. A session folder that first
appears while the node runs, such as one copied by hand, may hold the identity
of a harness that is still alive and belongs to another session. The node
never ends a process for it: it writes `dead` (`reason=node_restart`) with an
event, removes the unreceipted messages, and logs a `warn` (`session.leftover`)
that says the folder was added while the node runs and nothing was ended. The
start-time pass checks at most 8 folders at a time.

`down` prints `node stopped, pid 4242, 1 session ended` and returns after the
node process has exited. With no node it prints `no node is running` and exits
0; it never starts one. `--json` gives `{"stopped": true, "pid": 4242,
"sessions_stopped": 1}` or `{"stopped": false}`. SIGTERM and SIGINT stop the
node the same way.

`pipe` starts a node when none runs, then copies stdin to the socket and the
socket to stdout, and exits 0 when the node closes the connection after stdin
ends. A connection the node drops earlier exits 1. The bytes do not change.
Callers do not type it: `op container shell` reaches a
container's node through it. To speak the protocol by hand:

```
printf '%s\n' '{"id":"1","type":"request","method":"hello","params":{"proto":10,"min_proto":9,"op_version":"","commit":""}}' | op node pipe
```

`pipe --attach` never starts a node. It dials the running node; when none
answers it waits for `~/.op/node/node.json` to appear (inotify on Linux, one
dial elsewhere) and dials again. A host with `node_main` is reached this way,
because a second node started beside the main node would exit with "already
running" and stop the container. Plain `pipe` over `container exec` still
finds the running node and does not start a second.

`--json` is a usage error for `pipe`: stdout carries frames, not a document.
Each request writes one log line with the op `rpc.<method>` and the request's
trace; each command writes its own `node.up`, `node.down` or `node.pipe` line.

A socket path over the platform limit (103 bytes on macOS, 107 on Linux)
makes `up`, `pipe` and every command that reaches the local node exit 1. The
message names the path and its length; the hint names the limit. There is no
fallback location: use a shorter home folder.

On Windows (`%USERPROFILE%\.op\node\op.sock`, at most 107 bytes) `op node up`
starts the node through WMI, so it keeps running when the terminal that ran it closes.
`up` waits on the ready socket `r.sock` in the same folder and gives the same
text and `--json` as elsewhere. `down` returns after the node process has
ended. The node keeps the environment of the `op` that started it, and logs
to `%USERPROFILE%\.op\node\err.log`. The start script carries only
`SystemRoot`, `USERPROFILE` and the two ready variables, so script block
logging records no other value; the rest of the environment goes to the node
over `r.sock`. A node that cannot reach its starter exits 1. A swap on Windows renames `op.exe` to `op.exe.retired` first, because a running executable cannot be overwritten; the next swap removes it.

### join

`op node join` puts this machine's node on your tailnet as the device
`op-<name>`. It needs a running node (exit 1 with the service command when none answers), then asks it to join. The
first time, Tailscale asks the person to log in: `join` prints one line on
stderr, `open this link to join the tailnet: <url>`, and waits. After the link
is visited it prints `joined as op-a (login you@example.com)` on
stdout and exits 0. A node that has joined already prints `already joined as
op-a`, asks for no link, and returns once the tailnet runs. `--json` gives
`{"name": "a", "device": "op-a", "login": "you@example.com", "tags": [],
"control_url": "", "joined": true}`; `joined` is false for
a node that had joined before. The link goes to stderr, so stdout stays one
document.

`--key-stdin` joins with an auth key instead: `op` reads one line from stdin, trims it, and exits 2 when it is
empty. The key goes to the node in the join request and nowhere else: never an argument (`--key` is an unknown
flag, exit 2), the environment, a file or a log line, and each error text has it removed. No link is asked for.
With no key and no earlier join, `join` prints `waiting for a login link; the node joins as the person who opens it,
not as a tagged device` on stderr before it waits. A join that fails or is cancelled leaves no `~/.op/node/tailnet`.

`--loop <dir>` joins the localhost network instead of a tailnet: several nodes on one machine, each listed in the absolute
folder `<dir>` and reaching each other over 127.0.0.1, with no login, key or Tailscale. It writes `mesh.json` with
`"net": "loop"` and exits 2 with `--key-stdin` or `--control-url`. `--tag <tag>` (only with `--loop`; exit 2 without it, or when the value does not start with `tag:`) states that tag on the loop network, such as `tag:op`, `tag:op-chief` or `tag:op-worker`; `op node ls --json` and a peer's `WhoIs` return it. The loop network is a light envelope with no
encryption and no authentication beyond a registered name, on purpose: there is no HTTPS, and anyone who can write the
folder or reach 127.0.0.1 can claim a name. The tests use it; use it only on a machine you control. `op node leave` removes the node's
record from the folder.

`op node leave` stops the tailnet client and removes `~/.op/node/tailnet` and `~/.op/mesh.json` (`api_url` comes
back with `op setup`). When this machine holds the OAuth secret (`op secret`), it also deletes the device at
Tailscale; otherwise it says the device record stays for the controller (`op container rm --destroy`). `--json` gives
`{"left": true, "device": "op-a", "device_deleted": false}`. A node that had not joined gives `left` false, exit 0.

`--name <name>` sets the name. It follows the host-name rule (a-z, 0-9 and
`-`, up to 41 characters), and `local` is taken. The default is this machine's
short host name, lowercased, with each other character made `-`; when that
breaks the rule, `join` exits 2 and the hint asks for `--name`.
`--control-url <url>` names a control server of your own, such as headscale;
the default is Tailscale's. A name or URL that differs from what the node
joined with exits 2, hint `keep the name and control URL, or run: op node leave`: leave first with `op node leave`, then join again.

Where Tailscale cannot reach the control server, `join` exits 1; run it again.
`op` never uploads Tailscale's logs, and no key is stored.

### Releases

A node gets a new `op` one way: the release store. `op release add <build>` on the chief keeps the build (see `op release`), and a node that pulls from the chief fetches it through Protocol Zero (tailnet port 7182, a fixed read-only channel that no protocol change touches; see PROTOCOL.md) and swaps itself to it when no session is working. A node takes the served build whenever its version differs, newer or older; the chief serves one release and keeps no history. A node that finds no single online peer tagged `tag:op-chief` keeps the op it runs. There is no verb that pushes a build to a node.

The swap is the same for a self-upgrade and for `op node restart`, except that a restart renames nothing:

1. The node writes `op.new` beside its own executable (mode 0755) and checks its size and SHA-256. `op.new version --json` must give the node's OS and arch and the version sent.
2. It renames `op.new` over `op` in one atomic rename (on Windows `op.exe` goes aside as `op.exe.retired` first). It leaves no `op.old`, and removes one an older build left.
3. It ends its sessions with the reason `upgrade` (`restart` for `op node restart`), so `op ps` shows `exited (upgrade)`. It releases its socket and its tailnet identity, and ends with exit 75 (`op help exit-codes`). The service manager (systemd `Restart=on-failure` with `RestartForceExitStatus=75`, launchd `KeepAlive`, the scheduled task's restart settings) starts the new `op node up --foreground --service`, which resumes the chiefs among the ended sessions, `local/chief` and each topic's lead. Workers stay exited: `op resume` starts each one again.
4. Before it exits it writes `~/.op/node/upgrade.json` with `outcome` `upgraded`. A node started by hand (`op node up`, no `--service`) starts the new node itself and exits 0; a failure is recorded with `outcome` `failed`.

A check that fails before step 2 changes nothing. A node whose `op` lives where only root writes, such as `/usr/local/bin`, cannot swap itself: replace `op` by hand with `op node down`, a copy, and `op node up`.

**Roll forward only.** An upgrade never reverts. Under a service, when the new node does not start, the service manager retries it and `~/.op/node/err.log` holds the reason; no record is written, because no node is left to write it (a hand-started node records `outcome` `failed` with `reason` and `log_tail` before exiting). Fix it by hand (`op node down`, copy a build, start the service). The next sync stages the served build again, and a version whose swap failed is tried again. To go back to an older build, rebuild it on the chief from its `release-<build id>` git tag and run `op release add`; every node takes it, being a different version. `upgrade.json` holds `outcome` (`upgraded` or `failed`), `from`, `to`, `at` and, for `failed`, `reason` and `log_tail`; `node.upgrade_status` returns it. `op node restart` of a node run by its service ends the same way, with no rollback.

**Kept Linux builds.** A node refreshes each kept `op-linux-<arch>` from the releases: after each pull (job `sync`) a node that pulls from a chief reads `linux-<arch>` through Protocol Zero, and the node that holds the store copies it (job `upgrade`), whenever the release is the version this node runs and the SHA-256 differs (after a self-upgrade the new node refreshes at its first pull; a pinned node does not take work until that check ends). It writes `op-linux-<arch>.new`, checks it (an ELF for linux/`<arch>`, stamped with the row's version) and renames it; it does not wait for idle sessions and does not restart the node. A failure leaves the old file and shows as the error of job `sync` or `upgrade`. A node never gains an arch it did not keep.

**A container host** cannot swap itself: its node is the container's main process, and it refuses `op node restart` with the hint `recreate it with a current image: op container rm <host>, then op container add container <host> --image <ref>`. The image carries `op`; no mount or volume carries the file, so a remade container gets its `op` from the current image. `container add` and `container up` do not install.

### restart

`op node restart` restarts the node of this machine and prints `restarted local, v0.7.0, 2 sessions ended`. It takes no
host. The node re-runs the
`op` at its own path. It sends no build and changes no file.

Before it ends anything, the node checks in this order:

1. The caller is the operator or a chief. A worker session exits 13 and nothing changes.
2. The node is not the main process of a container.
3. The node is not live. The live node is the one whose state folder is your own `~/.op`. It exits 2 with
   `this is the live node (state folder <path>)` unless `--live` is passed. Run `--live` only after the owner agrees.
   The environment variable `OP_LIVE_STATE_DIR` names one more folder the node counts as live; tests use it.
4. Nothing is busy. A session in state `working` or `needs-you`, or any open question, exits 1 and names them:
   `2 sessions are busy: w1 (working), w2 (needs-you); 1 open questions`. `--force` goes on.

Then the node ends its sessions with the reason `restart` (`exited (restart)` in `op ps`; the new node resumes the chiefs and leads; `op resume` starts a worker),
releases its socket and starts the same `op` again. A node run by its service ends with exit 75 and the service manager starts it: no rollback. A node started by hand starts the new node itself, which must answer `hello` within 30 seconds. If it
does not, the old node kills it, takes the socket back, exits 1 with `rolled_back` and the reason, and keeps serving.
The command waits up to 90 seconds for the outcome in `upgrade.json`, which holds `"kind": "restart"`. The node logs
one `node.restart` line with `live`, `force`, the caller's role and the session.

`--json` gives `{"host": "local", "outcome": "restarted", "op_version": "v0.7.0", "sessions_stopped": 2,
"busy": [], "questions": 0, "reason": "", "log_tail": []}`. The outcome is `restarted`, `rolled_back`, `busy` or
`refused_live`; the last two come with `busy`, `questions` and `reason`.

Exit codes: 0 restarted; 1 busy sessions or open questions without `--force`, rolled back, or no report within 90
seconds; 2 the live node without `--live`, an unknown flag; 13 a worker, local or stamped by a
peer. `op help node restart` prints them.

### repair

`op node repair` repairs the node of this machine when it hangs, answers nothing or stopped half way through an
upgrade. It never dials the node socket: it reads the pid file and `node/node.lock`, and uses signals. Run it from a
shell. It exits 2 inside a session (`run it from a shell, not from a session`), on the live node without `--live`
(`run: op node repair --live`, after the owner agrees; `OP_LIVE_STATE_DIR` names one more live folder), on Windows,
and when `OP_REPAIR_KILL_WAIT` is bad.

It works in this order:

1. Detect, read-only: the pid file and the processes that hold `node/node.lock` (a pid counts as a node only when its
   command line holds `node up --foreground`; a reused pid gets no signal), the installed build and the running
   build, `<op>.new`, and stub conversations.
2. Stop each node pid: `SIGCONT`, `SIGQUIT` (the Go runtime writes every goroutine stack to `node/err.log`), then
   `SIGTERM`, then `SIGKILL` after `OP_REPAIR_KILL_WAIT` (a Go duration, default `10s`, at least `1ms`). Signals go to
   the pid, never the group; session harnesses stay and the new node ends them.
3. Move files aside by rename, never delete: a stale `node.json` to `node.json.stale-<stamp>`; a left-over `<op>.new` to
   `<op>.new.aside-<stamp>`; each stub conversation (an empty
   `.jsonl`, or one with no assistant turn) to `<file>.aside-<stamp>`, so the tool starts that conversation as new.
4. Start the node on the installed build, then list the sessions that were up and are ended, and restart the chief
   when this shell holds a credential. A login ends when the node restarts, so the usual result is the line
   `start_chief` under Still down with `op start chief`. The chief step never prompts. On a node whose minimum is `vm`
   a `vm` engine that is not ready is a `vm_engine` line under Still down, with
   the engine's own problem text.

The report has three lists, `Fixed`, `Could not fix` and `Still down`; an empty list prints `- none`. Each line is
`- <step>: <text>`, plus `; run: <command>` when one command helps. The same bytes go to stdout and to two files,
mode 0600, in `~/.op/log`: `repair-<stamp>.md` (`20060102T150405Z`, never overwritten) and `repair-last.md`
(replaced each run). `--json` prints the report document and also writes both files; the files always hold the text.
The command writes one `node.repair` line to the op log.

Exit codes: 0 the node answers and `Could not fix` is empty (a `Still down` line does not change it); 1 anything in
`Could not fix`, or the node is not up; 2 a guard above, or an unknown flag. `op help node repair` prints them.

### Node setup

`scripts/node-setup.sh --op <path> [--no-join]` puts this machine's own node on a copy of `op` that no rebuild
touches (see [Set up a node](#set-up-a-node) for the whole script; `--no-join` stops after the steps below). The script does the work, and the release store replaces the copy later. It
exits 2 when the binary is missing, on a system other than macOS and Linux, or when only one of the test variables
below is set, and 1 when a step fails (the message names the step and the path).

1. It copies the binary to `~/.op/bin/op` (through `op.tmp` and a rename, mode 755). The copy must run `version --json`.
   It also copies each `op-linux-<arch>` found beside the source build to the same folder (through `<file>.new` and a rename), so container workers start with no copy by hand. A file already identical, or a source folder equal to `~/.op/bin`, places nothing; a file stamped with another version than the copy is skipped and named in a `linux ops not placed:` line. Placed archs print as `linux ops: <arch>, ...`.
2. It writes no node setting: the node's isolation record is set on the chief with `op node set <name> --isolation`, and until it is, the node starts no container or worker.
3. It writes the login service for the copy. A second run with the same binary writes the same bytes.
   - macOS: the LaunchAgent `~/Library/LaunchAgents/op.node.plist` (label `op.node`), loaded with `launchctl bootstrap
     gui/<uid>`. It runs `<copy> node up --foreground --service` in `~/.op`, writes stderr to `~/.op/node/err.log` and carries
     the `PATH` of the shell that ran the script. `KeepAlive` with `SuccessfulExit` false restarts it after a non-zero exit (75 after an
     upgrade); `op node down` exits 0 and stays down. A command that finds no node exits 1 and names `launchctl kickstart
     gui/<uid>/op.node`. A failed start exits 1, names `op.node` and points at `err.log`. `op node up`
     starts the LaunchAgent with `launchctl kickstart gui/<uid>/op.node` when the plist names this state folder; `op node up
     --foreground` still runs the binary you typed.
   - Linux: the systemd user unit `~/.config/systemd/user/op-node.service` (`Type=notify`, `NotifyAccess=all`, `Restart=on-failure`, `RestartForceExitStatus=75`, `RestartSec=5`, `MemoryHigh=85%`,
     `ExecStart="<copy>" node up --foreground --service`), its link in `default.target.wants/`, and `loginctl enable-linger <user>`
     when linger is off, so the node starts at boot with no login and restarts after a self-upgrade.
     A host with no systemd user manager exits 1. The node caps its Go heap at 75% of the host's RAM (`MemTotal`) unless
     `GOMEMLIMIT` is set, and every session it records runs with `oom_score_adj` 500, so the kernel kills a session before the node.
4. It stops the running node once, if one answers (its sessions end `exited (node_down)` and resume), then starts the
   node from the copy: `systemctl --user daemon-reload` and `start op-node.service` on Linux, `launchctl bootout` and `bootstrap` on macOS. It waits until
   `node.json` records the copy as `exe` and the node's pid is alive.
5. It prints `installed op <version> at <path>`, `service: <systemd-user|launchd> <file>` and `node running from
   <path>, pid <n>`.

Run it again after a rebuild to promote the new build. To remove the service by hand: stop the node (`op node down`),
then on Linux delete `~/.config/systemd/user/op-node.service` and `~/.config/systemd/user/default.target.wants/op-node.service`
(`loginctl disable-linger <user>` turns linger off), and on macOS run `launchctl bootout gui/<uid>/op.node` and delete
`~/Library/LaunchAgents/op.node.plist`. The copy and `~/.op` stay. On Windows `scripts/node-setup.ps1` registers the
scheduled task `op-node` instead.

### OP_TEST_LLM: a test node on a local model

A development or test node runs its sessions, the chief's too, on a local model when `OP_TEST_LLM` is set in the environment of `op node up`:

```
OP_TEST_LLM=openai=http://<llm-host>:<port>/v1,anthropic=http://<llm-host>:<port>,model=<model>,effort=low
```

`openai` is the base URL of the OpenAI-style route and ends in `/v1`. `anthropic` is the base URL of the Anthropic-style route, without a path. `model` is the served model id. All three are required; a missing one exits 2 and names it. `effort` is `off` (the default), `low`, `medium` or `high`. `sessions` and `ctx` set the concurrent session cap and per-session context window; their product must stay within the node's total context budget, or the node refuses to start and prints the product and the limit. Unset or empty, nothing changes.

- **claude** gets `ANTHROPIC_BASE_URL`, `ANTHROPIC_API_KEY=local`, `ANTHROPIC_MODEL`, `ANTHROPIC_SMALL_FAST_MODEL`, `CLAUDE_CODE_ATTRIBUTION_HEADER=0` and `CLAUDE_CODE_AUTO_COMPACT_WINDOW=<ctx>`. Every other `ANTHROPIC_*` value of the node is dropped, and `--effort` is added when `effort` is not `off`. A `--model` the session asked for is not passed.
- **pi** gets a provider `optest` in `<session folder>/pi-agent/models.json`, `PI_CODING_AGENT_DIR` pointing there, `PI_LOCAL_URL=<openai>`, `--model optest/<model>` and `--thinking <effort>` when `effort` is not `off`. A wrapper that sets `PI_CODING_AGENT_DIR` itself overrides this: register the real `pi` path when testing with `OP_TEST_LLM`.
- **codex** is not switched because `codex` uses the `responses` API rather than `/v1/chat/completions`. A codex session, a codex chief included, runs against its configured Codex endpoint.

The switch never reaches the live node. `op node up` on `~/.op` exits 2 with `OP_TEST_LLM is set and this is the live node`; `op node restart --live` fails the same way while the variable is set. No flag overrides it.

### A VM's node on the tailnet

On a VM you run, `sh scripts/node-setup.sh` installs the node and joins it to the tailnet (see [Set up a node](#set-up-a-node));
`op node add <name>` on the chief then registers it. To join by hand instead, run `scripts/node-setup.sh --no-join` and
`op node join` on the VM and add your own startup task.

### mesh.json

`~/.op/mesh.json` (mode 0600) holds the node's choice. It holds no secret:

```
{"name": "box1", "control_url": "", "owner_login": "you@example.com", "api_url": ""}
```

A node that joined with a key (or on a loop network with `--tag`) also records `"tags": ["tag:op-worker"]` (or `tag:op`, or `tag:op` and `tag:op-chief` on the chief), and advertises them again at each
restart: the control server retags a tagged node that advertises none, which expires its key.

`api_url` is the API that mints join keys (`op setup`); empty means Tailscale's.

`owner_login` is the login the node joined with; the page's tailnet sign-in reads it. A node with `mesh.json`
starts its tailnet in the background when it starts; the local socket answers
before the tailnet is up, and a tailnet that fails to start is logged as
`mesh.up` at `error`. Tailscale keeps its state in `~/.op/node/tailnet/`
(0700); with it the node comes back as the same device after `op node down`
and `op node up`, with no new link. A joined node holds a UDP socket for
Tailscale's traffic and no TCP socket on a real interface: `op` is built with
`ts_omit_peerapiserver`, so Tailscale's PeerAPI listener is absent, and the
node's own port 7180 exists only inside the tailnet (see [The tailnet](#the-tailnet)).

### `op node refusals`

```
op node refusals [--json]
```

`op node refusals` lists the last 100 requests this machine's node refused (`outcome` `denied`), newest first, from the node's
`refusals` method. The list is in memory and ends with the node; `~/.op/log/op.jsonl` keeps every decision. It reads this
machine's node only and takes no host. One line per refusal: time, caller (the role and, when it has one, its session),
the method and its target, the outcome, and `handled <time>` once the node later allowed the same method and target.
`no refusals` when there are none. `--json` prints the node's object, `{"refusals": [{"at", "caller", "method", "target",
"outcome", "handled_at"}]}`, unchanged; `handled_at` is absent when not handled.

The operator, a chief and a topic's lead may run it; a worker exits 13. An unknown flag exits 2.

### `op node ls`

`op node ls` lists each host's name, kind and state. It always lists `local` with
state `up`, plus configured hosts from `~/.op/hosts.json` and visible tailnet peers.

The kind column gives `chief` first priority when a node reports the chief role.
Otherwise, `OP_CONTAINER=1` makes the `local` row `ctr-node`. A plain host shows `host`. A host
running contained workers shows `ctr-host` or `vm-host` by worker mode and
effective isolation, including the node's minimum. Project
containers and VMs and peers tagged `tag:op-worker` show their runtime kind:
`container` when their runtime is the engine their node offers for `container`,
`vm` when it is the `vm` engine. A peer worker takes the kind its node reports in `hello`
(`container_kinds`). When the node names none, the kind is `vm` for a runtime
that reports vm isolation and `container` otherwise. Other guest nodes show `ctr-node` or `vm-node`. Peer
classification uses engines reported to this node. Peers with insufficient data,
including offline peers and guests with an unknown parent engine, show `node`.

The local row and node peer rows show `slots 2/3`, or `slots -` when no limit is reported.
JSON includes `slots` only when reported. Any caller, a worker included, gets the local row's count (limits file and running worker containers); the operator, chief and topic lead
get live counts from online node peers they may read.
A peer that does not answer shows `slots -`.

The `local` line ends `free <free>/<total>` (available and total bytes on the filesystem holding the state folder, with ` LOW DISK` appended when under 10% free). `--json` gives the `local` row `"disk_free_bytes"` and `"disk_total_bytes"`. A driver engine reports no usage or disk figure. Where the filesystem cannot be read it has no `disk_free_bytes`/`disk_total_bytes`, and `op node ls` still exits 0.

`op node ls` starts the local node when the machine has joined. It also mints `<state>/authz/node.id` if missing, even when the default runtime cannot measure disk. A dead ephemeral project launch leaves a row whose
container is gone, and a row whose container was created but never started or has exited (the container
goes too). It touches only rows that carry a project and an ephemeral lifetime, and never a running
container. The node's `sweep` job removes them (see `op node sweep`), and so do `op container rm` and the start of
`op project launch`; none acts while a launch holds `<state>/launch.lock`, and none says anything when the engine is
down. Each removal writes one `info` line to the log with the host name and what went, never a value. A row of a project
host in `--json` carries `"project": "<name>"`.

A container host's state is `running` or `stopped` as its runtime reports it,
or `missing` when the runtime has no container of that name. A running host's
line also shows its CPUs and its memory used and limit; a host with no CPU cap
shows no CPU count.

`op node ls --json` writes one document. Each row has `node_kind` with the word
shown in the text kind column and `kind` with its entry category (`local`,
`container` or `node`).

```json
{"hosts": [
  {"name": "local", "kind": "local", "node_kind": "ctr-host", "state": "up"},
  {"name": "exp1", "kind": "container", "node_kind": "ctr-node", "state": "running", "lifetime": "persistent", "runtime": "driver:docker", "isolation": "standard",
   "usage": {"cpus": 4, "memory_limit_bytes": 4294967296, "memory_used_bytes": 201326592, "cpu_used_seconds": 12.5}}
],
 "runtime": {"name": "driver:docker", "available": true},
 "runtimes": [{"name": "driver:docker", "available": true}]}
```

`usage` is present for a running container host only. Each container row has
`runtime`, `driver:<name>`, and `isolation`, `standard` or `vm`, from what that runtime reports; the text row reads `<state> isolation <standard|vm>`; a runtime that cannot be resolved shows none. `runtime` in the document is the default runtime when this node runs `container` or `vm` workers with an engine other than `none`, and is omitted otherwise.
`runtimes` lists the default runtime first (when checked), then each other runtime a container host in `hosts.json` uses, once each, with `name` and `available`, and `error` and `hint` when
the runtime is unavailable (and is `[]` when no runtime is checked). A host whose container is gone lists as `missing`.

A node host's row shows its displayed kind and tailnet state, for example
`acme1  host  online`. The state is `online`, `offline (last seen 10m ago)` (with `last seen` when
Tailscale reports it) or `unknown`; it is `unknown` when this machine has not joined or the host has no peer. A peer row with no host record reads `conflict` when two online devices answer to its name.
An unreachable host still lists and `op node ls` exits 0. A peer whose name is the host's tailnet name (the recorded one, else the host
name) folds into this row.
`--json` gives `"kind": "node"`, `node_kind`, `state` (`online`, `offline`, `unknown` or `conflict` when two online devices answer to one name) and
`"tailnet": {"name": "acme1", "state": "online", "last_seen": null}`.

When this node runs `container` or `vm` workers with an engine other than `none`
(or has container hosts in `hosts.json`), and the driver or its engine is missing or
does not answer, `op node ls` still lists every host and exits 0. Each
container host has the state `unknown`. The runtime's entry has `available` false,
an `error` with the driver's message, and a `hint` with the one command
that installs the driver or checks it (`<driver> info`). The text output prints one line: `runtime driver:docker unavailable:
<error>; <hint>`. On a node in `host` mode or with engine `none` (and no container
hosts in `hosts.json`), the default runtime is not checked and no `runtime <name>
unavailable:` line is printed.

A `hosts.json` that cannot be read or does not validate makes `op node ls` exit 1.
The error names the file, and the hint says to fix it. A missing file is not
an error.

### Nodes on the tailnet

On a machine that has joined (`~/.op/mesh.json` exists), `op node ls` also asks the
local node for its tailnet peers; with no node it exits 1 with the service command. Each peer
whose device starts `op-` supplies a row named by the peer's own `hello`.
A machine that has not joined lists no tailnet peers. Peer rows are sorted by name.

Every joined follower peer that pulls its configuration from this node (see `op node`) reports its facts in each pull, and its row gains `"facts":{"os","arch","op_version","engine","tools":[{"name","version"}],"disk_bytes","disk_free_bytes","disk_total_bytes","reported_at"}` in `--json`: only the tools of its held copy that are present on it, and its engine (reported only when the follower's worker mode is `container` or `vm` and its engine is not `none`). The text line is followed by `  tools: <tool> <version>; <tool> <version>; engine: <engine>; disk: <size>; free: <free>/<total>` (with ` LOW DISK` appended when under 10% free), omitting `; engine: <engine>` when the follower is in `host` mode or its engine is `none`. `disk_bytes`, `disk_free_bytes`, and `disk_total_bytes` are as on the `local` row and are absent when the follower measured none. The chief keeps them in memory only, so a restart of the chief clears them until the next pull; on restart the chief nudges online followers so facts repopulate automatically. A caller the role table does not let read them (a topic lead) gets rows without `facts` and makes no `config.facts` call, so it leaves no refusal. Every `local` row and every online peer row also carries `op_version` (from local `hello` or `buildinfo` when unjoined, and from `mesh.peers` for online peers), or `op_version_reason` if absent. On a chief node, when the caller can read the chief's facts, an online non-container, non-worker, non-chief peer is in one of three states. Following: it pulled within the limit (`FollowWithin`, 20 minutes, twice the poll interval; `OP_FOLLOW_WITHIN`, a Go duration of at least 1ns, in the environment of `op node ls` overrides it), so it has `facts` and neither field below. Waiting: it has reported no `config.facts` since the chief node started and that start is within the limit, so the row has `"waiting_for_chief":"<chief start, RFC3339>"` (text: `waiting for chief pull since chief start <age> ago`). Not following: it has no facts and the chief started longer ago than the limit (`"not_following_chief": "no config pull in 20m since chief start"`), or its facts' `reported_at` is older than the limit (`"not_following_chief": "last config pull 25m ago"`); text: `not following chief (<reason>)`. When the chief's `node.stats` fails, a peer with no facts shows `"not_following_chief": "no config pull"`.

```
testbox  host  online  v0.1.0
testbox  node  offline (last seen 10m ago)
```

A peer is `online` when it answers `hello` on TCP 7180 within 5 s. The node
dials the peers in parallel and does not dial a peer that Tailscale marks
offline, so `op node ls` waits at most 5 s for a peer that is gone but not marked.
Two online peers that answer to one name share a row with state `conflict` and the note `conflict: <device>, <device>`.
An offline peer shows `last seen` when Tailscale reports it, and plain
`offline` otherwise. An offline peer is not an error: `op node ls` exits 0.
`op node ls` hides offline peers last seen more than one hour ago when no configured host
matches their name or recorded tailnet name, and any offline peer whose name an online peer
also holds. Other offline peers with no last-seen time stay visible.
The same rule applies to the notifier's node. Only `op notify test`, `op notify send`
and `op notify log` call the notifier, so `op node ls` and `op ps` on another node
still exit 0 when the notifier's node is down.

A peer whose name is a container host in `hosts.json` adds `mesh` to that
host's row instead of a second row. `op node ls --json` gives a `node` row and
`mesh` like this (a peer's `mesh` object has its device tags, such as `"tags": ["tag:op-worker"]` or the chief's `["tag:op", "tag:op-chief"]`, when the device has tags, `"roles": ["notify"]` while that
peer is a notifier, and no `roles` otherwise), and the `local` row gains `mesh` when this machine has joined:

```json
{"hosts": [
  {"name": "local", "kind": "local", "node_kind": "host", "state": "up",
   "mesh": {"name": "box1", "device": "op-box1", "login": "you@example.com"}},
  {"name": "testbox", "kind": "node", "node_kind": "node", "state": "online",
   "mesh": {"device": "op-testbox", "state": "online", "last_seen": null}}
]}
```

`state` is `online` or `offline`, from the peer list; a container host's `mesh` object has it too. `last_seen` is `null` or an RFC 3339 time. Two online peers that answer to one
name are one row with state `conflict`, `duplicate: true` and `devices` (both device names). A node that has not finished
joining, or whose tailnet is down, does not fail `op node ls`: it lists `local` and
the direct hosts with no `node` rows, exits 0, and writes `tailnet not up:
<reason>` and a `hint: <hint>` line to stderr (with `--json` too). `--json` adds a top-level `mesh_error` string with the
reason; it is absent otherwise.

### `op node sync`

`op node sync [<node>] [--json]` makes a peer node run a sync round now and waits for the outcome. It calls the local node's `config.nudge` with `wait: true`, which sends `config.sync {"wait": true}` to the named online peer, or to every online peer with no name, and reports each: `<node> sent: <detail>` (e.g. `updated`, `unchanged`, `updated (migrated: templates/, projects.json)`, `older peer (no report)`), `<node> offline` or `<node> failed: <why>`, one line each; `--json` prints `{"nodes":[{"node","state","detail","error"}]}` with `state` `sent`, `offline` or `failed` (`detail` when present, `error` only on `failed`). With no peer online it prints `no peers online` and exits 0. A named peer that is offline prints `<node> offline` and exits 0; a name no peer has exits 3 (hint `run: op node ls`). With no network, no name prints `no peers online` and exits 0, and a name exits 3. The peer pulls as job `sync` does; a lost nudge is harmless, because every node also pulls every 10 minutes and when it starts or joins a network.

You rarely type it. A change on a node to tools, tool configurations, secret bindings, projects or secrets, and `op start chief`, make the node send the same nudge to its online peers once the verb has succeeded. `workers.json` has no op writer: a hand edit on the chief waits for the 10-minute pull or `op node sync`.

### The tailnet

A joined node answers the protocol on TCP port 7180, inside the tailnet only.
`op` reaches another node through its own: the short-lived `op` asks the local
node to `forward` the connection, and the local node, which holds the device,
dials the peer. The CLI never runs Tailscale.

**Reach order.** For a host name other than `local`, `op` tries, in order:

1. an online tailnet peer of that name (only on a node that has joined);
2. a host in `hosts.json`, over its own carrier;
3. else exit 3, with the hint `op node ls`, or `op node add <host>` to register a machine on the tailnet.

For a node host in `hosts.json`, step 1 uses the host's tailnet name (`node.tailnet.name`, else the host name),
for start, send, wait, peek, ps, kill, resume, `container shell` and `tool add`. A node
host is reached over the tailnet only. With no usable peer, `op` exits 1 with
`cannot reach <host> on the tailnet: <reason>` and the hint `run: op node ls`. No other route is tried.

A peer answers to the name in its `hello`, which is the name it joined with.
`op` tries the device `op-<name>` first and then asks each other `op-` device.
A session on a peer is `<host>/<name>`: `op ps testbox`, `op send testbox/claude-1 "…"`,
`op wait`, `op stop`. `op start <peer> claude --dir <dir>` needs no host record: the peer's node takes the tool path, adapter and `args` from its own record (`op tool add local claude` on that machine) and answers `not_found` when it has none. A free-form tool name works the same: `op start <peer> claude-haiku --dir <dir>` uses the peer's record of `claude-haiku`. A peer that is online and does not answer, or two peers
that answer to one name, exits 1 and the hint is `op node ls`; `op` never picks one.

`op start` of a container host in `hosts.json` that has bound secrets skips step 1 and uses the
host's own carrier. A node host goes over the tailnet even with bound secrets.
Every other verb, and a start of a host with no bound secrets, keeps the order.

A `start` or `resume` over the tailnet by a caller stamped `operator` or `chief` to a container host gives the harness the secrets that
caller sends, for that session only, without changing the held set. With none sent it uses the secrets the
node holds (see `op container up`); a bare resume can reuse the session’s own secrets.

**Identity.** The receiving node reads the caller's device, login and tags from Tailscale, never from a
frame. They say where the device came from; a device tagged `tag:op-worker` is capped at `worker` by the receiver, a host or chief node believes `chief` only from a `tag:op-chief` or untagged device, and the tailnet is the
security layer.

**`op ps`.** With no host it lists `local` and each online peer. A peer that fails is in `nodes` and
on stderr; the exit stays 0.

**Role.** The forwarding node stamps each `hello` with the session and role of
its own caller and with its own name, so a caller cannot raise its role on the
other node. The receiver believes the stamped `role` from an untagged or `tag:op-chief` peer (a `tag:op-worker` device is capped at `worker`; a host or chief node rates any other tagged device's `chief` or `operator` stamp `worker`, and a container node still believes `chief` and `lead` from `tag:op`) (a node that holds a chief copy edits its in-memory copy for calls from its chief node; see Chief-only config above and docs/SECURITY-MODEL.md). A caller stamped `worker` is a worker
there: it can run the worker verbs, such as `op send`, and every other verb exits 13 and changes nothing. A node does not forward for a caller
that came over the tailnet.

`op` is built with the Go build tag `ts_omit_peerapiserver` (`scripts/build.sh`
sets it), so no PeerAPI listener opens on the machine's own interfaces.

### Set up a node

op has no remote install. The owner of a machine sets its node up with a script, run on that machine, from the `op`
build copied there. Every node is reached over the tailnet, so the last step is on the chief.

```
sh scripts/node-setup.sh [--op <path>] [--name <name>] [--key-stdin] [--no-join]
```

On macOS and Linux it copies `op` to `~/.op/bin/op`, writes its login service and runs the node from the copy (see `### Node setup`), then
runs `op node join [--name <name>] [--key-stdin]`, and
ends with the line `on the chief: op node add <name>`. `--op` defaults to `./op` beside the script. It stops at
the first step that fails and exits with that step's exit code. The node joins by the login link `op node join`
prints, or, with `--key-stdin`, by an auth key read as one line from standard input; no key is ever an argument. `--no-join` stops after the node starts from the copy: no join and no closing line.

```
scripts/node-setup.ps1 [-Op <path>] [-Name <name>] [-KeyStdin]
```

On Windows it copies `op.exe` to `%USERPROFILE%\.op\bin\op.exe` and registers the scheduled task `op-node` at startup,
with an S4U logon (no stored password), running `op.exe node up --foreground --service`, restarted after an exit (999 times, 1 minute apart). A session that is not elevated sets
`HKCU\Software\Microsoft\Windows\CurrentVersion\Run\op-node` instead, which starts the node at logon, not at boot, and
the script says so. It then starts the node (the task, or `op node up` for the Run entry, which cannot self-upgrade) and does the same join and closing line as the shell script.

Then, on the chief, `op node add <name>` registers the machine and `op node set <name> --secret ...` binds its secrets; `op release add <build>` on the chief replaces its `op` later.

### Status listener (`status.json`)

A node binds an HTTP status listener on tailnet port `7183` only when `~/.op/status.json` (mode `0600`) exists and is valid. The file is read each time the tailnet comes up; edits take effect at the next node start or `op node join`.

```json
{"tags": ["tag:acme-assistant"], "projects": ["acme"], "exclude_projects": ["client-a"], "allow_send": false}
```

- `tags` (required, non-empty): Tailscale tags admitted on port `7183`. A caller must be non-shared, carry at least one tag, and have every tag in `tags`.
- `projects` (optional): allowlist of project names. When non-empty, items with no project are left out.
- `exclude_projects` (optional): denylist of project names; excluded topics, sessions and questions are omitted and not counted.
- `allow_send` (optional, default `false`): when `true`, enables untrusted messages to the live root chief via `POST /message` and MCP `send_to_chief` (8192-byte UTF-8 cap, 10 messages/hour per peer across HTTP and MCP combined). `wait_seconds` returns the chief's reply to that message; see `docs/PROTOCOL.md`, Status listener. When `false` or omitted, the listener is read-only.

Unknown keys or an empty `tags` list make the file invalid; the node binds nothing and logs `status.listen`. See [PROTOCOL.md](PROTOCOL.md#status-listener) and [SECURITY-MODEL.md](SECURITY-MODEL.md#status-listener).

### Test seams

`OP_SERVICE_DIR=<folder>` and `OP_SERVICE_CTL=<program>` are test seams, set together or not at all. The first moves the service file (`op.node.plist`, or the systemd unit and its wants link) to the folder. The second runs the program in place of each service tool, with the tool name first: `<program> launchctl bootstrap gui/<uid> <plist>`, and on Linux `<program> loginctl enable-linger <user>`; it also skips the `/run/systemd/system` check. Without them op runs `launchctl` and `loginctl` found on `PATH`.

## `op notify`

```
op notify test [--json]
op notify send [--class epic] <text> [--json]
op notify log [--follow] [--json]
```

A node is the notifier while `~/.op/notify.json` exists. `op node up --notify` writes it. The file is mode 0600 and holds no secret:

```json
{"kind": "log", "quiet": "5m"}
```

Three more keys turn on Apple push: `apns_key_id` and `apns_team_id` (10 characters of A-Z and 0-9 each; set both, and setting them turns APNs on) and `apns_url` (one endpoint for both Apple environments; `https`, or `http` to a loopback address only; unset it is `https://api.push.apple.com` for a `production` registration and `https://api.sandbox.push.apple.com` for a `sandbox` one). With APNs on the notifier sends every notification it sends today also to each iPhone that registered (see Apple push below) and its kind reads `<kind>+apns`, so `op notify send hello --json` gives `{"kind": "log+apns", "outcome": "sent", "apns_devices": 1}` (`apns_devices` counts the registrations Apple accepted; a token pruned in that send does not count) and `op node up --notify` prints `notifier: log+apns, following: …`. Without the secret `apns-key` `op node up --notify` exits 1 with the hint `run: op secret add apns-key` and starts nothing.

`kind` is `pushover` (the default) or `log`, which sends no Pushover message and only writes the journal; with APNs on the notifier's kind reads `log+apns` or `pushover+apns`, and the `log` base still sends nothing but the APNs pushes. `quiet` is a Go duration, `5m` by default; `0s` turns the quiet period off. `pushover_url` is the endpoint of the `pushover` kind, `https://api.pushover.net/1/messages.json` by default; set it for another endpoint that speaks the Pushover API. It takes `https`, or `http` to a loopback address only; any other value exits 2 and names the key. The `pushover` kind reads the secrets `pushover-token` and `pushover-user` from the store at each send (`op secret add pushover-token`, `op secret add pushover-user`; `op secret add --replace` takes effect at the next send) and sends them only in the body of one POST with `html=1`. The title is `[<node>] <class>: <session>`; it is `[<node>] <class>` for an `epic` or `message` and `[<node>] test` for a test. The message never repeats the title: a session push leads with a bold line (`Needs you`, `Asks to run`, `Dead (<reason>)`) and one line of next step, and an `epic` or `message` push carries the text as sent, escaped. Pushover shows no emoji from this notifier. The POST also carries `timestamp` and, by class, `priority`, `sound` and `ttl`: `question` and `broken` priority 1 (they pass the phone's quiet hours) with sounds `bugle` and `falling`; `epic` priority 0, sound `cosmic`, ttl 86400; `message` priority 0, ttl 86400; `attention` priority 0. Priority 2 is never used. It sends when the endpoint answers 2xx with `"status": 1`; any other answer is a failed send whose error is the endpoint's error text. When this node's `page.json` holds a `base` (`op page link --base …`), or has `"tls": "tailnet"` and no `base` (the base is then `https://<tailnet name>[:<tls_tailnet_port>]`, port left out at 443, once the tailnet gives its name), the POST also carries `url` = `<base>/#s=<node>/<session>` and `url_title` = `Answer` for a `question` and `Open` otherwise, so a tap opens that session on the page; the `url` holds no key, and with no `page.json`, or neither a `base` nor a tailnet name, it is absent. It follows no redirect and gives up after 10 seconds. `classes` lists the classes the notifier may send (`question`, `epic`, `broken`, `attention`, `message`); an unset key sends all, and a class outside the list is journalled as `held` and shown by `op notify log` as `held back (<class>)`. The node re-reads `classes` at each event; an unreadable file keeps the last good list. `op notify test` ignores it. `device` names the Pushover device list a push goes to (comma-separated, read at `op node up --notify`); unset sends to all devices. `node_down` is a boolean (`true` by default); `false` turns off `[<node>] broken: node down` pushes and journal entries (read at each node drop). Any other key is an error. No verb ends the role: delete `notify.json`, and the node is not the notifier from its next start.

The notifier follows the events of this node, named `local` until the node joins the tailnet and its tailnet name after. A session that goes to `needs-you`, `stalled` or `dead` gives one notification with the text `<node>/<session> needs you`, `<node>/<session> stalled (no_output)` or `<node>/<session> dead (tool_died)`. The text holds names, the state and the reason, never output. A session that reaches the same state again less than `quiet` after the last notification sent for it gives no second one; the repeat is journalled as `quiet`. Another state of the same session is sent. A notifier that was down does not notify for what happened meanwhile. A send that fails is not retried.

The journal is `~/.op/log/notify.jsonl` (mode 0600), one line per decision, never rotated. A line is the notification plus `kind`, `class` (when set), `outcome` (`sent`, `failed`, `quiet` or `held`), for `failed`, `error` and, for a `sent` line while APNs is on, `apns_devices` (0 included):

```
{"time": "2026-10-27T12:00:00Z", "node": "local", "session": "claude-3", "state": "needs-you", "reason": "ask", "seq": 42, "text": "local/claude-3 needs you", "kind": "log", "outcome": "sent"}
```

`test` sends one notification now, with the state `test`, past the quiet period, and prints `test notification sent through log`; with APNs on it prints `test notification sent through log+apns to <n> device(s)`, and at 0 adds `: no iPhone is registered; open Operator-iOS on it`. With a page `base` set, the test's `url` is `<base>/`. `--json` gives `{"kind": "log", "outcome": "sent"}`. It exits 1 with the hint `run: op notify log` when the send fails, and with the hint `run: op node up --notify` on a node that is not the notifier.

`send` sends one plain message now through the notifier, with the state `message`, past the quiet period, and prints `notification sent through log`; with APNs on the text ends `to <n> device(s)` as for `test`. The outcome stays `sent` and the exit code 0 at 0 devices. The text is trimmed; it must not be empty and is at most 500 bytes, else it exits 2 with a hint and sends nothing. `--json` gives `{"kind": "log", "outcome": "sent"}`. It exits 1 with the hint `run: op notify log` when the send fails, and with the hint `run: op node up --notify` on a node that is not the notifier. The journal line carries the text, so `op notify log` lists it.

`log` prints the journal oldest first, one line per entry, `<time> <outcome> <text>`; a held entry reads `held back (<class>)`. `--json` gives `{"notifications": [<journal line>, ...]}`; with `--follow` it keeps running, prints each new line once, and writes one journal object per line. Both act on this machine's node only.

### Apple push

Apple push shows a banner on an iPhone (and its Apple Watch) while Operator-iOS is closed, with no third-party relay. The chief node sends it straight to Apple, so the chief is also the node that holds the registrations (`~/.op/authz/app-push.json`, mode 0600); that is the supported setup.

1. In the Apple Developer portal open Certificates, Identifiers & Profiles, then Keys, and add a key with the Apple Push Notifications service (APNs) enabled. Download the `AuthKey_<KEYID>.p8` file once; Apple does not show it again. Note the Key ID (10 characters) and your Team ID (Membership details).
2. Store the key on the chief node: `op secret add apns-key < AuthKey_<KEYID>.p8`. It never leaves the chief: `config.pull` never sends it to a host node. Like any stored secret, an owner-approved host binding could still deliver it to a session. `op secret add apns-key --replace < AuthKey_<KEYID>.p8` replaces it; the new key signs from the next provider token, within 50 minutes, or at the next node start.
3. Add `"apns_key_id": "<KEYID>"` and `"apns_team_id": "<TEAMID>"` to `~/.op/notify.json` and run `op node up --notify`. The app registers the environment its provisioning profile names (`aps-environment` `development` is `sandbox`, `production` is `production`), so a release build signed with a development profile registers `sandbox`; with no profile (App Store, simulator) a debug build registers `sandbox` and a release build `production`.
4. Open Operator-iOS and allow notifications. `op page apps` then lists `push sandbox` (or `push production`) for the phone. The list never shows the token. On the phone, Settings, Notifications, Apple push shows the last registration result.

The payload carries the notification's title (`[<node>] <class>: <session>`, `[<node>] <class>`, `[<node>] test`, or `[<node>] broken: node down`, capped at 80 runes) and plain body text (trimmed and capped at 500 runes; if empty, it falls back to a class phrase: `A question waits for you`, `A session needs you`, `Something stopped`, or `New message from op`). It carries no secrets, ask params, or session output. Apple sees the device token, the app's bundle id, the time, and that title and body.

A phone stops receiving when the app signs out (Settings, Forget tailnet) or when the owner runs `op page apps rm <push id>`. Removing the phone from the tailnet does not stop pushes; run `op page apps rm <push id>` too. When Apple answers a send with HTTP 410 or `BadDeviceToken`, the chief removes that registration, logs `notify.apns.prune` with its id and label to `~/.op/log/op.jsonl`, and the send still counts as sent, without adding to `apns_devices`; any other APNs error fails the send and names the registration (`push <id> (<label>): …`).

## `op owner`

`op owner login --enroll` enrols a passkey on this machine. It asks the local node to start a flow, prints two lines and
waits until the flow ends:

```
code: ABCD-EFGH
url: http://localhost:49213/login/ABCD-EFGH
```

The node serves the enrolment ceremony at that URL, on `127.0.0.1` only, for ten minutes or until one registration
ends the flow. On a node whose page serves HTTPS (`"tls":"tailnet"`), the URL is `https://<tailnet name>/login/ABCD-EFGH` instead, so another machine on the tailnet can open it; the passkey then belongs to that name, and `op owner login` uses the tailnet URL only once one is enrolled there (a passkey made at `localhost` logs in at `localhost`). The code works once. When stdin or stderr is a terminal, `op owner login --enroll` opens the browser at that URL; the page has one button and
says when the passkey is enrolled or why it failed. `--no-browser` opens nothing, and so does a run with no terminal
(a detached job puts no prompt on the screen). The routes behind the page are in `docs/PROTOCOL.md` (`login.begin`). On success `op owner login` prints `passkey enrolled` and
exits 0; `--json` adds `flow`, `code`, `url`, `expires_at` and `state`. A failed registration exits 1 and an expired code exits 7; either way the flow's listener closes.

On a node pinned to a chief, `op owner login` (every form), `op owner passkey` and `op owner recovery` exit 13 and name the chief node: the owner's passkeys and logins are the chief's, and that node's console runs its sensitive verbs with no login. A worker session exits 13 and sees no code. On a node that already holds a passkey, `op owner login --enroll` needs a
login: with none it exits 14 and starts no flow. Passkeys are kept in `~/.op/authz/passkeys.json` (mode 0600).
A passkey belongs to the host name it was made on (`rp_id` in `passkeys.json`). The node method `passkey.add` (an operator, on the node's own socket) answers a one-time link that adds a passkey for the link's host from another device; it needs no recovery code and no page key, but it needs a login, as `op owner recovery` does. Its wire is in `docs/PROTOCOL.md`.

`op owner passkey [--base <url>] [--json]` asks for that link and prints it on one line, then `Valid for 10 minutes, one use.` and, for a tailnet name, `The passkey works only on this host name.` The link works once. With no `--base` it uses the node's tailnet name, so the page needs `"tls":"tailnet"` in `page.json`; without it the command exits 1 and the hint names that setting. A `--base` with an IP address, `http` on any host but `localhost`, or `https` on a host that is not the node's name exits 2 and prints no link. `--json` prints `url`, `expires_at` and `rp_id`. A worker exits 13; with no login it exits 14. A person adding a device runs this command on the node and opens the printed link on the new device; the page has no add-device control.

`op owner login` (no `--enroll`) logs in. It prints the same `code:` and `url:` lines, opens the browser the same way
(`--no-browser`, or no terminal, opens nothing), and waits for a tap of an enrolled passkey. On success it prints
`Logged in until <time>.` (UTC, RFC 3339) and exits 0; `--json` adds `state`, `expires_at` and `hard_expires_at`
but never the token. A code left unused for ten minutes exits 7. With no passkey enrolled it exits 1 and the hint is
`run: op owner login --enroll`.

The login is a token the node holds in memory. It ends 15 minutes after its last use (each use extends it), 8 hours
after it was issued whatever its use, and when the node restarts. `op owner login --print-token` prints the token alone on
stdout (the code and URL go to stderr) and writes it nowhere; a caller that sets `OP_CREDENTIAL` to it holds the login.
A plain `op owner login` keeps the token in this `op` process's memory only and writes it to no file. The login serves a verb the same process runs next, which is how the login offer below runs a verb after the
tap; a later `op` holds no login. For several commands, set `OP_CREDENTIAL` from `op owner login --print-token`;
`OP_CREDENTIAL` is presented only to this machine's node. The node ignores a login token that comes from a session's
process (`login_from_session`), so the token gives it no rights.
`op owner status` prints `Logged in until <time> (at most until <time>).` or `not logged in` and exits 0; `--json`
gives `logged_in`, `expires_at`, `hard_expires_at` and, on a node with a passkey and no recovery code, `hint`:
`op owner status` names `op owner recovery --new`. Asking counts as a use.
A local worker, lead, or shell session may run `op owner login` (including `--print-token`) and `op owner status`;
session callers print the node's tailnet HTTPS URL (from `op node up --page --tls`) and exit 1 with a setup
hint instead of falling back to `localhost`, while `--enroll`, `--recover`, `passkey`, `recovery`, and `approve`
still exit 13. An agent session (any adapter other than `terminal`) reports `not logged in`: `login_from_session`
ignores a token from a session's own process. In a terminal-adapter shell, the tap leaves the login in the node,
bound to that shell: `op owner login` prints `Logged in in this shell until <time>.`, prints and keeps no token
(also with `--print-token`), and `op owner status` there reports logged in. The login lasts 15 minutes idle and
at most 8 hours, ends with the shell's launch (exit, `op stop`, `op kill`) or a node restart, and never counts
for `passkey`, `recovery`, `--enroll`, `--recover`, `--release-grant` or an `approve` yes (docs/SECURITY-MODEL.md).

### op owner approve

`op owner approve [<id> [--no] | --release-grant [--repo <dir>] [--no-browser] | --release-grant --no] [--json]`. With no id it lists the node's pending asks, oldest first: id, session (with `[topic <id>]` after it when a topic's PM asked), command, effect and expiry, or `no pending asks`, plus a one-line summary (`release grant <id>: <used>/6 used, expires <RFC3339>`) when a standing release grant is active. `--json` prints `{"asks": [...], "release_grant": {...}}` (`release_grant` omitted when inactive).

`op owner approve --release-grant [--repo <dir>] [--no-browser] [--json]` signs, using `--repo` or the `"operator"` project's folder, a 12-hour standing grant covering `op release add` alone for up to 6 clean `origin/main` releases. At the node's console it opens the passkey ceremony. From the chief it raises an ask the owner answers with the passkey on the page card, or with Allow in the native app on a direct `human-<label>` device: it prints `asked the owner: …`, then `release grant signed: <id>, 6 releases, expires <RFC3339>`; exit 13 on a no, exit 7 on no answer in an hour. A worker, lead, tailnet peer or a chief on a node with no passkey exits 13. `op owner approve --release-grant --no [--json]` revokes the active grant (local owner login or the page credential required; sessions and tailnet peers exit 13, unlogged terminal exits 14).

A chief's sensitive verbs ([SECURITY-MODEL.md, The sensitive list](SECURITY-MODEL.md#the-sensitive-list)) wait for the owner's Allow on a node that holds a passkey: the command prints `asked the owner: <id> <command>` on stderr and waits. On a node with no passkey the chief gets exit 14 (`no passkey to answer with: the owner runs op owner passkey at this node's console`). A session, the chief included, gets exit 13 from `op owner approve <id>`; `op owner approve <id> --no` answers no for anyone who reaches the verb, so a chief can withdraw its own ask. For the owner, `op owner approve <id>` answers yes and needs a login (a terminal with none offers it, as other exit 14 verbs do); on a release-grant ask it exits 1 (`failed`, hint: tap Allow on its card in the page, or run `op owner approve --release-grant` at the console) and the ask stays pending. The rest of this paragraph is the ask's lifecycle. An id that is not pending exits 3. After a yes the waiting verb runs and exits as it does for a login holder. After a no it exits 13; with no answer in 1 hour it exits 7 and does not run. When an ask from the root chief is answered (via the page or `op owner approve`), `op` also sends the root chief one `notice: approval` naming the ask id, `allow` or `deny`, and the quoted command (suppressed on Allow of `op node restart --live`, where the restart sends `notice: restarted`; expired and cancelled asks send none). A node holds at most 8 asks, shared by every chief, the root chief and any topic's PM; the next protected call exits 1 and makes none. A worker exits 13 and makes no ask. Asks live in memory and end with the node.
A login makes the terminal that holds it the owner: the calls above succeed.

A verb that exits 14 at a terminal offers the login. With stdin and stderr both terminals, and `OP_SESSION` and
`OP_CREDENTIAL` unset, `op` prints `Log in now? [Y/n]` on stderr and reads the answer. Enter or `y` runs `op owner login`
in the same process, with its lines on stderr, then runs the verb once more with the same arguments. The verb is not
offered again if it exits 14 a second time. Any other answer, or end of input, exits 14. A refusal from a peer
offers the same way. A pipe on stdin or stderr, a session's `op`, and `op owner login` itself get no offer and exit 14.
With `OP_CREDENTIAL` set there is no offer, because a retry would present the same value: the hint says
`unset OP_CREDENTIAL, or refresh it with: op owner login --print-token`.

### Recovery

The first `op owner login --enroll` on a node also prints `recovery code: <code>` once, after `passkey enrolled`; with `--json` it is `recovery_code`. The node keeps only a salted hash. Later enrolments print none. An owner enrolled before recovery codes existed runs `op owner recovery --new` (it offers the login at a terminal, or takes `OP_CREDENTIAL` from `op owner login --print-token`), which prints a new code once (`--json`: `recovery_code`) and ends the old one. A worker exits 13; with no login it exits 14.

`op owner login --recover` is for a lost device. It asks for the code with no echo at a terminal; `--code-stdin` reads it from stdin instead, and with neither a terminal nor `--code-stdin` it exits 2. It then prints the `code:` and `url:` lines, waits for a new passkey in the browser and logs in as `op owner login` does. `--print-token` prints the token alone on stdout and sends the lines and the new recovery code to stderr. The old code stops working, and the new code prints once. Passkeys already enrolled stay in `passkeys.json`, key or no key. A wrong code exits 1 and enrols nothing. A worker exits 13 before it is asked for a code.

## `op cp`

```
op cp [<node>:]<src> [<node>:]<dst> [--force] [--json]
```

Copies one regular file, up to 25 MiB, between this node and mesh peers: `op cp ~/a.bin peer:~/in/a.bin`, `op cp peer:~/in/a.bin /abs/b.bin` or `op cp peer:~/a.bin peer2:~/c.bin`. A leading `~` is the home folder of that node; a relative path is resolved against the working folder on `local`; a Windows drive path follows the rule of `op page open`. The bytes go over the mesh, read by `file.read` on the source node and written by `file.write` on the destination node.

The destination folder must exist. The file is written to a temp file `.<name>.op-cp-*` there and renamed only after exactly the source's size has arrived, so a failed or cut-off copy leaves no file at `<dst>`. An existing `<dst>` is refused (exit 4, `destination exists; pass --force to replace it`) unless `--force` is given. A folder as `<dst>` exits 1, `destination is a folder`, hint `name the file inside the folder, such as <folder>/<name>`. A folder as `<src>` exits 1, `not a regular file`. On Unix the destination gets the source's mode with group and other write dropped and owner read and write kept (`0755` stays `0755`, `0666` becomes `0644`); Windows keeps its own attributes. Each node logs `node.file.write` (destination) and `node.file.read` (source) with the size and the call's trace, never the path or content.

Output: `copied <src> to <dst>, <n> bytes`. `--json` prints `{"src":{"node","path"},"dst":{"node","path"},"size"}`, where `node` is a mesh node name or `local` and `path` is the resolved absolute path.

Only the operator and the root chief may run it; a worker or topic lead exits 13 and nothing is written.

| Exit | Meaning |
|---|---|
| 0 | copied |
| 1 | not a regular file, destination is a folder, over 25 MiB, or another failure |
| 2 | wrong arguments |
| 3 | no such file or destination folder, or unknown node |
| 4 | destination exists and `--force` was not given |
| 13 | the caller is not the operator or the root chief |

## `op port`

```
op port add <srcNode>:<srcPort> <dstNode>:<dstPort> [--ttl <duration>] [--name <label>] [--json]
op port ls [<node>] [--json]
op port rm <id>|<srcNode>:<srcPort> [--json]
op port share define <sourceNode>:<targetPort> <localPort> --name <label> [--containers] [--json]
op port share ls [--json]
op port share enable <name> [--json]
op port share disable <name> [--json]
op port share rm <name> [--json]
```

Maps a loopback TCP port on one mesh node to a loopback port on another: `op port add op2:4873 op3:1234` listens on `127.0.0.1:4873` of `op2` (and on `[::1]:4873` when it can), and each connection to it reaches `127.0.0.1:1234` of `op3` over the mesh, or `[::1]:1234` when nothing answers on `127.0.0.1`. A node is a mesh node name or `local`. Both ends are loopback only, so the service is never opened to the LAN. A connection half-closes cleanly: each side's end of stream reaches the other side as an end of stream. Maps live in memory only; `op node restart`, `op node down` or an upgrade of the source or target node drops its maps.

`add` prints `port <id>: <src> -> <dst>`; `--json` prints `{"id","src":{"node","port"},"dst":{"node","port"},"name","created","conns","bytes"}`. The `id` is 8 hex characters. `ls` asks every node and prints one line per map, `<id>  <src> -> <dst>  <name|->  conns <n>  bytes <n>  age <dur>  ttl <dur|->`, or `no port maps`; with `<node>` it lists the maps that have it at either end; `--json` prints `{"maps":[…]}`. `conns` is the forwarded connections open now and `bytes` the bytes forwarded both ways, read from the source node. `rm` takes the id or the source `<node>:<port>`, closes the listener and every open connection on both nodes, and prints `removed port <id>`; `--json` prints `{"id","removed":true}`. `--ttl <duration>` (such as `30m`, `2h` or a number of seconds) removes the map on both nodes when it passes; the JSON then carries `expires`, and `ls` shows the time left. `--name <label>` (up to 40 characters of `a-z`, `0-9` and `-`) labels it. A bad `--ttl` or `--name` exits 2. Both nodes write `portmap.add`, `portmap.rm` and `portmap.expire` lines to `~/.op/log/op.jsonl`.

Only the operator and the root chief may run it; a worker or topic lead exits 13 and nothing is mapped. A `tag:op-worker` node cannot be a source.

### Shared services

`op port share define local-ai:8888 1234 --name ai` makes a persistent rule: every online host node but `local-ai` listens on `127.0.0.1:1234` (and on `[::1]:1234` when it can) and forwards each connection over the mesh to `127.0.0.1:8888` on `local-ai`, using the same forwarding as a port map. `local-ai` itself gets no listener; its own access is direct. Worker containers and VMs (`tag:op-worker` nodes) take no part unless the rule has `--containers`; then each of them listens too, whatever its project. A container that joins later, or was stopped at `define`, takes the rule from the chief node when it joins or starts, and asks again every 10 minutes (see [SECURITY-MODEL.md](SECURITY-MODEL.md#port-maps) for what this opens). To add the flag to a rule, `rm` it and define it again. Each node stores its copy in `~/.op/shares.json` (mode `0600`) and restores enabled rules when the node starts, so a restart or a source node coming back needs no re-define; a node that was offline at `define` time has no copy, and the next `enable` adds it from the local node's copy if `define` would have included it for that rule (host nodes, or every node with `--containers`). `define` prints `shared <name>: <source> as localhost:<local>`; `--json` prints the rule `{"id","name","source":{"node","port"},"local_port","enabled","created"}`, with `"containers":true` on a `--containers` rule. `ls` asks every online node and prints one line per rule, `<name>  <source>:<target> as localhost:<local>  enabled|disabled  age <dur>`, or `no shares`; `--json` prints `{"shares":[…]}`. `disable` closes the listeners and keeps the rule; `enable` re-opens them. `rm` deletes the rule from every online node and closes the listeners. A peer whose local port is already in use is named on a second line as `not listening on <node>: 127.0.0.1:<port> is in use` and left without a listener, on `define` and on `enable` (a peer that missed `define` and whose port is taken when `enable` adds the rule). A peer that stops or does not answer is named as `not reached: <node>`; whether it listens is unknown, since it may have taken the rule before its reply was lost. In both cases `define` still succeeds for the other nodes. `enable`, `disable` and `rm` name such a peer the same way and succeed for the other nodes; it may keep the rule as it was. Run `enable` or `disable` again when it is back; for `rm`, run it on that host node, since a second `rm` here exits 3. Share rules never appear in `op port ls`, and `op port rm` refuses a share id. Only the operator and the root chief may run these; a worker or topic lead exits 13.

| Exit | Meaning |
|---|---|
| 0 | ok |
| 1 | failed, or a node is offline |
| 2 | wrong arguments: a port outside 1 to 65535, the same node on both ends, a bad `--ttl` or `--name` |
| 3 | unknown node, or no such map |
| 4 | the source port is in use: `127.0.0.1:<port> is in use on <node>` |
| 13 | the caller is not the operator or the root chief |

## `op page`

```
op page link [--base <url>] [--new] [--json]
op page link --open [--json]
op page apps [--json]
op page apps rm <id> [--json]
op page counts [--days <n>] [--json]
op page open [<node>:]<path> [--json]
```

A node serves the page while `~/.op/page.json` exists. `op node up --page` writes it. The file is mode 0600 and holds no secret:

```json
{"port": 7181, "base": "http://host.example:7181", "listen": ["0.0.0.0:7181"]}
```

`port` is the loopback port. In your own `~/.op` (the home the user database gives you) it is 7181 by default; in any other state folder, such as a dev node under another `HOME`, `op` writes a free port into `page.json` the first time and keeps it. `listen` is a list of `host:port` addresses the page is served on besides `127.0.0.1:<port>`; `op node up --page-listen` adds to it. `base` is the URL a device uses to reach the page; it defaults to `http://<first listen address>`, else `http://127.0.0.1:<port>`; `op page link --base` sets it. `tls` is `"tailnet"` to serve the page over HTTPS on the node's tailnet name (`https://<node>.<tailnet>.ts.net`, port `tls_tailnet_port`, 8443 by default) and on `127.0.0.1:<tls_port>` (8443 by default), with Tailscale's certificate; it needs MagicDNS and HTTPS Certificates on the tailnet, and `base` stays as it is. `tls_listen` is `"all"` to bind `0.0.0.0:<tls_port>` in place of `127.0.0.1:<tls_port>`, so a device off the tailnet reaches the HTTPS page; leave it out (the default) and nothing else listens. **With `"all"`, anyone who can reach the machine's port sees the sign-in page; the passkey sign-in is the only gate.** It needs `"tls": "tailnet"`. If the `0.0.0.0` bind fails, the loopback listener answers and `op node up --page` and the node log say why. `op node up --page` prints `page tls listens on:` with the interfaces bound. A `tls_listen` other than `all` exits 2 and names the key. A node that cannot serve it refuses with the reason and the HTTP page keeps answering. `service_prefer` and `service_nodes` are the voice-service keys (docs/DESIGN.md, Services). Any other key is an error, and a `tls` other than `tailnet`, a port outside 1 to 65535, a `base` that is not an `http` or `https` URL with a host and no path, or a `listen` entry that is not `host:port`, exits 2 and names the key. `tailnet_signin` is `"require"` (a saved `"view"`, the retired read-only mode, loads as off, and so do its devices); it needs `"tls": "tailnet"` and `tailnet_signin_devices`, a list of node names as `op node ls` shows them. The node asks Tailscale who sent each request on the tailnet HTTPS listener and admits only a listed device that is not shared in and is either untagged with the node's owner login or tagged exactly `tag:op-human` (the owner's app devices, see docs/SECURITY-MODEL.md); a request on loopback, on a `tls_listen` `all` address or on plain HTTP never uses it, and no header or cookie names a caller. In `require` a request from any other device gets `403` (`this device may not use the page`), including the sign-in routes; a listed untagged device still signs in with the passkey or key, while a listed `human-<label>` device with a stable node ID, tagged `tag:op-human` or untagged with the owner login, is admitted directly. With no owner login set only a listed `tag:op-human` device is admitted (`op setup --owner-login <login>`). Every device that opens the page over the tailnet must be listed, the owner's own browsers included. Each admission at `/` and `/ws` and each refusal logs `page.signin.tailnet` with mode, device and reason. An unknown mode (`view` included), a mode without `"tls": "tailnet"`, and a mode with no device or an empty name exit 2 and name the key. `op node up --page --tls --tailnet-signin <off|require> [--tailnet-signin-device <name>]…` writes both keys (the device flag replaces the saved list); `--tailnet-signin off` removes them; a mode with no device, a mode with no `--tls` or saved `"tls": "tailnet"`, and a device flag with no mode exit 2 and name the flag. A repeat `op node up --page` applies a change. `op node up --page` prints `page tailnet sign-in: require for phone, tablet` (and a note when admission is restricted or off), and `--json` gives `page.tailnet_signin` with `mode`, `devices`, `active` and `note`. No verb ends the role: delete `page.json`, and the node does not serve the page from its next start. Set `OP_PAGE_DIR` in the node's environment to serve the page's files from that folder instead of the built-in ones; an edit then needs no rebuild.

The page listens on `127.0.0.1` and on each `listen` address, and nowhere else. A `listen` address on a real interface is off until you set it. Every request needs the key or a passkey sign-in, loopback included. On a node that serves HTTPS (`"tls": "tailnet"` listening) and holds a passkey, the key is refused on every listener, loopback and LAN plain HTTP included: sign-in is the passkey only, so a LAN plain-HTTP page on that node has no sign-in (a passkey works on `localhost` and HTTPS only). A node without HTTPS, or without a passkey, keeps the key on plain HTTP; with an `https://` base and a passkey enrolled, `op page link` also prints no key. The key is the store secret `page-key`: 32 random bytes, base64url, made by the first `op page link`.

`link` prints `<base>/?key=<key>` and exits 0. A second `link` prints the same URL. `--base <url>` keeps the base in `page.json` first. `--new` makes a new key: the old link and every browser signed in with the key get `401`; a browser signed in with a passkey stays signed in. A chief's `--new` waits for the owner's Allow (see `op owner approve`). `--json` gives `{"url": "<base>/?key=<key>"}`. When the node serves HTTPS and holds a passkey, or the base is `https://` and the node holds a passkey, `link` mints no key: it prints `<base>/` and a note (`--json` adds `note`; for a plain-HTTP base it says that address has no sign-in), and `--new` exits 2 with a hint to open the HTTPS address or `localhost`. It exits 1 with the hint `run: op node up --page` when the node does not serve the page. Run it on the machine that serves the page: `link` and `link --open` are operator verbs, so a worker session exits 13.

`link --open` (not with `--base` or `--new`: exit 2) gets the link and opens it in this machine's browser (`open` on macOS, `xdg-open` on Linux, `rundll32 url.dll,FileProtocolHandler` on Windows). It does not pass the key to the browser program: it gives it a one-time address on a loopback port, which redirects to the link, so the key is in no argument of any process. It prints `opened http://127.0.0.1:7181`, with `--json` `{"opened": true, "url": "<base>"}`. When no opener is found it prints the link and `{"opened": false, "url": "<link>"}`.

Over HTTP:

| Request | Answer |
|---|---|
| any except `/files/`, no key and no cookie, or a wrong key | `401` with the sign-in screen: a short page that says `run: op page link --open`, and a `Sign in with passkey` button in a secure context (`http://localhost:<port>` or https); a tap on a host the page does not allow is told `use http://localhost:<port>` |
| `POST /signin/options`, `POST /signin/finish`, at `http://localhost:<port>` | the passkey ceremony (docs/PROTOCOL.md); on success `200` and the cookie `op_page_s` (`HttpOnly`, `SameSite=Strict`, path `/`, a year, valid after a node restart). Another `Host`: `403` |
| `GET /device/<token>`, `POST /device/<token>/options`, `POST /device/<token>/finish`, on a host the page serves, no key and no cookie | the one-time device link (docs/PROTOCOL.md, `passkey.add`): the token is the credential, it works once for 10 minutes, and a finish stores a passkey for the link's host and sets no cookie. A wrong or spent token gets `410` on options and `400` on finish |
| any except `/files/`, with `?key=<key>` | the cookie `op_page` (a value derived from the key, not the key itself; the one exception is the signed-in manifest, whose `start_url` carries the key; `HttpOnly`, `SameSite=Strict`, `Secure` when the base is https, path `/`, a year) and `302` to the same path without the key |
| `GET /` with the cookie | `200`, the page, cached like a static file (below) |
| `GET /static/manifest.webmanifest`, signed in | `200`, `application/manifest+json`, `Cache-Control: no-store`; `start_url` is `/?key=<key>` so the home-screen icon signs in by itself (on HTTPS, with a passkey enrolled, it carries no key and the icon opens the sign-in screen); the key is not logged. `op page link --new` ends an icon made with the old key |
| `GET /static/<file>` with the cookie | the file, with `ETag`, `Cache-Control: private, no-cache` and `Vary: Accept-Encoding`; `304` and no body when `If-None-Match` matches; gzip when `Accept-Encoding` allows it |
| `GET /ws` with the cookie | the WebSocket, when `Origin` has the request's own host; else `403` |
| `GET` or `HEAD /mockups/<token>/<slug>/<path>`, no key and no cookie | a file of an open mockup (see `op page mockup`): the token is the credential and the cookie is not read. `401` for a malformed, unknown, expired or revoked token; `404` for another slug, a refused path or a missing file; `413` over 5 MiB; `405` for any other method. Every answer carries the mockup policy and `Cache-Control: no-store`, and none sets a cookie |
| `GET /files/<token>/<name>`, signed in | the file of an open file pane (see `op page open`), read from its node. The page sign-in check comes first (a request that is not signed in gets a plain-text `401` with the file headers below, no sign-in screen, no cookie and no redirect; signing in with a page key on this route is refused the same way, so `?key=` never sets a cookie here, while a session already signed in still reaches the file handler); the token (32 hex, one per pane, 1 hour, ended by Reload or close) is also required: `401` for a malformed, unknown, expired or closed token; `404` for another name; `403`, `404`, `413` (over 25 MiB) or `502` when the node refuses or cannot be reached; `405` for any method but `GET`. A `.pdf` or image is served with its own type; every other file, `.html`, `.htm` and `.xml` included, is `text/plain; charset=utf-8`. Every answer carries `X-Content-Type-Options: nosniff`, `Cache-Control: no-store`, `Referrer-Policy: no-referrer` and `Content-Security-Policy: sandbox; default-src 'none'; script-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'` (a PDF drops `sandbox` and allows `object-src 'self'`) |

| `GET /themes/`, signed in | `200` `{"themes":[...]}` sorted by id, never null; `Cache-Control: no-store` |
| `POST /themes/`, signed in, `Origin` the page's own | the body is a theme pack zip (≤ 4 MiB); `200` `{"theme":{...}}`; a refused pack is `400` (`413` over the size) `{"error":"theme pack refused: <reason>"}`; another origin or none is `403`; `no-store` |
| `DELETE /themes/<id>`, signed in, `Origin` the page's own | `204`; an unknown id `404`; another origin or none `403` |
| `GET /themes/<id>/fonts/<file>`, signed in | the font as `font/woff2`, `Cache-Control: private, no-cache` |
| `GET /themes/<id>/backdrop.html`, signed in | the pack's backdrop as `text/html; charset=utf-8`, `Cache-Control: no-store`, with a `Content-Security-Policy` that starts `sandbox allow-scripts;` and sets `default-src 'none'` and `connect-src 'none'` |

Every other path or method under `/themes/` (a `HEAD`, a trailing or doubled slash, `theme.json`) is `404`; a request that is not signed in gets the sign-in screen as for any page route.

**Paired apps and direct `tag:op-human` devices.** On the chief's tailnet HTTPS listener, a non-shared device tagged exactly `tag:op-human` with hostname `human-<label>` and a stable node ID is admitted directly to `/ws` (with the usual `Origin` check), page HTTP endpoints and `POST /app/asks/<id>/yes` without a passkey cookie, `Op-Device`/`Op-Device-Key` headers or an approve key. So is a non-shared untagged device with a stable node ID, hostname `human-<label>` and the node's `owner_login` as its login (none when `owner_login` is empty). Ordinary asks and `terminal.take` succeed; an `approve` yes on the device's `/ws` also approves a release-grant ask, while `POST /app/asks/<id>/yes` still answers 409 for one. A native client that does not use direct `tag:op-human` admission pairs once through the page's login flow and then holds its own device key. `op page apps` lists the paired apps, one line each: `<id>  <label>  <device>  created <YYYY-MM-DD>`, then each push registration: `<id>  <label>  <device>  push <env>  registered <YYYY-MM-DD>` (never the token), or `no paired apps` when both are empty (exit 0); `--json` gives `{"apps":[{"id","label","device","node_id","created_at"}],"push":[{"id","label","device","node_id","env","created_at"}]}`. A device registers with `PUT /app/push` and removes itself with `DELETE /app/push` (see Apple push under `op notify`). `op page apps rm <id>` takes an app id or a push id and prints `removed <id>`; for a paired app it also drops the push registration made from that app's tailnet node, closes that app's open sockets and ends its key at once: the next `/ws` with it answers `401 {"error":"device not paired"}`. Both are chief-only on the local socket (a tailnet caller gets `forbidden`), and removing is not on the sensitive list. The records are in `~/.op/authz/app-devices.json` (mode 0600; the key is kept as a SHA-256 hash). On the tailnet HTTPS listener, `POST /app/pair` from a device the tailnet sign-in rule admits answers `{"flow","code","url","expires_at","label"}`; the owner taps the passkey at `url`; `GET /app/pair/<flow>` then waits up to 25 seconds and answers `{"state":"paired","device_id","device_key","label"}` once, to the same device. `/ws` takes the headers `Op-Device` and `Op-Device-Key` in place of the cookie, with the usual `Origin` check. The pairing body may carry `{"approve_pub":"<base64url 65-byte P-256 point>"}`, the app's approve key, kept only when the tap completes the pairing. With it the app answers yes to a pending ask with `POST /app/asks/<id>/yes` and its device headers ([PROTOCOL.md, page.apps.rm](PROTOCOL.md#pageappsrm)); a release grant still needs the passkey, and `rm` revokes the approve key with the device.

**Caching and compression.** A static file (the page, its scripts, styles and icons) holds no key. The server sends it with a strong `ETag`, a hash of its bytes, so the tag changes only when the file changes, and with `Cache-Control: private, no-cache`: only the browser that fetched it keeps it, and it asks again before each use. A request with a matching `If-None-Match` gets `304` and no body, so a refresh with nothing changed downloads no file. The sign-in check runs first, so a request with no cookie gets `401`, never `304`. `.html`, `.js`, `.mjs` and `.css` files are also sent gzip-compressed (`Content-Encoding: gzip`, `Vary: Accept-Encoding`) to a client that sends `Accept-Encoding: gzip`; `xterm.mjs` drops from 344,970 to 88,009 bytes. The compressed form has its own `ETag` (`-gzip` after the hash). The server compresses each built-in file once, and has no brotli: the Go standard library cannot encode it. A new build changes the `ETag` of each file that changed. With `OP_PAGE_DIR` the server reads and hashes the file on every request, so an edit shows on the next refresh. Every sign-in answer (`401`, the `302` that sets the cookie) and the manifest stay `Cache-Control: no-store`. The terminal library loads only when a terminal pane first opens.

Every response sends `Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; media-src 'self' blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; frame-src <scheme>://<Host>/mockups/ <scheme>://<Host>/files/ <scheme>://<Host>/themes/; object-src 'none'` and `Referrer-Policy: no-referrer`. `frame-src` is the path source of the request's own scheme and `Host`, so the page can frame a mockup, a PDF file pane or a theme pack's backdrop and nothing else; the mockup, file and backdrop responses carry their own stricter policies in place of this default; a `Host` with a character outside `[A-Za-z0-9.:\[\]-]` gets `'none'`. `style-src` carries `'unsafe-inline'` for one reason: xterm.js, which draws the Terminal view, builds `<style>` elements at run time (theme colours, cell size, scrollbar), and under `style-src 'self'` the browser blocks them. `script-src 'self'` is unchanged, and the page inserts no terminal output as markup. The four directives after `frame-ancestors` have no fallback to `default-src` or would fall back to `'self'`; the page uses no `<base>` or object, its only frames are mockups, PDF file panes and theme pack backdrops, and its forms never submit. No log line holds the key or a query string.

**Markdown on the page.** The page draws an agent's reply as formatted text. It draws headings (six sizes), paragraphs, `**bold**`, `*italic*`, `~~strikethrough~~`, inline code, fenced code blocks with the language as a label, bullet, numbered, nested and task lists, block quotes, horizontal rules, tables, links and line breaks. A table needs a header row and a delimiter row with the same number of cells; without both it stays a paragraph. An unclosed code fence draws to the end of the text. A bare URL stays plain text. Each reply has a Source button that switches between the formatted text and the original text (on a phone, tap a reply to show it). Each code block and table has a Copy button; it copies what the screen shows, a table as Markdown. A ```` ```mermaid ```` fence draws as a diagram, wide ones scroll sideways; its Copy copies the fence's source, and a fence mermaid cannot draw stays a code block. A diagram's external links and resources (outside addresses, images) are dropped; a link to a `#` fragment of the same diagram is kept. A code block copies the text of the whole block as drawn, line breaks included, and never the label or button of a block inside it; a table cell copies its text with a space between its blocks. Links open in a new tab with `noopener`.

**Issue links on the page.** In messages, opened Pulse posts and participant rows, `project#N` (the name matches in any case) opens issue N in the named project's GitHub repository, or work item N in its Azure DevOps project (`https://[username@]dev.azure.com/<org>/<project>/_git/<repo>` sources only; the link drops `username@` and keeps percent-encoding in the org and project as written). `operator-chief#N` uses the chief checkout's origin unless a project has that name. A bare `#N` uses the session's project, then its topic's project if the session has none. In the chief pane it uses the thread's topic project. General and panes without a project use the chief checkout's origin. Where a bare `#N` opens an Azure DevOps work item, `AB#N` does the same unless a project is named `ab`, and `PR #N` and `pull request #N` stay plain text. The issue in a topic's header and in the topics tree opens the same way. References without a known issue address stay plain text, as do references inside rendered code, URLs or existing links.

**HTML in a reply.** HTML is drawn only from an allowlist: text formatting, lists, tables, `details` and `summary`, and `a`. Links open only for absolute `http` and `https` addresses; other links (relative, `mailto:`, `javascript:`, `data:`) show their text unlinked. Images never load: a Markdown image draws as a link to its address, and an `<img>` shows as source. `details` and `summary` inside code and table cells show their text without folding. Scripts, styles, forms, frames, `id`, `style` and event attributes are never drawn; `class` is drawn only as `language-*` on code and `imglink` on the label of an image. A closing tag with no drawn opener shows as source. An HTML block that has anything the policy removes draws whole, as source text. Text over 32,768 characters, or nested too deeply, or with too many elements, draws as plain text. So does a reply when markdown-it or DOMPurify fail to load; when mermaid fails to load, its fences stay code blocks. `op peek`, `op logs` and the journal show the original text.

**Vendored libraries.** The page loads `markdown-it` (MIT) and `DOMPurify` (Apache-2.0) from `/static/markdown/`, unedited. It loads `mermaid` (MIT, `mermaid.min.js`) from there too, only when a reply or Markdown file holds a mermaid fence; `LICENSE-mermaid` and `NOTICES-mermaid` are its licence and third-party notices. `internal/page/static/markdown/VERSION` holds each version, its registry address, its integrity value and the SHA-256 of each file. The licences sit beside them. `internal/page/static/markdown.js` holds the policy.

The WebSocket carries text frames, each one JSON object. A request is `{"id", "node", "method", "params"}`; `node` is `local` by default. An answer is `{"id", "result"}` or `{"id", "error": {"code", "message"}}`, and a stream sends `{"id", "event"}` frames before its `result`. A frame may also carry `"trace"` (the page sends a 16-hex id on each action); it becomes the trace of the request at the node, else the page mints one, and the page's log has a line `page <method> <node>` under it for each action, except a project start and a project create, whose lines are `page project.start <node> <project>` and `page project.put <node> <project>`. The page passes on only `ps`, `transcript`, `events`, `changes`, `send`, `slash`, `answer`, `stop`, `cancel`, `resume`, `terminal`, `attach`, `clear`, `kill`, `rename`, `start`, `tools`, `image`, `asset`, `refusals`, `asks`, `approve`, `project.ls`, `project.put`, `topic.ls`, `topic.log`, `topic.new`, `topic.done`, `topic.reopen`, `goal.ls`, `schedule.ls`, `schedule.rm`, `service.list`, `service.submit`, `service.put`, `service.result` and `service.cancel` (`internal/page/relay.go`), with the protocol's params, as the operator of this node (`goal.ls` is relayed only to `local` with `{}` params; `goal.add`, `goal.done`, `goal.rm` and non-local `goal.ls` are `forbidden`; `schedule.ls` (`{}` or `{"name"}`) and `schedule.rm` (`{"name"}`) are relayed only to `local`, and `schedule.add`, `schedule.run` and a non-local `schedule.ls` or `schedule.rm` are `forbidden`; the page rebuilds each frame from the node's own params type, so a key outside it never reaches the node; an absent or null `params` is forwarded as is; a `resume` loses any browser-supplied `secrets` param; the relay may add server-side host bindings); a `start` from the page has exactly `{"project": <name>}` or exactly `{"dir": <string>, "tool": {"name": <string>}}`: any other key, at the top or inside `tool`, both forms together, and a project name that fails the project name rule are `bad_params` (`start from the page takes only project, or dir and tool.name; "<key>" is not one`, hint `op start <node> <tool> --dir <dir> takes the rest`), the page dials nothing, and the page sends the node a fresh object, never the browser's; a local project start goes to the node as `project.start` with `{"name"}` and the page logs it as `page project.start <node> <project>` (`page.project.start`, under the frame's trace, with the error code only on a refusal) (`project.rm` and a direct `project.start` frame are `forbidden`); a `project.put` from the page is exactly `{"project": {"name", "dir", "tool"}, "create": true}`, rebuilt by the page as a fresh object, and any other key, a `create` that is not `true`, or a project that fails validation is `bad_params` (hint `op project create <name> --dir <dir> --tool <tool> takes the rest`); the page logs it as `page project.put <node> <project>` (`page.project.put`, error code only on a refusal); a browser `start` frame never carries `message`, `model`, `role`, `secrets`, `tool.path`, `tool.args` or environment; the node checks the rest (the tool by name in its own record, `dir` absolute on its OS and an existing folder), and a session so started is a worker; the page's log has `page start <node>` (`page.session.start`) under the frame's trace, and the node logs `session.start` under the same trace; a `trace` that is not 1 to 32 lowercase hex characters is replaced by a minted one; `nodes` the page answers itself, and with params `{"follow": true}` it is a stream: the first event is `{"nodes": [...], "assistant_project": "<project>"}`, the current list, and a later event follows only when the list differs from the last one sent (a node joins, leaves or flips `online`); `follow` that is not a boolean is `bad_params`, and a second `follow` on one socket is `bad_params` (`already following`). The page follows one `changes` stream per online node and the `nodes` stream, and sends nothing while idle; its 10-second tick asks only for what no live stream covers (unreachable nodes, a node without `changes`, and the node list when `nodes` does not follow); any other method gets `forbidden`. `nodes` gives `{"nodes": [{"name", "kind", "os", "online", "last_seen", "roles", "parent"}], "assistant_project": "<project>"}`, and each follow event has the same shape. `assistant_project` is this node's `op chief set --assistant`, read from its own `chief.json` each time an answer or event is built, and `""` when none is recorded (a peer's page answers its own); a change alone sends no event. This node is `local`, kind `local`, online, and is first; the peers follow sorted by name. A tailnet peer has the `os` and `last_seen` that `mesh.peers` gives, and the `kind` of the host of that name in `hosts.json` (`container`, `vm`, `node`), else `node`. A `container` node also has `parent`, the name of this node (the host its container runs on; absent for any other kind). An offline peer has `online` false and its `last_seen`. The page Nodes list applies the same one-hour filter as `op node ls`.

**The Terminal view.** A session of a terminal tool opens in the page as a Terminal view in place of the chat: xterm.js
(vendored under `/static/xterm/`, loaded when a view first opens) draws the node's `terminal` stream. It has no send box
and no answer buttons; a pending question shows its text and "Answer in the terminal". On `attached`, the browser sends
`take` automatically so input is enabled without stealing focus; focusing the terminal delivers keys directly, while
`connecting`, `exited` and `error` drop keys and xterm query responses. The pane tells the node its columns and rows once its movement settles, and counts as a viewer in the smallest-viewer rule, input or not; a tile, a hidden pane and a background tab do not count. `op attach` still counts, and the smaller size wins: the page then draws the smaller grid centred in its pane. The pane shows `Exited (code 3)` when the tool exits by itself, and `Exited` when `op stop`, `op kill` or a node stop ends it
(the node's message is its tooltip). A pane opened on a session that had already ended shows `Exited` with no code. The page
never sets `document.title` from the tool's output, has no clipboard (OSC 52) handler, an OSC 8 link does nothing, and a plain http(s) URL in the output opens in a new tab with `noopener`.
On a Mac, Option-drag selects when the tool's mouse reporting is on.
**Project picker.** The `+` button on a node row opens one popup and calls `tools` on the selected node and `project.ls` on `local`. The popup has two sections. **Projects** holds a search box that filters by name, and one card per project (its name, tool and folder, and a `VM` badge when the project's isolation is `vm`, and a `host`, `container` or `vm` badge when the project sets its workers); the first project card is selected. The local picker lists unscoped projects and projects scoped to this node's tailnet name whose `allowed_hosts` is empty or includes `local`, and adds a `New project…` card at the end. A peer picker lists projects scoped to that peer (with or without a Git source) and unscoped projects with a Git source, filtered to projects whose `allowed_hosts` is empty or includes that peer's host (a container host checks its parent), and offers no `New project…` card because a tailnet carrier cannot edit a project. **Or just a folder** holds the tool chips and the folder field of the New session form below. **Start** names the selection (`Start <project>`) and sends `start` with `{"project": "<name>"}`, then opens the session's pane. For a local start, the node takes the tool, folder and secrets from its own record. For a peer start, the relay sends the folder, tool and optional Git source from the local registry. The relay reads the peer's worker mode (`node.stats {}`; absent means `host`) and takes the stronger of the peer's mode and the project's `workers` setting: when contained, a Git-backed project starts in a container on a peer that speaks protocol 7 or later with the project's bindings and a tailnet join key (requiring passkey sign-in when the project has bindings). A page folder Start on a contained peer sends no host-bound secrets. On a host peer, a project with host or unset worker mode that has secret bindings goes to the peer as `project.start` (the peer resolves its bindings from its chief-pulled copy and gets no host-row secret; an unpinned peer fails with `could not start project <name>`); a project with no bindings starts without bindings. `New project…` asks for a name, a folder and a tool, sends `project.put` with `{"project": {"name", "dir", "tool"}, "create": true}`, and on success the new project appears selected in the list; the page never starts it on create, `Start` does. A refusal shows the node's message and hint inline. A close path (Cancel, X, Escape or a tap on the backdrop) closes the popup only; if a start is in flight, the node already holds the request, so that session still starts and opens its pane. A refusal of a project start shows the node's code with the relay's message `could not start project <name>` and hint `run on that machine: op project show <name>`, with fixed worker runtime, image and configuration refusals and worker-limit refusals shown directly; a refused `resume` with code `bad_params`, `not_found` or `failed` (a project session binds its secrets again) shows `could not resume <session>` and `run on that machine: op resume <session>` the same way, and any other resume refusal keeps the node's text; a refusal that is about the connection or the caller's rights keeps the node's text. The page's `project.ls` answer holds an optional top-level `node` (this node's tailnet name) and per-project `name`, `dir` and `tool`, plus `git: true` for a Git source, `isolation: vm` for a VM project, `workers` for an explicit worker mode, `node` for a node-scoped project and `allowed_hosts` when set. The relay keeps the Git URL and branch server-side. When no projects match the peer or the list request fails, a peer picker opens on **Or just a folder**. When the local list is empty, the local picker shows the `New project…` card with no search box. Bindings and secrets stay with `op project create|set|launch`; the page's scripts, storage and `data-` attributes never hold a binding, a secret name or a variable name.

Tools on a node are read and set with `op tool ls|show|config`; the page has no Tools view.

**Worker kind.** A worker row in the Nodes list shows `container` or `vm` (the page's `nodes` answer carries it as `runtime_kind`), by the rule of [`op node ls`](#op-node-ls); a worker whose node names none shows `container`. The local node's row in that answer also carries `op_version`, the running build's version, which a report names.

**New session.** Each node in the Nodes list has a `+` button. The Or just a folder section of the popup (alone, with no projects) calls `tools` on that node, lists the built-in `shell` alongside the recorded tools (a terminal tool, including `shell`, carries a terminal chip; a built-in name with no record is not offered), shows one choice per configuration of the chosen tool with its default preselected and the names of the secrets it binds, and asks for a folder, prefilled with the node's home. **Start** sends `start` with `tool: {name, config}`, and the session's `ps` row carries that `config`; a session with a configuration is labelled `pi · anthropic` on its row, pane header chip, detail and status tile, and one without keeps the tool name; on success the session opens in its own pane, and a terminal tool shows the Terminal view. A refusal shows the node's message and hint inline. Names, models and roles stay with `op start` and the chief. The page cannot resume a terminal session, and `terminal` of a session that is not a terminal session answers `failed`
with the hint `op attach local/<name>`.

Remote folder Start and Resume with host-bound secrets require a passkey-signed page session. A legacy page key alone is refused: `sign in with the passkey to use this host's bound secrets`, hint `sign in with the passkey at /signin to act`. The page server reads current bindings on each launch and sends them inline for that session only; the browser never receives the values. The target's held set and `secrets_not_held` stay unchanged. A local folder Start gets the `local` bindings with no passkey; project Start retains its existing rules.

**Sending a message.** An ended chat session keeps its box enabled: Send resumes the session first (for the PM of a done topic on this node, reopens the topic), then delivers the message; its box reads `Reply to continue...`. An ended terminal (`This session has ended`) and an unreachable node keep the box disabled. Send empties the box at once and adds the message to the end of the chat in italics, muted, marked `sending`, before the node has answered. The mark is a word as well as the style. It is the page's own copy, kept in memory: a page on the same session shows the message only when the session has it. When the session writes the message to its transcript, the italic copy gives way to the real entry in the same place, with the same images; the page matches on the text, the image count and the order sent, so two identical messages each match once. The italic copy also gives way when the node's topic log holds the message, matched on the send's message id. The mark changes to `queued` when the node held the message: the session was busy, or `attached` and the message waits for the detach (the `op send` exit 12). The mark changes to `processing` when the node handed the message to an idle session, and stays until the transcript (or the topic log) has the message. A message the node refuses turns red with `failed`, the node's reason and two buttons. **Retry** sends the same text and images again. **Edit** removes the entry and puts the text back in the box, ahead of any draft, and the images too when the box holds none; else a line says they were not restored. A message with no answer in 30 seconds (the page counts on its one-second clock) shows `failed` and `no answer from <node>`; the call stays open, and a late answer moves the entry on. A dropped connection shows `failed` and `connection lost`. Either may still match a late transcript entry, so the node's copy replaces the red one and nothing shows twice. A refused message never matches. A line that starts with `/` is sent to the tool as typed, with its spacing, and shows a pending entry like any message; a Codex session, or an `agy` session for a command agy answers itself, refuses it and the entry turns `failed` with the node's reason. The tool's own echo of a bare slash line shows as `unverified`, because the node cannot say who sent it; the verified sender stays in the message event. There is no "Sent to" toast. Reloading the page drops pending entries; the text of a message the node had not answered returns to the box (browser `sessionStorage` key `op-page-unsent`, images not kept) under the note "Not confirmed sent before the page reloaded. Check the transcript before sending again." Text typed in the box and not sent is kept per session in the browser's `localStorage` key `op-page-drafts` until it is sent or the box is emptied, so it survives a reload; a send clears it only when no other tab has stored a newer draft for that session. If the node had the message, its entry shows in the chat from the transcript. While the session is `attached` (its Terminal view open in another window, or `op attach`), the chat pane's box, +, mic and Send are disabled and the box reads `Terminal session active — switch to Terminal view`; they come back by themselves, with the draft, when the session leaves `attached`.

A busy or stalled session's pane head (a phone) or status bar (wide) holds one button, Cancel: one tap sends `cancel` with `wait:false` and the session stays running; the head then reads `idle · cancelled` (wide: `idle · last turn cancelled`) until the next turn starts, and the transcript shows the two cancel markers. When the `ps` row carries `cancel` (the tool has not answered after 10 seconds), every page shows the notice `Cancel sent; the tool has not stopped yet` and End session in place of Cancel, which sends `stop` on one tap. An idle, needs-you, starting, attached or terminal session shows no such button, and an ended agent session shows none: its box reads `Reply to continue...` and Send resumes it. The ✕ of a pane (⋯ on the chief of staff) opens a menu: Close pane, End session (`stop`) and Delete session (`kill`, or `clear` for an ended terminal session); End session ends it on one tap, Delete session needs a second tap within 3 seconds, and the chief's menu holds End session and Delete session. The page logs a cancel as `page.cancel`.

An ended terminal session is cleared from the menu's Delete session: two taps send `clear`, and the node moves the folder to `~/.op/trash`, as `op kill` does. The Nodes list ends with an `n ended · Clear` strip while an ended terminal
session sits on a reachable node; one tap on Clear clears each such session on its own node. A refusal shows the node's message and hint. Ended agent sessions stay, since `op resume` brings them back. A running session is never cleared.

The page relays `terminal` as a byte stream over its WebSocket, text frames only, bytes as base64. The browser opens it with
`{"id", "node", "method": "terminal", "params": {"name"}}`; the page sends the stream's trace to the node in the open
params, so the `viewer` events of the view carry it. The node's frames come back as `{"id", "data": "<base64>"}` (the ring,
then live output), `{"id", "event": {"kind": "attached", "cols", "rows", "input": false}}`, `{"kind": "size", "cols", "rows"}` and
`{"kind": "input", "on": true|false}`, and the stream ends with `{"id", "result"}` (the tool's exit: `state`, `reason`,
`exit_code`), `{"id", "error"}` or `{"id", "end": true}`. The browser sends `{"id", "type": "data", "data": "<base64 keys>"}` (at most
64 KiB raw per frame; it reaches the tool only while input is on), `{"id", "type": "control", "control": {"kind": "take"|"release"|"detach"|"resize"|"unsize"}}`
and `{"id", "type": "end"}`; any other control kind is dropped. A `take` and a `release` each log a line `page terminal take|release <node>`.

Workspace layout: with no session, mockup or file open beside the chief of staff,
the chief fills the available width beside Overview, with no empty pane.
Opening a session from Nodes restores the split layout; closing the last
open session returns the chief to full width if no mockup or file remains open.
When the chief is unavailable, its unavailable pane takes the same space.

Resizing panes: a gutter, 6 px wide or tall, sits between each pair of sibling panes in a row or column split. Drag it with a mouse, a finger or a pen, or focus it and press the arrow keys (16 px, 64 px with Shift). Double-click resets that split to equal sizes. A drag stops when either neighbour reaches the smallest usable pane (200 by 130 px), so it never collapses a pane to a tile; the other panes in the split keep their sizes, and a split inside a split leaves its parent as it was. The gutter has `role="separator"` and `aria-valuenow`, the first neighbour's share of the pair as a whole number from 0 to 100. A phone layout, which stacks panes, has no gutters. The sizes are kept in the browser's `localStorage` key `op-page-sizes` (open panes are in `op-page-open`, and the chat sessions switched to Terminal view in `op-page-term`, which a reload restores once the node reports them live), as ratios per split and per set of panes under it: when a pane opens, closes or zooms away from a split, that split goes back to equal sizes. A drag ends by repainting every Terminal view and sending each terminal's new size to its node once.

Swapping panes: drag a session, file or mockup pane's header (a wide page shows a grip at its left), or its tile when it is collapsed, more than 6 px onto another session, file or mockup pane, and the two trade places. A small move is a click, and a double-click on a header, away from the title, still zooms. Esc, or a drop anywhere else (a gutter, outside the workspace, the same pane), cancels and changes nothing. The chief of staff and Overview panes neither move nor take a drop. To swap with the keyboard, focus a session pane's header (or tile) and press Alt+Up or Alt+Down: it swaps with the previous or next session pane in order and keeps focus. Each place keeps its size, and the same panes stay open. The session order is the browser's `localStorage` key `op-page-open`, so a swap is per browser and survives a reload; a file or mockup pane keeps its swapped place in memory only, and after a reload it goes back after the sessions. Alt+Up and Alt+Down move session panes only, and dragging a file or mockup pane out of the Mac app's window opens no window. A phone layout, which stacks panes, has no drag handles and no swap.

Renaming: tap ⋯ in a session pane head and choose Rename; an edit box opens in place of the title. Enter saves and Esc cancels. A tap or drag on the title never opens the box. The chief of staff pane keeps its fixed title and has no rename. `op rename` and `/name` do the same from the shell and the message box.

Session keys: in the single-pane view (a narrow screen showing one session), `Ctrl+,` shows the previous session card and `Ctrl+.` the next, as the ‹ and › buttons do, and `Ctrl+/` goes up to the list of all sessions, or back to Triage or Mesh when the session was opened there. They work while the message box has focus, and the cursor stays in the box. They do nothing in the multi-pane view, while an IME composition is open, while a live terminal view has focus, at the first session (`Ctrl+,`) or the last (`Ctrl+.`; the page does not wrap), or when Shift, Alt or Cmd is held too. The tooltips of the ‹ and › buttons and of "‹ Sessions" (whose tooltip reads "All sessions") show the key. To change a key, open **Settings**, then **Help**, then **Keys…** on a wide screen, or **Settings**, then **Step keys** on a phone. Press the key's button, then press Ctrl with one character key; Esc cancels, and **Reset** restores the defaults. A key already in use by another action is refused. The keys are the browser's `localStorage` key `op-page-keys`, for example `{"prev":",","next":".","up":"/"}`, one character each, so a change is per browser and survives a reload; a missing, malformed or clashing value gives the defaults.

Running: a chip in the top bar shows work outside any agent's turn: `2 running 1 overdue`, where running counts the `run` rows still going and the declared waits, and overdue the waits whose time has passed. With only ended runs it reads `1 finished`, and with nothing it is hidden. On a phone it shows the dots and numbers only. A tap opens the list (a bottom sheet on a phone), grouped Overdue, Running, Waiting on and Finished, oldest first; each row gives the command or the declared text, its age, and the session's title and `<node>/<name>`, and a tap opens that session. A session that has ended or whose node is unreachable is left out. The list follows the nodes' `tick`, so it can lag a start or an end by one tick.

Workspace modes: the top bar switches between **Workspace**, **Triage** (opens on **Needs you**: approvals first, then the items of each open topic, then Other; a session line opens that session and an approval line focuses its Allow/Deny card; **All work** shows the live Needs you, Busy, Idle and Completed columns across online nodes; tap a card to open its session; the choice lasts until a reload) and **Mesh** (nodes with parent nesting, live session chips and a node/topics inspector), kept in memory only (a reload starts in Workspace) and preserving the active backdrop and look settings. In Triage or Mesh, `Esc` returns to Workspace without changing zoom. A Triage card, a Mesh orb or chip, or a Quick Jump session opens that session zoomed in Workspace; Zoom out, `Esc`, a double-click on its header, "‹ Sessions" or `Ctrl+/` then returns to the mode it was opened from, on Triage the view it was opened from (Workspace when opened from Workspace). A mode switch or a click on a Workspace crumb forgets that mode. `Ctrl+K` (or `⌘K` on a Mac) opens **Quick Jump** to filter modes, nodes and sessions by case-insensitive substring; `Enter` or a tap switches mode, selects a node in Mesh, or opens a session zoomed in Workspace, and `Esc` closes it. `Ctrl+K` yields while a live terminal has focus or when a step key is bound to `k`; `⌘K` still opens.

A topic's lead (PM) is an ordinary worker session and opens in the normal worker window, with its own context and history, like any other session; the page has no topic pane. Tap an open topic title in Nodes, tap its Needs you row, or create one with `+`, and the lead's window opens (on a phone, as a card in the deck). An open topic with no PM has no page view: tapping it says so and names `op topic log <id>`. A closed topic row opens its PM; a message sent from its box reopens the topic and resumes the PM. With no PM, or when the PM is gone from the page, the row opens the topic's newest ended member session instead, a message sent there resumes only that session and the topic stays closed, and the page never creates a PM; with no member session on the page it says so and names the CLI log. Their history stays readable with the CLI. The page keeps no `localStorage` key for open topics.

Page settings: the gear in the header opens the Settings panel (a bottom sheet on a phone). The look is the browser's `localStorage` key `op-page-prefs`, for example `{"theme":"dark","size":"xlarge","density":"compact","font":"Iowan Old Style"}`; the page applies it before first paint, and a value it cannot use is ignored. Which fold rows start open is the key `op-page-fold`, for example `{"expand":["inbound"]}`. **Reset to defaults** removes both keys. The key `pack` names the chosen theme pack, for example `{"pack":"matrix"}`; a pack that is not installed shows the built-in look. **Theme pack** in Settings imports, chooses and removes packs; a pack is installed on the chief and shared by every browser, and only a signed-in page request from the page's own origin installs or removes one. A pack is a zip with the files at its root: `theme.json` (≤ 64 KiB, required), `backdrop.html` (≤ 512 KiB, one self-contained file), and up to four `fonts/<name>.woff2` (name `^[A-Za-z0-9._-]{1,64}\.woff2$`, ≤ 1 MiB each, the bytes start `wOF2`; a fifth font file refuses the pack even if the manifest names none of them); any other file refuses the pack, and the upload is ≤ 4 MiB. `theme.json` holds `id` (`a-z0-9-`, 1-32), `name` (1-64), `base` (`light` or `dark`; choosing the pack sets Theme to it), optional `author` (≤ 64 characters), `version` (≤ 32) and `description` (≤ 120, shown on the pack card), `tokens`, `fonts` (`[{"family":"Acme Sans","file":"fonts/acme.woff2"}]`) and `backdrop` (`"backdrop.html"`). The pref key `backdrop` is `pack` (default: the chosen pack's backdrop if it has one), `none` or `custom` (the saved image). `tokens` takes only these names: `--bg --surface --sunk --line --fg --muted --accent --focus --on-accent --code --role-chief --role-lead --role-worker --idle --busy --needs --stalled --ended --sans --mono --glass-tint --glass-blur --pane-radius --pane-border --pane-shadow`; a value is 1-120 of letters, digits and `#%.,()+- ` and may not hold `url(`, `image(`, `image-set(`, `element(` or `expression`. The backdrop runs in a sandboxed frame with no network: it gets `{"op":"theme","dark":bool,"accent":"#rrggbb","state":"running|paused|off"}` by `postMessage` and may post `{"op":"ready"}` to the parent. Importing an id that is already installed replaces that pack. Pack one with `cd samples/themes/matrix && zip -r ../matrix.optheme .`; the folder holds six samples (matrix, bokeh, oxblood, topo, aurora, obsidian). A refused import shows `theme pack refused: <reason>` under the row. Help (the Help row under Settings) shows the keys now set in `op-page-keys`. Its Threads tab explains chief threads and topics, unread counts, replies and drafts, phone navigation, and direct messages.

Topics in the chief pane: the chief's `ps` row always carries a `topic` key and the chief pane shows one conversation. Below 640 px a card other than the chief's reads `Direct to <agent>` with a note that the chief does not see direct messages unless the agent reports them. The Overview pane combines Status, Nodes and Usage under small-caps labels and thin top dividers. The Status section holds the counts and the Needs you strip directly above Nodes. Open and closed topics live in the Nodes section. `op send <worker> --topic <id>` reopens a closed topic. Each session window, the lead's included, reads only its own transcript. An open legacy topic with no PM has no page view; a closed one opens its newest ended member (see the Closed row below). Aggregate messages, worker replies, tools and events remain readable with `op topic log <id>`; they are never merged into session windows. The page refreshes `topic.ls` as sessions change and on its backstop. The Nodes section has a `By node | By topic | Goals` switch, By topic by default, and a compact `+` button (`aria-label="New topic"`) on the right; the choice is per device (`localStorage` key `op-page-tree`, `node`, `topic` or `goals`; which rows are expanded is in `op-page-tree-open`). Goals is a read-only list of this node's active goals from `goal.ls` (oldest first: id, full wrapped text and creation age, or `No active goals` when empty), with an active count badge on the `Goals` button when non-empty; it hides `+` and refreshes on chief updates, tab switches and a 10-second backstop. The message box height is `op-page-box`, one value for every session, and the items dismissed from the needs list on this device are `op-page-needs-dismissed` (the newest 100). By topic ranks open topics by state (`needs-you`, `stalled`, `busy`, `idle`, `exited`) then newest message, rendering each as a three-line row: line 1 has the state dot, single-line ellipsized title (full title in `title`), optional unread count (cleared by tapping the title), and idle age; line 2 has the issue link (when `issue` is set), PM state and labelled worker summary; line 3 has the monospace last line, or `Asks you:` with an `Answer` button when waiting on the owner or a member asked a question (tapping `Answer` opens the asking session, or the PM). Tapping the row unfolds its `Open` and `Mark done` buttons and its member sessions (with dot, role/title/node, state and age, and monospace last line); tapping the title opens the PM without unfolding. A topic's members are the sessions its `topic.ls` record lists, the topic's PM, and every session whose `ps` row carries the topic's id, on any node. Below open topics, `No topic · N sessions` holds live sessions outside open topics and the chief in a two-line format (dot, ellipsized title, age; `state · node`), and a folded `Closed · N topics` group holds done topics in `This week`, `Last week` and `Older` (Older folded), newest `closed_at` first (a week runs from local Monday 00:00), plus a folded `Ended` sub-group for ended sessions of done topics and ended sessions with no topic, excluding the chief; ended sessions of open topics stay with their topic. Live sessions of done topics stay in `No topic`. The Closed search box narrows them by a case-insensitive part of the title, opens every group with a hit and hides the empty ones and the `Ended` sub-group. A closed topic row opens its PM, or its newest ended session when the PM is gone or there is none (a message sent there resumes that session only, the topic stays closed, and the page creates no PM); with no session on the page it says so and names `op topic log <id>`. The row has no Reopen button. A message sent from the PM's box runs `topic.reopen`, for the signed-in local owner only; a refused reopen leaves the topic as it was. It moves to the open list, nothing is deleted, and it stays open until closed. One tap on `Mark done` runs `topic.done`, which stops the PM and every worker before the topic moves to Closed; when anything of the topic is running, the first tap asks "Stop PM and workers and mark done?" and a second tap runs it, and the button changes its text only, not its colour. The page never closes a topic by itself, and relays both only to its own node. By node lists live sessions first under their nodes, followed by a folded `Completed sessions` block with a count for ended sessions, listed newest first; expand it like the Topics view’s Closed block. Status counts are unchanged.

### `op page counts`

```
op page counts [--days <n>] [--json]
```

Prints how often each screen and feature was used on this node's page and in the native app, summed over the last `--days` days, today included (default 7), highest first: `screen.triage  web  2`. With no rows it prints `no counts`. `--json` gives one row per day, highest first: `{"counts":[{"day":"2026-12-24","client":"web","name":"screen.triage","n":2}]}`.

The names are a fixed list; no title, path or typed text is stored:

- `web` (the page): `screen.pulse`, `screen.workspace`, `screen.triage`, `screen.mesh`, `open.session`, `report`, `search` (Quick Jump), `capture` (Quick Capture).
- `ios` (the native shell): `screen.pulse`, `screen.nodes`, `screen.review`, `screen.thread`, `screen.inspector`, `screen.post`, `screen.activity`, `screen.mockup`, `screen.posting`, `screen.terminal`.

The node keeps the counts in `~/.op/counts.json` (mode 0600) for 90 days, by its own local date. The verb reads that file and needs no running node. A count is a move to a screen, not an app launch: a screen that is already up while the client connects is not counted. A pane that `op page focus` opens does not count as `open.session`.

| Exit | When |
|---|---|
| 0 | printed, `no counts` included |
| 1 | `counts.json` cannot be read |
| 2 | `--days` is not a whole number above zero |

### `op page mockup`

```
op page mockup <slug> [--json]
```

A mockup is a folder of static files that the chief builds to show you a design. It lives in `mockups/<slug>/` in the chief's working folder, the folder `op chief set` recorded. `index.html` is required and is a plain file. The first line of `mockup.md` is the title: leading `#` and spaces are dropped, control characters are dropped, and it is cut to 80 characters on one line. With no title the slug is shown. A slug is `^[a-z0-9][a-z0-9-]{0,62}$`.

`op page mockup <slug>` checks the slug and its `index.html`, then opens a pane on every page that is open on this node, on any device, and prints one of:

- `opened mockup <slug> (<title>) on the page`, when at least one page follows mockups;
- `registered mockup <slug>; no page is open yet: run op page link --open`, when none does. The pane waits and shows when a page opens.

`--json` gives `{"slug", "title", "pane", "viewers"}`; `pane` is `m1`, `m2`, and so on, and `viewers` is the number of pages following mockups. Opening a slug again reuses its pane and makes a new link. At most 8 panes stay open; a ninth closes the oldest. Panes are shared by every page on the node, so closing one on a device closes it on all. A node restart closes every pane. It prints no link or token. `op page` alone prints the sub-verb list; `op page mockup` with no slug exits 2, `missing argument <slug>`.

A mockup runs sandboxed. Its script cannot reach the network, the page, its socket or the terminal, and it has no cookies or storage, so keep its data inline in its files. It loads only its own files, plus `data:` and `blob:` images, media and fonts; a CDN or a web font is blocked. Relative paths work. A link that crosses any symlink, a name that starts with a dot and a file over 5 MiB (`MockupFileCap`) are refused. Nothing here is a setting; the limits are constants in the node (docs/DESIGN.md, "Mockups").

Who may run them: `operator` and `chief` on the node's own socket. A worker exits 13. A caller over the tailnet gets `forbidden`, whatever its stamp; there is no peer relay. The pane's Reload button asks for a fresh link; its close button closes the pane.

| Exit | When |
|---|---|
| 0 | opened or registered |
| 1 | `failed`; the hint `run: op node up --page` when the node does not serve the page |
| 2 | `<slug>` missing or not a valid slug |
| 3 | no chief folder recorded (hint `run: op chief set`); no `index.html` for the slug (hint `put index.html in mockups/<slug>/ in the chief folder`) |
| 13 | a worker |

### `op page open`

```
op page open [<node>:]<path> [--json]
```

Opens a read-only file as a pane on every page that is open on this node, on any device. `<node>` is `local` (the default) or a mesh peer such as `peer`; the file is read in place on that node and never copied. A leading `~` is the home folder of `<node>`, expanded there. A relative path on `local` is read against the working directory of the command. A prefix that holds a `/` or `\`, or one letter before `/` or `\` (a Windows drive), is part of the path, not a node.

The node checks that the path is a regular file the node's account can read, at most 25 MiB, then prints one of:

- `opened <path> on the page` (`opened <node>:<path> on the page` for a peer), when at least one page follows files;
- `registered <path>; no page is open yet: run op page link --open`, when none does.

`--json` gives `{"host", "path", "name", "size", "pane", "viewers"}`; `pane` is `f1`, `f2`, and so on. Opening the same file again reuses its pane and makes a new link. At most 8 file panes stay; a ninth closes the oldest. A node restart closes them all.

The pane shows Markdown formatted (with a Source toggle), code and text with line numbers, images inline and PDFs in the browser's viewer. A binary file shows its size only. The header has Reload, which reads the file again, and a close button that closes the pane on every device.

Who may run it: `operator` and `chief` on the node's own socket. A worker or topic lead exits 13. A caller over the tailnet gets `forbidden`.

| Exit | When |
|---|---|
| 0 | opened or registered |
| 1 | `failed` (not a regular file, over 25 MiB, peer unreachable, no page served; hint `run: op node up --page`); `not_found` |
| 2 | path missing or not usable |
| 13 | a worker or lead |

### `op page focus`

```
op page focus <session> [--json]
```

Chief only. Brings the session's pane to the front on every page that is open on this node: it opens the pane when it is closed. It changes what the page shows and nothing else; it sends nothing to the session and starts nothing. `<session>` is `name`, `local/name` or `<host>/name`. Prints `focused <host>/<name> on the page`, or `no page is open: run op page link --open` when no page follows. `--json` gives `{"session", "viewers"}`. A worker, or an operator who is not the chief, gets `forbidden`. A session that does not exist exits 3 and the error names it.

## `op project`

```
op project create <name> --scope <global|local> [--dir <dir>] --tool <tool> [--node <node>] [--nodes <n>[,<n>...]] [--git-url <url>] [--git-branch <branch>] [--config <name>] [--secret <secret>=env:<VAR>]... [--mode <persistent|ephemeral>] [--host <host>] [--isolation <standard|vm>] [--adapter <a>] [--tool-path <path>] [--json]
op project set <name> [--scope <global|local>] [--dir <dir>] [--tool <tool>] [--node <node>] [--nodes <n>[,<n>...]] [--git-url <url>] [--git-branch <branch>] [--config <name>] [--secret <secret>=env:<VAR>]... [--no-secret <secret>]... [--mode <persistent|ephemeral>] [--host <host>] [--isolation <standard|vm>] [--adapter <a>] [--tool-path <path>] [--no-container] [--workers <host|container|vm|inherit>] [--mount|--no-mount] [--summary|--no-summary] [--service <interface>]... [--no-service <interface>]... [--hosts <host>[,<host>...]] [--env-file <path>] [--cpus <n>] [--memory <size>] [--base-linux <ref>] [--base-macos <vm>] [--env-tool <k=v>]... [--rm-env-tool <k>]... [--setup-linux <cmd>]... [--setup-macos <cmd>]... [--clear-setup] [--json]
op project ls [<node>] [--json]
op project show [<node>/]<name> [--json]
op project rm <name> [--json]
op project grant add <project> <mcp> [--read] [--tool <name>]... [--context <key>=<value>[,<value>...]]... [--json]
op project grant rm <project> <mcp> [--json]
op project grant ls <project> [--json]
op project rotate <project> [--json]
op project launch [<node>/]<project> [--name <session>] [--model <name>] [--effort <level>] [--isolation <standard|vm>] [--topic <id>] [<message>] [--json]
```

`--topic <id>` runs the worker in that topic's container on the node, as `op start <node> --topic <id>` does, and lists it in the topic on this node, bound on that node, so `op topic done` stops it and destroys the container. It is only for `<node>/<project>` of a project the node does not hold; the project's bindings are delivered as in any peer launch. For a project of this node, or one the node holds itself, it exits 2 and starts nothing; a malformed id exits 2 and an unknown one exits 3.

A project of this node with an allowed-hosts list that leaves out `<node>` (`local` when none is named) exits 2 before anything is contacted, as `op start` does (see Allowed hosts).

A project names a tool and a folder, a Git source, or both. It also records the names of the secrets the tool gets. It lives on one node, in `projects.json` in the node's state folder (mode 0600). The file holds secret names and variable names, never a value. `create`, `set` and `rm` act on this machine's node and write through it; a node that is not running starts, as for any command.

`<name>` follows the session name rule: `a-z`, `0-9` and `-`, up to 41 characters. The name `default` exits 2, hint `the default project is implicit`. `--dir` is an absolute path, `~` or `~/<folder>`; it is stored as typed and the node expands it at each launch. `~user/x` exits 2, hint `only ~ and ~/ are expanded`.

`--git-url <url>` records a Git source (any URL `git` clones over `https`, `http`, `ssh`, `git` or `file`, or `[user@]host:path`, with no password in userinfo) and makes `--dir` optional. `--git-branch <branch>` chooses a branch. An empty branch uses the remote default. `set --git-url ""` clears the source and requires a folder. When the folder is missing, the node uses `<workdir>/<project-name>`. The node clones into the selected folder if it is empty or absent. Set it with `op node set work-dir ~/src [--host <node>]`. The default is `~/op`. An existing checkout with the same origin is used as is for a host-mode start; a contained worker start fetches the branch first and the worker starts at its tip. A different repository or a non-Git folder is refused. `op start <host> <tool> --dir <dir>` forwards the Git source when the folder matches a project on the calling machine. The remote host's existing `GH_TOKEN` binding can authenticate GitHub HTTPS clones.

`create` prints the project name and exits 4 if it exists. `set` changes `--dir` and `--tool`, adds a binding with `--secret` (an existing secret is rebound) and removes one with `--no-secret`; a missing project exits 3. A `--secret` value without `=env:<VAR>` exits 2: a project delivers secrets in the environment only. Each secret and each variable is bound once. `create` and `set` print a `note:` line for a tool not recorded on the node and for a secret not stored on it; neither fails the command. `rm` removes the project and leaves its secrets in the store. If the project has worker hosts, `rm` exits 1, names them and gives the hint `remove them first: op container rm <host>`.

**Worker mode.** Set a project to run its workers in containers with `op project set acme --workers container`. Use `vm` for workers in their own VM: through a driver that offers `vm`, such as `driver:tart` (a node whose minimum is `vm` runs every worker there, host-mode projects included). A VM worker start requires that engine and a node record that names it for `vm`. The flag also accepts `host` or `inherit` (clears the setting). A node's worker mode is a floor (`host` < `container` < `vm`), so a project's `--workers` setting can only raise a weaker node and never weakens a contained node. For a project with a container host, `--workers container` or `--workers vm` migrates the record in one write. A project with VM isolation requires `--workers vm`. Migration requires removing any existing host row and refuses a project with an adapter, a tool path or a configuration. The project's MCP grants are kept. To select `--workers host`, first clear the container fields with `--no-container`. `--no-container` leaves the worker mode in place.

**Mounted folder.** `op project set <name> --mount` gives the project's container workers its real folder, read-write, at `/work`, in place of a clone; `--no-mount` goes back to the clone. It needs `--scope local` and a `--dir` with no `..` element, and no Git source or container host (else exit 2). The folder need not be a git repository, and op makes no clone from it while a worker mounts it. `--dir` must be the real path: when it or a parent is a symlink, or the start's folder resolves to any other, the start exits 2 before anything is made. A start that names the folder through an alias resolving to that `--dir` is accepted. A kept worker made with another `/work` exits 1 with the `--refresh` command as the hint. A start that would clone a folder another worker still mounts exits 1 and names that worker. Removing the worker checks and archives nothing in `/work` and leaves the folder as it is. What this gives a worker: docs/SECURITY-MODEL.md, What a mounted folder gives a worker.

**Summaries.** `op project set <name> --no-summary` keeps the text of the project's topics from the node's `summary/1` service, and Pulse shows their full threads; `--summary` turns summaries on again, the default. Both together exit 2. `op project show` prints `summary: off` when they are off.

**Services.** `op project set <name> --service <interface>` lets the project's container workers call that service (`stt/1`) on the node that made their container; `--no-service <interface>` takes it back, and exits 2 for one the project does not have. Both repeat. The project need not be mounted, and the service may be added later. A worker from before this setting is known to the node after its next start, or a `--refresh`.

**Worker environment.** `op project set <name>` configures a declarative worker environment stored under `project.env` in `projects.json` (and synced to pinned nodes via `config.pull`): `--env-file <path>` loads a JSON `project.Env` document (`--env-file ""` clears `env`), `--cpus <n>` (`0` resets to default `4`), `--memory <size>` (`""` resets to default `2g`), `--base-linux <ref>` (default `debian:trixie-slim`), `--base-macos <vm>` (default `op-macos-base`), repeatable `--env-tool <name>=<version>` (installed via `mise`) and `--rm-env-tool <name>`, repeatable `--setup-linux <cmd>` and `--setup-macos <cmd>`, and `--clear-setup`. `setup.linux` commands run as root during the image build, after `mise` installs the tools, with the tools on `PATH`. `--no-container` leaves `env` intact. An unreadable or invalid JSON `--env-file`, `--env-file ""` combined with other env flags, a negative or non-integer `--cpus`, or a malformed `--env-tool` (missing `=`, empty name, or empty version) exits 2. `op project show <name>` prints `env hash`, `env cpus`/`memory`, `env base`, and any configured `env tools`, `env setup.linux`, and `env setup.macos` lines; `--json` includes `project.env` and `env_hash` (a deterministic 12-hex SHA-256 over `base`, `tools`, and `setup`, excluding `cpus` and `memory`). On a `driver:*` host whose `info` reports `"build": true`, `op start` automatically builds and caches `op-env-<project>:<hash>` via `<driver> build` under a per-hash build lock when `env` is configured and passes the built ref plus `cpus` and `memory` to `<driver> up`.

**Allowed hosts.** `op project set <name> --hosts <host>[,<host>...]` replaces the project's `allowed_hosts` list in `projects.json`; `--hosts ""` clears it. Each entry is `local` or a valid host name, with no empty or duplicate entries (else exit 2). Absent or empty means no restriction. When set, these doors refuse an unlisted host with exit 2, `project "<name>" may not run on <host>` and a hint naming the allowed hosts, before starting anything: `op start` (by `--project`, a PM's topic project, a `--topic` topic's project or the project folder), `op project launch` (including `<node>/<project>` and `--topic`), `op resume` of a project worker's session, and the page's Start (project card or project folder) and Resume. The host is compared as typed; `local` is this machine. For `op start`, `op resume` and the page, a container host of this machine (a worker container or a project's container host) counts as `local`, with its container's project when none is named, and a peer's worker container counts as its node. A terminal tool, a chief and a topic lead are not checked. The list is kept by the node that holds the project: a peer node that receives a start does not enforce it.

**Scope and assignment.** `create` requires `--scope global|local` (else exit 2). A `global` project requires `--git-url`, forbids `--dir` and `--node`, and reaches only the nodes listed in `--nodes <n>[,<n>...]` (`op project set <p> --nodes ""` clears the list). A `local` project belongs to one `--node` (defaulting to this machine's node name on `create`) and forbids `--nodes`. A local project created before joining a tailnet records `node: local`; after joining, run `op project set <p> --node <name>`. Only assigned nodes receive a project and secrets bound exclusively to it in `config.pull`. Legacy records with no `scope` continue to load and deliver; `op project ls` prints `scope: unset` and `op project show` prints `scope: unset (run: op project set <p> --scope global|local)`. Convert a legacy Git project with `op project set <p> --scope global --dir "" [--nodes ...]` and a legacy folder project with `op project set <p> --scope local --node <n>`. `set --node ""` clears `--node`, but exits 2 while secrets are still bound (`remove bindings first with --no-secret, or recreate the project`).

**Container fields.** `--mode persistent|ephemeral`, `--host <host>`, `--adapter <a>` and `--tool-path <path>` record that the project runs in a container host; `projects.json` holds them as `host`, `mode`, `adapter` and `tool_path`, and a file without them remains valid. `--mode` alone sets the host to the project's name; `--host` alone sets the mode to `ephemeral`; a project with a host and no mode is `ephemeral`. `--adapter` and `--tool-path` without a host or mode exit 2. A mode other than `persistent` or `ephemeral` exits 2 and names both. A host named `local`, or one that fails the host name rule, exits 2. `--adapter` takes `claude`, `codex`, `pi`, `agy`, `agy-acp` or `terminal`; `--tool-path` takes an absolute path with no `..` element; any other value exits 2. `set <name> --no-container` clears all four fields and `isolation`. Combining it with any container flag exits 2. These verbs only record the fields; nothing starts a container until the project is launched. Migrating with `--workers container` or `--workers vm` clears the host, mode and isolation in the record.

**Isolation.** `--isolation standard|vm` records how the project is kept apart from this machine; `projects.json` holds it as `isolation`, and an empty or absent value reads as `standard`. `standard` is a container that shares the host kernel. `vm` is a container in its own VM: a VM from the node's `vm` driver. Any other value exits 2, message `isolation "<v>" is not standard or vm`. `--isolation` without a container host or mode exits 2, as the other container flags do. `set --isolation <v>` where `<v>` differs from the project's current isolation, and a host row named by the project's `host` exists in `hosts.json`, exits 1, hint `remove the host first: op container rm <host>`, and changes nothing; the same value is not a change. `ls` adds `  vm` after `mode@host` for a VM project. `show` prints `isolation: standard` or `isolation: vm` for a container project; `--json` of `ls` and `show` carries `isolation` as `standard` or `vm` for every container project.

`ls` lists the node's projects, one line each, `name  dir  tool  VARIABLES`, plus `  mode@host` for a container project, `  scope: <global|local|unset>`, `  node: <node>` when set and `  nodes: <a,b>` when set, and ends with the implicit `default` row. `show` prints one project with `scope: <global|local>` (or `scope: unset (run: op project set <p> --scope global|local)`), `node: <node>` and `nodes: <a, b>` when set, a `workers: <host|container|vm|inherit>` line, an `allowed hosts: <h1>, <h2>` line after it when set, and a `mode: <mode>  host: <host>` line (and any adapter and tool path lines) for a container project; `show default` says it has no secrets and takes any folder. For a Git project, `show` prints the source URL and branch if set. JSON records include `scope`, `nodes`, `configs` (project-specific tool configurations added with `op tool config add <tool> <cfg> --project <p>`), the optional `git` object and, when set, `allowed_hosts` and `node` (`dir` is omitted when empty). `--json` of `ls` and `show` carries `host`, `mode`, `adapter` and `tool_path` per container project. `--json` of `ls` is `{"node": "local", "projects": [...], "default": {"implicit": true}}`. `ls <node>` and `show <node>/<name>` read a peer node's projects; a node that predates projects exits 1, hint `run on the chief: op release add <build>`.

`launch` starts a session of the project's tool in the project's folder and prints its target, `<node>/<session>`, as `op start` does. For a project registered on the target node, the command sends the project name and start options. The target reads each bound secret from its own store and sets it in the harness environment under the bound variable. Each of these launches writes one `session.secret` log line per binding, naming the secret and the variable. A launch leaves the node's held set unchanged and gives the harness no held secret. A named project never receives the secrets bound to a host with `op container set --secret`. `--name`, `--model`, `--effort` and a first message work as for `op start`; `--dir` and `--tool` are not flags, because the project fixes both. `--isolation standard|vm` applies to a container project on this machine; either on a project with no container, or on `<node>/<project>` of a peer, exits 2. `meta.json` records the project name for launches from the target node’s registry.

Exit codes: `launch default` exits 2, hint `the default project starts with: op start local <tool> --dir <dir>`. A bound secret the node's store does not hold exits 3, names the secret and the project, hint `run on that node: op secret add <secret>`. A project whose tool is a terminal tool and that has bindings exits 2 and names the project and the tool. A project folder that does not exist exits 3, as for `op start`. An unknown project exits 3, hint `run: op project ls`. `<node>/<project>` checks the peer registry first. If the peer lacks the project, the command looks in this node’s registry and can start a Git-backed project on the peer. It sends the folder, tool and configuration, Git source, and start options. The command reads the peer's worker mode (`node.stats {}`; absent means `host`) and takes the stronger of the peer's mode and the project's setting: when contained, the peer runs a container worker with the root project’s bindings and a tailnet join key, and prints `<worker host>/<session>`. If the peer speaks a protocol below 7, the launch exits 1 with `node <node> cannot run a container project` and the hint `run on the chief: op release add <build>`. On a host peer, projects with host or unset worker mode carry no project bindings. A folder-only project from this node’s registry exits 3 with the same hint as an unknown project. A node that predates projects exits 1, hint `run on the chief: op release add <build>`.

**Isolation door.** `launch --isolation vm`, or a stored `isolation: vm`, runs the project in a VM or does not run it. The flag beats the stored value. The level is the stronger of what the project asks (`standard` or `vm`) and the node's minimum (`op node set <name> --isolation`); a level with no engine in the node's record exits 5 with `this node does not offer <level> isolation`, and a node with no record exits 5 with `this node has no isolation record`; nothing starts. The engine is the one the record names for the level, and no flag or variable names one (`--engine`, `--runtime`, `OP_ENGINE` and `OP_RUNTIME` are not read). A missing or down engine exits 5 with its own message and hint. A request for `vm` never runs a shared-kernel container. A project whose host row already exists keeps the engine of its row: a launch whose engine differs from the row's exits 1, hint `remove the host first: op container rm <host>`.

**Configuration.** `--config <name>` on `create` or `set` records `"config":"<name>"`, shown by `op project ls --json`; `set --config ""` clears it. `op project launch` of a project on the node starts the tool with that configuration and its bindings, alongside the project's own secrets; with none it starts the tool's default. A configuration is checked at the launch, not at `create`: `create` and `set` only warn (`tool "<tool>" has no configuration "<name>" on this node`, hint `run: op tool ls local`) when the node does not record it. A project takes no start-time override of its configuration. Container launches select the named configuration, or the tool’s default, from this machine’s `local` record. A tool with no configurations launches without one.

**Container projects.** Use `op project set <name> --workers container` or `--workers vm` to migrate to the worker launch path. Until migration, `launch` of a project with a `host` or `mode` runs on this machine, in the CLI, not on the node: Docker, the shell environment and the secret store are here. `project.plan` clears the caller first (a worker exits 13, before any secret is read). Then, in this order: a `terminal` tool with bindings exits 2, naming the project and the tool; every project binding is read from this machine's store (a missing one exits 3, names the secret and the project, hint `run: op secret add <secret>`, and nothing is created); the tool’s local configuration and its bound secrets are resolved; the launch lock `<state>/launch.lock` is taken (a second launch waits for it); the engine is checked (down or missing exits 5 with the driver's message, and no row is written). The image is the project's `env` built on a driver with `build: true` (the default env when none is set), else the one the driver supplies. The host is the project's `host`; its row has `container.project` set. The container has one mount, the project folder (resolved) at `/work`, read-write; It has `--cap-drop ALL`, `no-new-privileges`, `--pids-limit 2048`, the `env` CPU and memory caps (4 and 2g by default), the label `com.barelyworkingcode.op.project=<project>`, one `-e`, `TZ=<the host's zone name>` (read from `$TZ`, then `/etc/localtime`; none is set when the host has no named zone, and `UTC` counts as none), no other `-e`, no published port, no named volume and no Docker socket; an ephemeral one has no `--rm`: its stopped container stays until the node's container sweep removes it. Its command is `op node up --foreground --end-with-session 10s`. The tool is the host's record, else `command -v` in the container as `dev`, or the project's `--tool-path`; a persistent host keeps the record, an ephemeral one does not. A tool not found exits 3, hint `add it to the project's environment: op project set <project> --env-tool <tool>=<version>`, and leaves nothing. The adapter is the built-in one for `claude`, `codex`, `pi` and `agy`, else the project's `--adapter`; with neither, exit 2, hint `name its adapter: op project set <p> --adapter claude|codex|pi|agy|terminal`. The session starts in `/work`: the CLI sends `start` over the `docker exec -i` pipe with `bound_project` set, and the project and configuration secret values travel only in that frame. The `start` frame carries no first message. With a text, the CLI first reaches the container's node as a tailnet peer through this machine's node, reads the role the node gave the caller (only `chief` or `operator` may brief a new session; any other role exits 13, before `start`), starts the session, then sends the text as a `send` over the tailnet, as `op send <host>/<session>` does. Off the tailnet, a launch with a text exits 1, names the host and the tailnet, hint `run: op setup`. A launch with no text uses the pipe only. The frame also carries the configuration name, plain env, models source, files, default model (unless `--model` is given), and configuration args after the tool record’s args and before MCP args. Configuration files are written by the container’s node in its session folder. No secret value is stored in a mount, image, `docker inspect`, `meta.json` or log. Before `start`, the launch joins the container's node to the tailnet with a `tag:op-worker` key: the key is minted here (ephemeral for an ephemeral host), sent only in `mesh.join` on the same pipe, and a node that is already on the tailnet is confirmed with no key; the host records its device id. Stderr gets one line, `joined the tailnet as <device>`, `on the tailnet as <device>`, or, on a machine with no `op setup`, `not on the tailnet; run op setup` (the launch goes on, off the tailnet, with no MCP path). A failed mint or join fails the launch and removes what it created. The launch puts no secret value in any `docker` argument. `launch` prints `<host>/<session>`. A failure after the launch created the container or the row removes both, and the tailnet device it joined fresh, and exits with the cause. A name that another host or a container already holds exits 4; so does a persistent host made for another folder, hint `run: op container rm <host>`. A persistent host and its stopped container are reused. `launch <node>/<project>` of a container project exits 1, `project "<name>" runs in a container`, hint `run on that machine: op project launch <name>`.

An unknown container-project configuration exits 3 before a container or host row is made: `tool <tool> has no configuration <config> on local`, hint `op tool ls local`. A missing configuration secret also exits 3 before anything is made, naming the configuration, tool and secret, with `op secret add <secret>` as the hint. A variable bound by both the project and configuration exits 2 naming both secrets. A container project session with a configuration resumes as described under [`op resume`](#op-resume-and-op-kill).

**MCP at launch, legacy container.** After the tailnet line and before `start`, the launch of a project with a `host` or `mode` reads the project's grants from this machine's node. With none, nothing changes and the line is absent. With grants, it adds the tool's MCP arguments to this start only (Claude: `--mcp-config` naming one `op-<mcp>` server per MCP; Codex: `-c mcp_servers.op-<mcp>.command`, `.args` and `.env_vars=["OP_TOKEN"]`, since Codex starts an MCP server with a cleared environment; each server runs `op mcp bridge <mcp>`; `pi`, `agy` and `terminal` take none; agy keeps MCP servers only in its own `mcp_config.json` and has no launch flag for them), and gives the container's node the project's credential in memory (`mcp.hold` over the exec pipe) when it holds none that this node accepts: a first launch, or the first after `op project rotate`, rotates the credential once; a relaunch of a persistent host rotates nothing. Stderr gets one line: `MCP access delivered: <mcps>`, `MCP access kept: <mcps>`, or `launched without MCP access: <reason>` (the adapter takes no MCP servers, this node has no tailnet name, a node that did not answer). The launch never fails for this and exits 0. `--json` gains `mcp`: `{"state": "delivered|kept|none|skipped", "servers": [...], "note"}`; `note` is present when `skipped`. No output holds the credential. A grant made while the container runs reaches the agent at its next launch; a `grant rm` acts at once.

**MCP at launch, worker container.** With `--workers container` or `vm`, the node that makes the container reads the project's grants after the container joins the tailnet and before `start`. It marks the container's row `mcp_grants`, tells the container's node its own name (`mcp.hold {"host"}` over the exec pipe) and adds the same MCP arguments to this start. No credential is sent or rotated. This happens for `op project launch`, and for `op start <node> <tool> --project <p>` run by the chief or owner; a lead's start opens no access. Stderr gets `MCP access delivered: <mcps>`, or `launched without MCP access: <reason>` (the worker is not on the tailnet, its node refused the hold, the adapter takes no MCP servers); `mcp` in the answer has `state` `delivered` or `skipped`. With no grants the line and `mcp` are absent. The launch never fails for this. With `pi` or `agy` the state is `skipped`, and `op mcp use` still works. A container node that restarts has no MCP access until the next launch.

For a host project launch, the node running the session adds the same bridge arguments with its op binary, for the MCPs the chief grants the project (on a node that takes its configuration from a chief, the `mcp_grants` of its `config.pull`). The session keeps those arguments on resume. A host launch with grants reports `delivered` or `skipped` on stderr and in `--json`. A host launch with no grants omits the line and the `mcp` field.

`project.plan` (`{"name"}`; the node's CLI calls it before a container launch) answers `{"project": {...}, "dir": "<path>"}`: the record, with `host` empty or not, and the folder, expanded from `~`, with symlinks resolved, an existing folder that is not `/`, a volume root, the home folder or a parent of it, the state folder or a parent of it, or inside the state folder (a symlink to one of those is refused too). An unknown project exits 3, hint `run: op project ls`; `default` or an empty name exits 2; a missing folder exits 3; a refused folder exits 2 and names the folder and the rule. A worker, and a caller on the tailnet, exit 13; the tailnet answer is `a container project starts on the machine that holds it`, hint `run on that machine: op project launch <name>`. The plan reads no secret.

`project.start` for a project with a `host` answers `failed`, `project "<name>" runs in a container`, hint `run on that machine: op project launch <name>`; they start nothing.

`op start <host> <tool> --dir <dir>` is the launch of the default project: no project secrets, any folder, with the host-bound secrets and held set applied. `op start <host> <tool> --project <p>` on a host-mode peer sends the project's binding names when `<p>` has bindings (the peer reads their values from its chief-pulled copy and uses no host-row secret); a project with no bindings attaches none, and a local host start still reads the host-row bindings. When the chief or owner starts it on a host-mode node and the chief grants `<p>` an MCP, the node also delivers them, as `project.start` does, and prints `MCP access delivered: <mcp>` on stderr when the adapter can take MCP servers (otherwise `skipped` with a note). A project with no grants prints nothing; a PM start, a contained worker and a start without `--project` get none.

A worker exits 13; a chief runs `create`, `set` and `rm`. Over the tailnet `create`, `set` and `rm` are refused `forbidden`: edit on the node's own machine. No output of any `op project` verb holds a secret value.

### MCP grants

`op project grant add|rm|ls` and `op project rotate` decide which MCP servers (`op mcp`) a project may use. The rules live on the chief, in `mcp-grants.json` in its state folder (mode 0600), with the hash of the project's credential and no plaintext. The project must exist (`op project create`) and the MCP must be registered (otherwise the verb exits 3 and changes nothing) and `ready` (a down MCP exits 1 and changes nothing).

`grant add <project> <mcp>` writes one rule for the project: the MCP and the tool names it publishes now, with access `write`. `--read` sets access `read`: the project then lists and calls only the tools whose annotation `readOnlyHint` is the JSON value `true`. Repeat `--tool <name>` to grant only a subset of the MCP's published tools (exact match; empty, duplicate or unknown tool names exit 2 and change nothing). There is no wildcard for tool names. A tool the MCP adds later stays refused until `grant add` runs again; running it again replaces the rule, so omitting `--tool` grants every published tool again. A down MCP has no tool list and exits 1. The verb prints the project's rules before and after the change. `--json` is `{"node", "project", "mcp", "before": [{"mcp", "tools", "access", "context"?}], "after": [...], "credential"}`.

Repeat `--context <key>=<value>[,<value>...]` to set the scope the MCP receives. Each key starts with a lowercase ASCII letter and uses up to 64 lowercase ASCII letters, digits or underscores. Each value is 1 to 256 UTF-8 bytes without control characters. A key may appear once. When an MCP declares `serverInfo.contextSchema` in its `initialize` reply, `grant add` refuses any `--context` key the schema does not declare (exit 2); an MCP with no schema is all-or-nothing and refuses `--context` (exit 2). A malformed `contextSchema` keeps the MCP `down`, failing closed on grants, lists and calls. At list and call time, tools governed by a required (`scope: "restrict"`) field missing from the grant, or any rule holding a context key the live schema does not declare, are omitted from `tools/list` and denied at `tools/call` with key names only in the denial and record. The node sets `params._meta` on each admitted tool call from this context and discards the caller's `_meta`. Re-adding the grant without `--context` clears its scope.

The first grant of a project mints its credential, `opmcp_` and 64 hex digits (256 random bits). The grant verb prints it once, as `credential for <project>: <credential>`, and in `--json` as `credential`, with a line saying it is shown once. The node keeps only its hash; no later verb, file or log shows it. `rotate <project>` mints a new one, prints it the same way and ends the old one at once; a project with no grant exits 3, hint `grant the project an MCP first`. A project agent presents the credential to the node; the project it acts as is the one the credential names, never a name in the request.

`grant rm <project> <mcp>` removes the rule and returns after it is gone: the project's next list or call is refused. A project with no rule for the MCP exits 3. `mcp rm` removes every rule that names the MCP, and `project rm` removes the project's rules and its credential, in the same step.

`grant ls <project>` prints `mcp  access  tools` for each rule and appends `  context key=values; key=values` when scoped. With `--json`, each rule includes its optional `context` as a map from keys to lists of strings. It shows no credential and no hash.

Every grant, removal, rotate and drop, and every call and list outcome (`ok`, `denied`, `unauthorized`), is appended to `mcp-record.jsonl` (mode 0600): names only, never a credential or a call's arguments. (A direct call (`call`) is a `call` line) with `who` and no project. The grant record names context keys only. A grant or rotate whose record cannot be written exits 1 and changes nothing; a call or list whose record cannot be written is refused. `grant rm` is never held back by the record.

A worker exits 13 on every one of these verbs; a lead may run `grant ls` and exits 13 on `grant add`, `grant rm` and `rotate`. A chief's `grant add`, `grant rm` and `grant ls` need no ask (`op project rotate` asks the owner's Allow in the CLI); over the tailnet, `grant.put`, `grant.rm` and `credential.rotate` require the effective root `chief` role after peer-claim rating (accepted `operator` stamps rate as `chief`, subject to the lead and device-tag restrictions in `docs/SECURITY-MODEL.md`) and are refused `forbidden` otherwise.

Node methods (docs/PROTOCOL.md style, params as JSON): `grant.put` `{"project", "mcp", "tools"?, "access"?, "context"?}` answers `{"project", "mcp", "before", "after", "credential"?}`; `grant.rm` `{"project", "mcp"}` answers `{"project", "mcp", "before", "after"}`; `grant.ls` `{"project"}` answers `{"project", "rules"}`; `credential.rotate` `{"project"}` answers `{"project", "credential"}`. Invalid `grant.put` parameters (such as unknown, empty or duplicate tools, or undeclared or disallowed context keys) return `bad_params` (exit 2); a call on a down MCP returns `failed` (`mcp "<name>": mcp is down`); policy and credential refusals of a call or list are `forbidden` with a message that starts `denied:` or `unauthorized:`.

### `op git-credential`

```
op git-credential [--env <VAR>] [--host <host[:port]>]... <get|store|erase> [--json]
```

A git credential helper for a node whose session holds a token in an environment variable. It stores
nothing. `--env` names the variable (default `GH_TOKEN`; any other name must be a valid variable name).
`--host` names the hosts it answers for (default `github.com`); a given `--host` replaces the default.
The action is `get`, `store` or `erase`; any other exits 2. A worker may run it: git calls it from a session.

`get` reads git's `key=value` lines from stdin up to a blank line or end of input (64 KiB at most). It
answers only when `host` is in the list and `protocol` is `https`, or `http` to a loopback host
(`127.0.0.1`, `[::1]`, `localhost`). The answer is exactly `username=x-access-token` and `password=<value>`,
one per line. With no match it prints nothing and exits 0, so the next helper gets its turn. With a match
and the variable unset, empty, or holding CR, LF or NUL, it exits 1 with `<VAR> is not set in this session`
and the hint `bind one: op container set <host> --secret <name>=env:<VAR>, then start a new session`. The
message never holds a value. `store` and `erase` read nothing, print nothing and write nothing.

`--json` gives `{"action": "get", "answered": true}` and never the value.

Set up the node once. The first line clears any helper that would copy the token to disk after a push:

```
git config --global credential.helper ''
git config --global credential.https://github.com.helper '!op git-credential'
```

## `op release`

`op release add <file>... [--json]` adds op builds to the chief's store, the latest per platform (a second add for a platform replaces it). Each file is named as `scripts/build.sh` names it (`op-<os>-<arch>`, `.exe` on windows; another name exits 2). The version is what `<file> version --json` prints when the build runs here (its os and arch must match the name, else exit 1), else the version stamped into it. It prints one line per file, `<platform> <version> <first 12 of sha256>`; `--json` prints `{"releases":[<row>...]}`. It waits for the owner's Allow (`op release add <file names>`; a chief prints `asked the owner: <id> ...`, exit 13 when refused) and exits 1 on a node that pulls from a chief, naming it. If the owner has signed a standing release grant (`op owner approve --release-grant`), a chief's `op release add` auto-approves with no ask and sends one Pushover when the grant is active (under 12 hours and 6 releases), every binary's clean `opstamp[...]` commit matches and is an ancestor of local `refs/remotes/origin/main` in the signed repo, and the `message`-class Pushover is delivered; if the local ref is stale, the notifier is unconfigured, `message` is held, delivery fails, or any other guard fails, it falls back to the normal Allow without consuming a slot. A local chief's `op release add` also auto-approves with no ask and no grant when the builds sit in an intact, signed `op-release` folder ([DEVELOP.md, Check a release](DEVELOP.md#check-a-release)), every build is clean, shares one commit that is an ancestor of `refs/remotes/origin/main`, and every darwin build carries a real, non-ad-hoc code signature (a CMS blob and a CodeDirectory without `CS_ADHOC`; the Go linker's ad-hoc signature does not count); any guard failure falls back to the normal Allow. `OP_RELEASE_GRANT_TTL`, a Go duration read by `op node up`, shortens the grant's life for tests and operations; a value that does not parse, is not above zero or passes 12 hours leaves 12 hours. When `~/.op/release-fetch.json` (`{"repo": "<dir>", "key_path": "<0600 key>"}`) exists on a non-container node, standing-grant evaluation during `op release add` refreshes `refs/remotes/origin/main` on demand, read-only, using `key_path` by path only right before checking the commit (falling back to the normal Allow on fetch error). `op release ls [--json]` lists `<platform>  <version>  <sha12>  <added_at>`, or `no releases`; the JSON is `{"releases":[{"platform","version","sha256","size","added_at"}]}` sorted by platform. Nodes that pull from this node fetch the build for their platform through Protocol Zero (tailnet port 7182, no protocol version) and upgrade themselves when no session is busy. This node takes a build for its own platform too, when its version differs and no session is busy (job `upgrade`, run by the add and every minute; `op node top` shows `upgrade` while it waits); on the live node that is the one Allow of the add.

## `op schedule`

```
op schedule add <name> --cron "<min hour dom mon dow>" [--tz <zone>] (--script "<command>" | --prompt "<text>" [--project [<node>/]<project> [--tool <tool>]] [--model <name>] [--effort <level>]) [--json]
op schedule ls [<name>] [--json]
op schedule rm <name> [--json]
op schedule run <name> [--json]
```

Runs a script, or sends a prompt, at a wall-clock time. Schedules are stored in `~/.op/schedules.json` (mode `0600`) with their last 20 runs. Only the owner and the root chief may run these verbs; a lead or a worker exits 13. A schedule fires on the node that holds it, so it does not run while the node is down, and a run missed that way is not made up.

- `<name>` is lower-case letters, digits and dashes, starting with a letter, at most 32 long.
- `--cron` takes five fields: minute, hour, day of month, month, day of week. Each field takes `*`, `N`, `A-B`, `*/S`, `A-B/S` and lists with `,`. Day of week is 0 to 7, with 0 and 7 both Sunday. When both day of month and day of week are restricted, either one matches. There are no names and no `@` macros.
- `--tz` is an IANA zone, such as `Asia/Tokyo`; the default is the node's own zone. A zone, a cron or a name that does not parse exits 2, as does a cron that names no minute within 5 years.
- `--script` is run with `sh -c` in the home folder of the user that runs the node, in the node's environment without `OP_TOKEN`, `OP_SESSION`, `OP_ROLE` and `OP_CREDENTIAL`, so it never presents a login. Its output is discarded; a script that wants it redirects its own.
- `--prompt` sends the text to the chief, as `op send chief` does. With `--project [<node>/]<project>` it launches the project with the prompt as its first message, as `op project launch` does, waits for the turn to end as `op wait` does, and stops the session, so each run leaves no live worker. `--tool` starts the run with `op start <node|local> <tool> --project <project>` instead, and `--model` and `--effort` pass through to the start. Exactly one of `--script` and `--prompt` is allowed; `--project` needs `--prompt`, `--tool` needs `--project`, and a prompt to the chief takes no `--model` or `--effort`; any of these broken exits 2. The run is `ok` only when the wait exits 0; a launch that fails or a wait that does not exit 0 is `failed`, and its `error` is the reason op gave, such as the host that was not found. The run's `session` is the target `op peek` reads. A stop that fails makes the run `failed`, with `stop <target>: <error>` appended; a wait that fails reads `wait <target>: <error>`. A `--prompt` run that passes 12 hours is ended, its session is stopped, and it is `failed` with an `error` that starts `the run passed 12h0m0s`; a `--script` run has no limit.
- `op schedule add` stores the schedule and prints `<name>  next <next_run>`. A name that exists is replaced and keeps its runs. `--json` prints `{"schedule": {"name", "cron", "tz", "script", "next_run", "running", "last_run"?}, "trace"}`, with `next_run` in RFC 3339 in the schedule's zone.
- `op schedule ls` prints one line per schedule, `<name>  "<cron>" <tz|local>  next <next_run>  last <started_at|never> <ok|failed|->`, and `  running` while a run is active. With a name it adds the last 20 runs, newest first, as `#<id>  <started_at>  <result>  <duration>`, then `exit <n>`, `session <target>` and `error: <reason>` when they are set. `--json` prints `{"schedules": [...], "runs": [...], "trace"}`; `runs` is present with a name. An unknown name exits 3.
- `op schedule rm <name>` removes the schedule and its runs and prints `removed <name>`. An unknown name exits 3.
- `op schedule run <name>` runs the schedule now, waits for the run to end and prints it as an `ls <name>` run line; `--json` prints the run, `{"id", "started_at", "ended_at", "result", "error"?, "exit_code"?, "session"?, "trace"}`, with UTC times. It exits 0 for `ok` and 1 for `failed`. Interrupting the command stops the wait, not the run.

The node starts a run in each cron minute and records it. A run that cannot be written to `schedules.json` is `failed` with `record: <error>`, and the `cron` job reports it in `op node jobs ls`. `op node down` and `op node restart` first end the runs in progress, stop the sessions of prompt runs and record them `failed`. A schedule removed during its run keeps no record of it, even when a schedule of the same name is added again; a schedule replaced during its run keeps its history and takes the run. A zone is an IANA name; `Local` exits 2.

A schedule never runs twice at once: `op schedule run` of a schedule that is running exits 1, `schedule <name> is running`, hint `run: op schedule ls <name>`, and a cron minute that comes during a run is skipped. The node job `cron` (`op node jobs ls`) looks at the clock every 10 seconds.

A failed run, whose script exits non-zero or does not start or whose prompt run fails, sends one message to the chief, after the node has tried to record the run, `schedule <name> run <id> failed: <reason>; read: op schedule ls <name>`. A run that could not be written is `failed` too, and its notice carries `record: <error>`. The notice carries no output. A notice that cannot be sent leaves the failure in the run record when the record was written, and otherwise only in the run reply and the `cron` job error.

## `op secret`

On a node that holds a chief's copy (see Chief-only config above and docs/SECURITY-MODEL.md) the secrets come from the chief node and `add`, `rm` exit 1 naming it; `ls` lists the names the chief's configuration binds, with no dates.

```
op secret add <name> [--path <file> | --replace] [--json]
op secret ls [--json]
op secret rm <name> [--yes] [--json]
```

`op secret` keeps the owner's secrets on the machine that runs `op`, for
delivery to a session at launch (DESIGN section 13). A name matches
`^[a-z0-9][a-z0-9-]{0,40}$`.

`add` reads the value from a hidden prompt (`value for <name>: ` on
stderr, terminal echo off, restored on return and on SIGINT and SIGTERM) when
stdin is a terminal, else from all of stdin. One trailing `\n` or `\r\n` is cut.
A value that is empty, over 64 KiB or holds a NUL exits 2 and is never shown.
A value given as an argument exits 2 with `secret add takes the value on stdin
or a prompt, never as an argument`; the argument is not echoed. A name that is
taken exits 4, and the hint is `op secret add <name> --replace`; `add --replace` of a name
that is not stored exits 3, and the hint is `op secret add <name>`. On Windows
the prompt works in a console: echo goes off through the console mode, and a
device such as `NUL` is read as stdin. `--json` gives
`{"name", "created_at", "replaced"}`.

`add --path <file>` records the absolute path and reads the file at each use. It expands `~`,
checks that the file is readable, and skips stdin. The file must contain nonempty UTF-8 text
of at most 64 KiB without NUL bytes. An unreadable or invalid file exits 3 and names the path.
`ls` shows `path <file>` for a path secret and includes `path` in its JSON entry.
`add --replace` exits 2 for a path secret, and so does `--replace` with `--path`. To change the path, use `rm` and add the secret again.
Removing the secret leaves the source file in place. `--path` exits 2 for the names op writes
itself: `tailscale-oauth`, `tailscale-oauth-chief`, `page-key`, `page-session-key`, `pushover-token`,
and `pushover-user`.

`rm` asks `remove secret <name> and its bindings on <n> host(s)? [y/N]` on
stderr when stdin is a terminal and `--json` is not given. `y` or `yes`, in any
case, goes on; any other answer exits 1 and changes nothing. `--yes` skips the
question. Without a terminal on stdin, or with `--json`, and without `--yes`,
`rm` exits 2, changes nothing, and the hint names `--yes`. A name that is not
stored exits 3 before the question.

`add --replace` overwrites the value. A chief's `rm` and `add --replace` ask the owner first (`op owner approve`); the owner with a login runs them at once. The next `op start` or `op resume` on a host
that binds the secret sends the new one.

An HTTP MCP can bind a secret by name with `op mcp add --url ... --secret <name>`. A replacement takes effect on the next HTTP request. Removing the secret leaves the binding in the MCP registry and prevents authenticated requests until the name is stored again.

`ls` prints one line per secret: name, created date, replaced date or `-`, and
the bindings, such as `exp1 (fd 3)` or `local (env VAR)`. It never prints a
value. While `notify.json` names kind `pushover`, `pushover-token` and `pushover-user` show
as bound to `local (notify)`; `--json` gives them `{"host": "local", "deliver": "notify", "env": ""}`.
While `page.json` exists, `page-key` shows as bound to `local (page)`; `--json` gives it
`{"host": "local", "deliver": "page", "env": ""}`.
`--json`:

```json
{"secrets": [{"name": "claude-token", "created_at": "2026-10-25T10:00:00Z", "replaced_at": null,
 "bindings": [{"host": "exp1", "deliver": "fd", "env": ""}]}]}
```

`rm` removes the secret and drops its binding on every host that has one. A
name that is not stored exits 3. `--json` gives `{"removed": "claude-token",
"unbound": ["exp1"]}`.

The store is `~/.op/secrets.json` at mode 0600, in a `~/.op` of mode 0700. A file
with a group or other permission bit set is refused: exit 1, hint
`chmod 600 <path>`. Only the chief's store holds a value on disk: a worker node holds it in
memory for the life of the session and writes it nowhere, so a node restart
loses it and `op resume` sends it again.

## `op service`

`op service add|ls|rm` records the commands this node offers as named services, in `~/.op/services.json` (mode 0600). A service has an interface name such as `stt/1`, the media types it takes and gives, and a command. `op service test` runs one file through a service. `add`, `rm` and `ls` with no `--host` use this machine's file and call no node. `test` and `ls --host` call one: a container worker may use them with `--host <the node that made its container>`, for the services its project is granted (`op project set <p> --service <interface>`) and an input of at most 393216 bytes; any other worker exits 13.

```
op service add <interface> --in <type>... --out <type>... --cmd <path> [--arg <arg>]... [--note <text>] [--external]
               [--max-input <MiB>] [--max-output <MiB>] [--timeout <s>] [--concurrency <n>] [--max-media <s>] [--json]
op service ls [--host <name>] [--json]
op service rm <interface> [--json]
op service test <interface> <file> [--host <name>] [--out <path>] [--param <key=value>]... [--json]
```

`<interface>` is a lowercase name, a slash and a version: `^[a-z][a-z0-9-]{0,31}/[1-9][0-9]{0,2}$`. `--in` and `--out` repeat, 1 to 8 each, lowercase `type/subtype` with no parameters (`audio/wav`); the first `--out` is the default. `--cmd` is an absolute path to a regular, executable file (on Windows a `.exe`); `--arg` repeats and each value is one literal argument. `ps` shows the argv of a running command, so put no secret in `--arg`. `--note` is at most 200 characters with no control character. `--external` says the command sends data off the tailnet; op does not check it.

Limits, with defaults: `--max-input` and `--max-output` 1 to 256 MiB (32); `--timeout` 1 to 3600 s (300); `--concurrency` 1 to 4 (1); `--max-media` 0 to 86400 s (0, unset). Any rule broken exits 2 and leaves the file as it was.

`add` for an interface the node already holds replaces the entry. `--json` gives `{"interface", "updated", "service"}`; `updated` is `true` for a replace. `rm` exits 0 for an interface the node does not hold; `--json` gives `{"interface", "removed"}` and `removed` is `false` then. A file that does not parse exits 1 with the hint `fix ~/.op/services.json`.

`ls` lists this node's entries with their `cmd`; `--json` gives `{"host": "local", "services": [<entry>...]}`. `ls --host <name>` asks that node `service.list` and shows its descriptors only, never a command line; `--json` gives `{"host", "services": [<descriptor>...]}`. A hand edit of `services.json` is the power door; the node reads it on each call, so no restart. `hello` lists the role `service` while the file holds an entry, so `op node ls` shows it for the node.

### `op service test`

`op service test stt/1 clip.wav` submits the file to the service on this node, waits for the job, prints the result and removes the job. The media type comes from the file's extension when the service takes it, else from the service's only input type; with several input types and no match the call exits 2. The file goes in chunks of at most 393216 bytes. A result of type `text/*` prints to stdout; with `--out <path>` it goes to the file instead (mode 0600). Any other result type needs `--out`, and a call without it exits 2 before a job starts. `--param key=value` repeats; `true`, `false` and JSON numbers go as such, other values as strings. `--host <name>` calls the service on a peer node. The job's files live `OP_SERVICE_TTL` seconds (default 900) on the node that runs it; the command removes them when it ends.

A job that fails or expires exits 1 and prints `job <failed|expired>: <reason>: <message>`; the reasons are in docs/PROTOCOL.md, `service.result`. An interface the node does not offer exits 3. `--json` gives `{"job", "interface", "state", "type", "size", "out", "text"}`; `out` is the `--out` path and `text` holds a text result printed to stdout.

## `op setup`

```
op setup [--name <name>] [--control-url <url>] [--api-url <url>] [--owner-login <login>] [--json]
```

When the chief runs `op setup`, the node asks the owner first (`op owner approve`); the owner with a login runs it at once.

`op setup` runs once on the chief machine. It prints what you do in Tailscale's admin
console, stores the two OAuth clients' secrets (`tailscale-oauth` and `tailscale-oauth-chief`), joins the node to the tailnet with a
key minted from the chief client, and proves `op` can mint a host join key (DESIGN
sections 11 and 13). It prints each step on stderr, with what to do, and then
`ok`, or `done` for a step that was finished already. A step that fails exits 1,
names the step and what is missing, and runs no later step. `op setup` prints no
login link.

1. **Policy.** It prints the admin link `https://login.tailscale.com/admin/acls/file`
   and the snippet to add to the policy file:
   `"tagOwners": {"tag:op": ["autogroup:admin", "tag:op", "tag:op-chief"], "tag:op-chief": ["autogroup:admin", "tag:op-chief"], "tag:op-worker": ["autogroup:admin", "tag:op"]}, "acls": [{"action": "accept", "src": ["autogroup:admin", "tag:op-chief", "tag:op"], "dst": ["autogroup:admin:*", "tag:op-chief:*", "tag:op:*", "tag:op-worker:*"]}, {"action": "accept", "src": ["tag:op-worker"], "dst": ["tag:op-chief:*", "tag:op:*", "tag:op-worker:*", "autogroup:admin:7180"]}]`.
   An OAuth client mints keys only for tags its own tags own, so each tag lists
   itself among its owners and `tag:op-chief` also owns `tag:op` (so the chief client can mint both); `tag:op` must never own `tag:op-chief`. `op` cannot read the policy, so steps 3 and 4 check it.
2. **OAuth clients.** It prints the link `https://login.tailscale.com/admin/settings/oauth`
   and reads two client secrets in order (each `done`, with no read, when already stored; interactive setup uses a hidden prompt for each; on stdin, one value per line in that order):
   - `tailscale-oauth`: scopes `auth_keys` and `devices:core` (both write) and tag `tag:op` (`tag:op` owns `tag:op-worker`). Synced to pinned hosts in `config.pull` so they can mint container keys.
   - `tailscale-oauth-chief`: scope `auth_keys` (write) and tag `tag:op-chief`. Stays on the chief and is never sent in `config.pull`, even when bound.
3. **Join.** On a machine that has not joined (no `~/.op/mesh.json`), `op` mints one key for
   `tag:op` and `tag:op-chief` (single-use, pre-authorised, not ephemeral, 10 minutes) from `tailscale-oauth-chief` and
   gives it to the node in `mesh.join`. The device has no login of its own. `ok` when it joined; `done`,
   with no key minted, when the node joined before with `tag:op-chief`. On a node that joined before without `tag:op-chief`, step 3 exits 1, names `tag:op-chief` and prints the hint `run: op node leave, then op setup`.
4. **Check.** `op` mints a key for `tag:op` from `tailscale-oauth` (single-use,
   pre-authorised, ephemeral, 10 minutes), asks the node to join a throwaway
   node `op-setup-check-<6 hex>` with it, and has it log
   out. Step 4 runs on every `op setup`: a rerun is the re-check.

For an existing tailnet whose chief carries `tag:op` only: update the policy file with the snippet above, leave the existing `tailscale-oauth` client on `tag:op` only (never add `tag:op-chief` to it), create a second OAuth client with tag `tag:op-chief` and scope `auth_keys` (write), run `op node leave` and `op setup` on the chief (which stores `tailscale-oauth-chief` and rejoins with both tags), and check that `op node ls --json` lists `tag:op-chief` on the chief.

The secrets are read in this process and go to Tailscale only, in the token
request. The minted keys go to the node only, in `mesh.join` and `mesh.check`.
Neither is printed, logged or written; the store holds the secrets and nothing
holds a key. Error texts name the step and the HTTP status, never a response body.

When Tailscale refuses `tag:op` or `tag:op-chief` (or, for a worker container, `tag:op-worker`), `setup` exits 1,
names the tag and step 1 (policy), and writes no `mesh.json` when it was the
join key. When it refuses a client's secret, `setup` exits 1 and names
step 2 (oauth). When the node cannot join with the key, `setup` exits 1 and
names step 3 (join). The stored secrets stay, so a rerun does not ask again. To rotate a
client, run `op secret add <name> --replace` (`tailscale-oauth` or `tailscale-oauth-chief`), then `op setup`.

`--name` and `--control-url` are those of `op node join`. `--api-url <url>`
names the API that mints keys; the default is `https://api.tailscale.com`. It
must be `https`, except for `localhost` and an address on this machine or its private networks (loopback, RFC 1918 and link-local, such as the container network's bridge), because the
token request carries the secret; any other `http` URL exits 2. It is saved as `api_url` in `mesh.json`, and a later `op setup` without the flag
uses the saved one.

`--owner-login <login>` is your own tailnet login; the page's tailnet sign-in admits listed, untagged devices of that
login (and listed `tag:op-human` devices, which need no login). It is 1 to 254 printable characters with no space, else exit 2. The node
stores it as `owner_login` in `mesh.json`. Without the flag `owner_login` is empty,
and the tailnet sign-in admits only listed `tag:op-human` devices. With it set, an untagged, non-shared device of that login named `human-<label>` is also admitted to the page on the tailnet HTTPS listener with no sign-in (see `op page`, Paired apps and direct `tag:op-human` devices). On a machine that joined before, a value that
differs from its `owner_login` exits 2 and changes nothing.

A second run with everything in place writes nothing and exits 0.

`--json` gives, on success only:

```json
{"steps": [{"step": "policy", "state": "ok", "detail": "…"},
           {"step": "oauth", "state": "ok", "detail": "…"},
           {"step": "oauth-chief", "state": "ok", "detail": "…"},
           {"step": "join", "state": "ok", "detail": "joined as op-box1"},
           {"step": "check", "state": "ok", "detail": "…"}],
 "name": "box1", "device": "op-box1"}
```

`state` is `ok` or `done`. A worker session's `op setup` exits 13.

## `op tool`

In `--json`, a tool whose adapter declares credential slots has `"credentials":[{"name","form","refreshable"}]`, such as `[{"name":"codex-auth","form":"file","refreshable":true}]` for codex and `[{"name":"agy-oauth","form":"file","refreshable":true}]` for agy; `shell` has none. The text output is unchanged.

`shell` is built in on every node and needs no record. `op tool ls` lists
`shell  built in  terminal`; its JSON entry is `{"name":"shell","adapter":"terminal","builtin":true}`.
`op tool show <host> shell` prints the same built-in line and JSON entry as `ls`.
`op tool add <host> shell` and `op tool config add|rm|default shell …` exit 2 with `shell is built in`; configuration changes write nothing. An old record named
`shell` is ignored; `ls` and `show` print `record shell ignored: shell is built in; op tool rm <host> shell`.

`op tool` records which agent tools a host can run. The tools `op` has an adapter for are
`claude` (adapter `claude-stream-json`), `codex` (adapter
`codex-app-server`), `pi` (adapter `pi-rpc`) and `agy` (adapter `agy-stream-json`); `agy-acp` is an adapter for agy, recorded under another name with `--adapter agy-acp --path <agy>` ([PROTOCOL.md, agy-acp](PROTOCOL.md#agy-acp)). Without `--adapter` the name
must be one of them; another name exits 2, and the hint lists them. `--adapter terminal` records any
command-line tool as a terminal tool (see below); `terminal` is an adapter, not
a tool, so `op tool add local terminal` exits 2 and the hint is `pass the
adapter: op tool add local terminal --adapter terminal`. With `--adapter claude|codex|pi|agy|agy-acp|terminal` the name is
free (`a-z`, `0-9`, `-`, starting with a letter or digit, up to 41 characters;
else exit 2 with that rule as the hint), and the record holds the name apart
from the adapter. An adapter that is neither exits 2 and the hint is
`known adapters: claude, codex, pi, agy, agy-acp, terminal`. Without `--path`, `add` searches the host for
the adapter's binary (`claude`, `codex`, `pi` or `agy`), not for the free name; for
`--adapter terminal` there is no adapter binary, so it searches for the record's
own name (`op tool add local htop --adapter terminal` looks for `htop`).

**pi.** Record `pi` once, then add named configurations:
```
op tool add local pi
op tool config add pi local --model <model> --arg --thinking --arg high --file models.json=/tmp/models.json
op start local pi --config local --dir <dir>
```
Add `--arg --no-extensions` when a pi extension may open a dialog: pi waits for an answer and `op` sends none.

`--models-from openai=<url>` records `"models":{"kind":"openai","url":"<url>"}`; `--models-from anthropic` records `{"kind":"anthropic"}` (base `https://api.anthropic.com/v1`), and `anthropic=<url>` overrides the base. An `anthropic` URL takes `https`, or `http` only for a loopback host (`127.0.0.1`, `::1`, `localhost`), so the key never travels in clear text: anything else exits 2, `the anthropic models list needs https unless the host is loopback`, and nothing is written. A hand-edited record that breaks the rule still loads, and a start of it exits 2 with the same text before any request. `openai` keeps plain `http`, because it sends no key. `anthropic` needs a secret bound to `ANTHROPIC_API_KEY` in the same configuration, else exit 2. A configuration may name any model when it is made. A start whose model (its `--model`, else the configuration's) has a models source asks the provider's list first, on the node that starts it: `GET <url>/models`, which uses no tokens; `anthropic` sends `x-api-key` and `anthropic-version: 2023-06-01`, `limit=1000`, and follows `after_id` while `has_more`. A model matches as listed, or with its first `/` segment removed. A model not listed exits 3, `model <m> is not in the models list of <kind> at <url>`, and no session starts. A provider that cannot be reached (refused, no DNS, 5 s, a status other than 200) prints `warning: cannot check model <m> at <url>: <reason>` on stderr, and the start goes on; `--json` carries `warnings`. A tailnet start’s model check uses the delivered key. The key goes only in the list request's header, never in an argument, log line or warning. With no models source, or no model, nothing is checked. The page shows no warnings.

| Sub-verb | Does |
|---|---|
| `op tool add <host> <tool> [--adapter claude\|codex\|pi\|agy\|agy-acp\|terminal] [--path <path>] [--arg <arg>]... [--dir <folder>]` | find the tool on `local` or a container host and record it (on a container host, only path and version facts are recorded). A node host exits 2 with hint `tools are global: op tool add local <tool>` |
| `op tool ls [<host>]` | list the recorded tools (local by default; for a node host, lists the global tools); reads `hosts.json` only, so it works on a stopped host |
| `op tool show <host> <tool>` | show the record and each configuration (global for a node host); `--json` gives the record |
| `op tool config add <tool> <config> [--project <project>] [--model <m>] [--arg <a>]... [--env NAME=value]... [--file <name>=<path>]... [--secret <name>=env:<VAR>]... [--models-from <openai=url\|anthropic[=url]>] [--default]` | add or replace a global configuration on the chief, or a project-specific configuration with `--project` (`--default` cannot be combined with `--project`); requires login |
| `op tool config rm <tool> <config> [--project <project>]` | remove a global configuration (or a project-specific one with `--project`) and name its affected sessions; requires login |
| `op tool config default <tool> <config>` | choose the default global configuration; requires login |
| `op tool rm <host> <tool>` | remove the tool from `local` or a container host and name sessions started with the tool. A node host exits 2 with hint `tools are global: op tool rm local <tool>` |

In tool and configuration args (`--arg`) and configuration env values (`--env`), every literal `{home}` resolves to the launching node’s `HOME` at each launch, including resume. Env names are unchanged. Without `HOME`, the token stays as typed. Storage, copies, tool listings and `op ps --launch` keep the literal value.

Configurations live as `configs` on the tool record, with `default` naming one of them. The first becomes the default; `--default` or `op tool config default` moves it. Removing the default while others remain exits 2 with a command to choose another; removing the last clears the default. Listing prints `(default)` after its name, plus model, args and plain env. Older op versions cannot load a `hosts.json` with `files`; an older node ignores start-frame files and pi may exit for missing models. Run `op release add <build>` on the chief. A configuration name follows the tool-name rule. `--env` repeats, takes `NAME=value`, and permits names matching `[A-Z_][A-Z0-9_]{0,63}` except `OP_*`. These values are plain config and visible in listings; keep secrets out of them.

`--file <name>=<path>` repeats for pi tools only. It reads the path on the machine running the CLI and stores its text as `files: [{"name", "content"}]`. Text listings show `files: models.json` without content; JSON includes the content. Files are plain configuration, like `--env`: keep keys in bound secrets and refer to them as `$VAR` in the file. Names match `[A-Za-z0-9][A-Za-z0-9._-]{0,63}` (no paths), must be unique, and there may be at most 8. Content must be UTF-8 without NUL, totaling at most 64 KiB. Files cannot be combined with `--env PI_CODING_AGENT_DIR=...`. Invalid files or a non-pi tool exit 2 and save nothing; an unreadable path exits 3 with `cannot read <path>: <reason>`.

`--secret <name>=env:<VAR>` repeats and records only secret names and variables, shown as `"secrets":[{"secret":"anthropic-key","env":"ANTHROPIC_API_KEY"}]` in JSON. Plain names (descriptor delivery), two bindings to the same variable, and bindings on a terminal tool exit 2.

The config verbs require a running local node and `op owner login`, as `op project create` does. No login exits 14; a worker exits 13 on every tool verb. A chief adds, removes or chooses a default configuration. The authz table decides access for every carrier. A missing record or configuration exits 3. These verbs do not copy definitions to other nodes.

`op tool ls --json` gives `{"host":"local","tools":[{"name":"pi","configs":[{"name":"local","model":"<model>","args":["--thinking","high"],"files":[{"name":"models.json","content":"<plain config text>"}]}],"default":"local",...}]}`. `config add --json` gives `{"tool":"pi","config":"local","updated":false,"default":"local"}`; `rm` gives `tool`, `removed`, `default`; `default` gives `tool`, `default`.

A successful removal checks the host node’s `ps` rows, including running and ended sessions that have not been cleared. `op tool rm local pi` prints `sessions started with pi on local: local/pi-1, local/pi-2`; JSON adds `affected`, an array of session targets (empty when none match). If the session check fails, removal still succeeds and prints `sessions not checked: <reason>`; JSON has `affected_note` and omits `affected`. `op tool config rm pi anthropic` lists only sessions started with `pi · anthropic` and adds `they cannot resume with this configuration`. Its JSON adds the same affected fields to `tool`, `removed`, and `default`. Removing a tool leaves a session with no configuration able to resume from its recorded path and args while that executable still exists.

**Global tools and configurations.** Tools and their configurations live once, on the chief's `local` row, and reach every joined follower node in its `config.pull` bundle (the chief's change nudges online peers). `op tool add|rm <node-host>` exits 2 (`tools are global: op tool add|rm local <tool>`). `op tool config add|rm|default` take no `--host` and edit the chief's global record (refused on a pinned node). On startup, an unpinned chief automatically folds any legacy non-local row tools into `local`, backing up `hosts.json` first to `hosts.json.pre-global-tools`: missing configs are added, identical ones are dropped, differing ones are logged as `config.migrate` warnings and kept in the backup, node rows are cleared of tools, and container rows keep only their path facts.

`add` asks the host's `op` to look for the one tool,
so it needs the host running with a current `op`; it fails with exit
codes and hints (6, 1, 3, 5). With `--path` the host's `op`
checks that the file there is executable and records that path; otherwise
`add` exits 1 and the error names the path. A tool the host does not have
exits 3; the hint names `--path` and, for a container host,
`add it to the project's environment: op project set <project> --env-tool <tool>=<version>`. A login shell on the host that fails to
run, or does not answer within 30 seconds, exits 1 and the error names the
cause. A second `add` of the same name updates its install details and exits 0; on `local` it keeps configurations and default.

`--arg` repeats. Each value is one argument of the tool's launch, kept in order as
`args` in the record (a string array, left out when empty): `op tool add local
claude-haiku --adapter claude --arg --model --arg claude-haiku-5-5`. A start
launches the harness with the adapter's own arguments, then the record args, configuration args, effort args and finally the
start's own `--model` (or the configuration's model), so a `--model` on `op start` still wins. `op start <host>
claude-haiku --dir <dir>` finds the record by name and builds the launch from
its adapter. `meta.json` keeps the name and `args`, so `op resume` and `op attach`
launch the same way, the terminal too. `--arg` values reach the chief's prompt, `meta.json`, the process list and `op tool ls`, so keep secrets out of `--arg` and use `op container set --secret`. For `codex` the headless launch puts the arguments after `app-server`, and the terminal launch puts them before the flags `op` adds. `op tool ls` prints each tool as
`name  path  version  adapter  args` (arguments with a space quoted; none when
empty), and `--json` gives each record with `args`.

A **terminal tool** has the adapter `terminal`: `op tool add local htop
--adapter terminal [--path <p>] [--arg <a>]...`. `op` speaks no protocol to it:
the tool runs on a pseudo terminal the node holds, with `args` after its path,
and the record's `adapter` is `terminal`. The `--version` probe stays; a tool
that fails it is recorded with version `""`. A terminal tool is hand-editable
as `"adapter": "terminal"` and `args` in `hosts.json`. A node older than this
release ignores `args` and fails an unknown adapter as `bad_params`.

`--dir <folder>` sets the tool's default folder: the page's New session form starts
there, and you can still change it in the form. It must be absolute on the host
(`/home/dev/work`, `C:\Users\alice\work`) and is a start folder only; it grants
nothing. It is kept as `dir` in the record and shown in `op tool ls --json`.

```json
{"host": "exp1", "tool": {"name": "claude", "path": "/home/dev/.local/bin/claude", "version": "2.1.3 (Claude Code)",
 "adapter": "claude-stream-json", "added_at": "2026-10-24T12:01:00Z"}, "updated": false}
```

On Windows `add` looks for the tool on the node's `PATH`, trying each `PATHEXT`
extension, and does not run a shell. `--path` takes an existing file whose
extension is in `PATHEXT`.

`ls --json` gives `{"host": "exp1", "tools": [{"name":"shell","adapter":"terminal","builtin":true}, <records>]}`. `rm --json` gives
`{"host": "exp1", "removed": "claude", "affected": ["exp1/claude-1"]}`; a tool that is not recorded exits 3,
and the hint is `op tool ls <host>`. Each sub-verb on a host that is not in
`hosts.json` exits 3; the hint is `op node ls`, or `op node add <host>` to register a machine on the tailnet.

## `op topic`

```
op topic new "<title>" [--agent <name>] [--project <name>] [--brief <file> | --post <file>] [--issue <N> [--workflow <name>]] [--tool <name>] [--model <name>] [--effort <level>] [--json]
op topic ls [--json]
op topic show <id> [--json]
op topic log <id|general> [--after <n>] [--json]
op topic members [--json]
op topic audit <id> [--after <n>] [--json]
op topic rename <id> "<title>" [--json]
op topic done <id> [--force] [--json]
op topic reopen <id> [--json]
```

`op topic new "Acme" --workflow develop --issue 42` persists `workflow` and `issue`
and gives the PM `run develop on #42` as its first message, unless `--brief`
is given. With `--issue 42`
alone, the topic records the issue and the PM starts plain chat. The CLI requires
`--issue` whenever `--workflow` is given.
The workflow must match `^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$` and the issue must be
positive. Wire errors are `bad_params`. Validation precedes token spending and
allocation. Creation does not fetch issues or shell-expand names. Resume/reopen
never repeats this brief. A PM's `topic.new` remote join rejects workflow/issue, agent, brief, project, tool, model and effort.

`op topic new "Acme" --agent planner --brief brief.md` gives the PM the named
agent's instructions and the file's text as its one first message. The agent is
resolved on the local node, verified and recorded in the PM's session folder;
`op ps --json` shows `agent` and `agent_revision`. Resume/reopen replays that
snapshot and never sends the brief again. The brief must be a nonempty UTF-8 file
of at most 65536 bytes; directories and `-` are refused. Invalid files exit 2
and name the file before a topic is created. An unknown agent exits 3 with
`run: op agent ls` and creates no topic. `--brief` may go with `--workflow` and
`--issue`: the topic still records both, and the brief replaces the
`run <workflow> on #<N>` line as the one first message.
With neither a file nor a workflow/issue pair, the PM starts plain chat.

`op topic new "Check" --brief b.md`, where `b.md` starts `@acme run my-check` and
`acme` is a project of this node, binds the topic to `acme` and drops `@acme` and
the space after it from the first message; Pulse posts route the same way.
This applies only without `--project`, `--workflow`, `--issue` and `--agent`.
A project with one node and no container host (scope `local` or unset)
gets no PM: `project.start` starts its worker on its node, as
`op project launch <node>/acme "run my-check"` does, with its secrets and MCP
grants, and the topic's `lead` is that worker (`<node>/<name>` on a peer). The
worker stays a worker. Its own `op send chief` reaches the root chief. A
global project, a container project, or a brief given with a quote, `--tool`,
`--model` or `--effort` gets a PM bound to the project. A token that names no
project leaves the brief as it is. A start that fails closes the topic and
exits with the start's error.

`op topic new "Chief · Morning briefing · 2026-12-18" --post b.md` makes a post:
an open topic with `"lead": ""` that starts no session. The file follows the
`--brief` rules (nonempty UTF-8, at most 65536 bytes, no directory or `-`). Its text
is log row 1, `{"kind":"message","id":"post/<id>","from":<caller>,"to":"operator",...}`,
from `operator` or from the chief that ran it. `--post` with `--brief`,
`--workflow`, `--issue` or `--agent` exits 2. The owner's first
`op send chief --topic <id> "<text>"` starts the PM, gives it the post text from
the row's author as its first message, then delivers the owner's text. An owner `op topic reopen` of a done post with no PM starts its PM the same way, post first.

`op topic new "Acme" --project acme` records the project name in `project` and
names it in the PM's instructions. For a local project, `project_dir` records the
folder after the same checks as `project.plan`, with `~` expanded and symlinks
resolved. The PM's instructions tell it to start workers there with `--dir`.
For a global project, the record omits `project_dir`.
`op topic new "Acme" --project acme --issue 42` records `project` and `issue`
in `op topic ls --json`.

A second `op topic new --project P --issue N` returns the topic `P-N` (exit 0) and sends no first message; send it with `op send --topic`. It ignores `--workflow`, `--agent`, `--tool`, `--model` and `--effort`. `op topic show|log|audit|rename|done|reopen` and `--topic` take a full id, `P#N`, or the last 6 hex of a random id.
The PM keeps its topic folder as cwd and receives no project secret, tool,
binding or container setting. Reopen keeps the recorded name and folder in its
instructions. An unknown project exits 3 with `run: op project ls` and makes no
topic; `--project default` exits 2, `the default project is implicit`.

`op topic new "Acme" --tool agy --model claude-opus-4-6 --effort high` overrides the
PM's tool, model and reasoning effort for that one topic and records them on the
topic (`lead_tool`, `lead_model`, `lead_effort`, omitted when unset). Any subset of
the three flags overrides only the given fields; without them, creation and topic
JSON are unchanged. `--tool` accepts `claude`, `codex`, `pi` or `agy` (default the
tool `op chief set` recorded); a different `--tool` drops the chief folder's recorded
tool configuration while a matching tool keeps it. `--model` overrides the tool's
default model: syntax is checked before creation (exit 2), and when the resolved
tool configuration sets `--models-from`, an unlisted model exits 3 before creation;
without `--models-from`, an unknown model is caught by the harness on turn 1 when
`--brief` or `--workflow` is passed (exit 1 `unknown_model`, topic closed)
or on the first message in plain chat, matching `op start --model`. `--effort` sets
the reasoning effort for tools whose adapter takes it (`claude`, `codex`, `agy`);
an unsupported level or a tool that takes no `--effort` (`pi`) exits 2 with a hint
naming the valid values. Chief-folder, tool, model and effort validation run before
topic creation, so invalid choices create no topic. `op ps` shows `tool`, `model`
and `effort` for the PM, and `op resume` and `op topic reopen` restart it on the
recorded values. The PM's permissions do not change with its tool (`role` stays
`lead`). A PM's remote `topic.new` join rejects `tool`, `model` and `effort`.

Legacy labels remain readable; explicit reopen of a legacy record with no PM
creates one only for the proved local owner. A chief is refused with the record
unchanged; it starts a topic through `topic.new`.

A topic is one PM conversation and its bound workers. The node gives each topic one id and stamps it on the messages about the work, so a message is grouped by the work and not by a session. A topic is also the reach between its workers: two workers of this node that the node bound to the same open topic may `op send` and `op ask` each other with no pair. The node reads its own binding; no caller's id, body or flag grants reach, and the operator or a chief binds a worker. Unbound starts and first sends stay in main/general and create no topic. PM-started workers inherit the PM’s topic. Remote starts register in the coordinator’s topic without shadow labels. A message body or a flag cannot set the topic of a message.

Topics are always on.

- `new` makes an open topic and prints its id. `--json` gives the record. `new` starts the topic's PM, except with `--post` (the owner's first send starts it) and when `--project` and `--issue` name an existing topic, which is returned as it is (a done one is reopened): the PM is a separate conversation context run from the chief folder (`op chief set`) in `<chief folder>/topics/<id>/`. The record's `lead` is the session, `lead-<last 6 hex of the id>`, or `lead-<N>-<P>` for an issue topic. Optional `--tool`, `--model` and `--effort` override the recorded chief tool and defaults for this topic alone. The operator at the shell may pass it. The root chief runs it with no token. A topic's lead exits 13, `a topic's lead starts no chief; the chief or the owner does`. A worker exits 13. There is no limit on the number of live topic PMs. With no chief folder it exits 3, hint `run: op chief set`, and creates no topic. A failed start leaves the topic closed and prints the error. `op ps` shows the chief of a topic as a session with `lead_of` set. `op send chief --topic <id>` reaches it.
- `ls` lists every topic.
- `show <id>` prints the id, `status` (`open` or `done`; `open (waiting on owner)` when retained for owner input), the title, the `pm:` label (`-` means no PM) and one line per participant: its session as `<node>/<name>` and its harness. `--json` gives the record. With no id it exits 2, hint `run: op topic ls`.
- `log <id|general> [--after <n>]` prints the topic's message log in order, one line per entry: the time, `from -> to` and the first line of the text; `tool <name> ok` or `tool <name> failed`; `<session> started`, `stopped` or `resumed`. `general` is the log of messages that have no topic. `--after <n>` prints only lines numbered above `n`. With `--json` each line is one JSON object (`n`, `kind`, `time`, and the fields of its kind; see `topic.log` in PROTOCOL.md), and nothing else: no closing document. The log is `<state>/topics/<id>/log.jsonl`, append-only, readable with any tool.
- `rename` changes the title.
- `members` lists the PM and bound workers of your own topic on this node, yourself included (the launch instructions of a bound worker say to run `op topic members --json` to find its peers and to use each returned target with `op send`; they hold no topic id; a worker started on another node gets that line from its first resume, because the topic binding reaches that node after the start), one line each, `TARGET AGENT STATE`, sorted by target. A bound session is listed with its state, an exited one included; for example `local/p  planner  idle`. `--json` prints `{"members":[{"target","agent","state"}]}` and no other key but `trace`; `agent` is `""` with no agent. It takes no topic id: the node reads `topic` from your session record, falling back to `lead_of` for a PM, so a worker cannot name another. With neither a bound nor a led topic it exits 3, `no topic: you hold no topic on this node`. A worker may run it.
- `audit <id> [--after <n>]` prints the lifecycle audit of a topic: who started, stopped, resumed or killed a session of it, one row per line, `N TIME ACTOR ACTION TARGET OUTCOME COMMAND` (`ACTOR` is `role@node[/session]`; `ACTION` is `start`, `stop`, `resume` or `kill`; `OUTCOME` is `ok`, `denied`, `failed` or `pending`; `COMMAND` is the canonical command of a start, shell-quoted for display, else `-`). It reads every page; `--after <n>` prints only rows numbered above `n`, and a negative `n` exits 2. `--json` prints one object per row and nothing else. The audit is `<state>/topics/<id>/audit.jsonl`, append-only, and it stays when the topic is done or a session is killed. It holds no message text, no secret and no error text: the command of a start is built by the node from the validated request, never from a shell, with the message shown as `<message omitted>`, and `--secrets`, the environment, credentials and the tool's raw arguments are never written. A refused control of a topic session is a `denied` row; a refusal the node cannot tie to a topic stays in the authz log. If the node cannot write a row, it refuses the action (`cannot append topic audit for <id>`). `general` is not a topic: it exits 2. A worker is refused (exit 13). A start of a worker on another node gets no row on the serving node, because the topic is bound after the start; the coordinator's later stop, kill and resume of it do. The audit fails closed for session actions except the owner's own `op stop`: if the topic folder cannot be written (a full disk, an unwritable folder), a start, resume or other stop of a topic session is refused with `cannot append topic audit for <id>`, while the owner's `op stop` of a worker (and the page's owner-signed Stop) still stops it, leaves no row, and writes an error-level line to the node log; `op node down` still works. The message log (`op topic log`) is unchanged.
- `done` checks the `/work` tree of every container or VM of the topic (by topic label, whether rowed in `hosts.json` or rowless, across every `driver:*` engine) using `worker.status` (changed/untracked files, stash entries, and commits not pushed to `origin`; for `default`/unmatched projects, any file in `/work`; a mounted `/work` is not checked, because its files stay on the host). Disposable test boxes carrying `com.barelyworkingcode.op.test-run` skip the check. If any container is dirty or cannot be verified, that container is kept, `done` exits 1 naming each container and reason with hint `run: op topic done <id> --force`, and the topic stays open (its PM and sessions untouched). With `--force`, work checks are skipped and all topic containers are discarded (`--force` applies to containers on this node and online peers; a container on an offline peer is retried later without `--force`, so a dirty one stays on that peer until it is removed on that host with `op container rm <host> --destroy --yes`). When all containers are clean (or `--force` is passed), `done` stops and destroys each container whatever runs inside it (a running session does not block; no archive is created on VM engines; the project cache stays), then tries to stop every remaining worker that holds the topic and its PM, clears any retained owner wait, closes the topic and unbinds its local sessions even if a stop fails. Each failed stop prints `warning: could not stop <target>` on stderr; `--json` also includes a `warnings` array in the closed record response. A worker on a node that cannot be reached prints no warning: its node goes in the record's `pending_reap`, and the node retries every 2 min until the container is gone, then clears the entry (dropped 7 days after `closed_at`, or `OP_TOPIC_REAP_TTL`). A session that no longer exists counts as already stopped. Audit failures still prevent the affected session stop, but do not prevent closing and unbinding the topic. The record keeps `lead`, so a reopen brings the same PM back. A topic closed twice is not an error. Only the operator or a chief on this node may run it, a topic's PM included; a worker or a caller with no proof exits 13. Nothing else closes a topic: a worker that ends, `op kill`, a node restart and a PM that fails never do. Each destroyed host prints `removed worker <host>`; `--json` lists them in `containers` and warnings in `warnings`. `op topic show` prints `pending removal: <node>` when a peer is pending. A topic with no container closes directly.
- `reopen` moves a done topic back to open and prints `reopened <id>`; `--json` gives the record, with `reopened_at`. It deletes nothing: the log and participants stay, workers stay unbound (`op send <worker> --topic <id>` binds again). An open topic with a PM answers its record, exit 0. A topic with no PM (a post, or a legacy label), open or done, gets its PM, and only from the owner; a post's PM gets the post text first. Only the operator or a chief on this node may run it; a worker exits 13. A reopened topic stays open until `op topic done`, even when every member has ended. If the record names a `lead` that has ended, reopen resumes it on its earlier session, without a chief count limit. A topic's PM that runs `op topic reopen` on a topic that has a PM exits 13, `a topic's lead resumes no chief; the chief or the owner does`. A `lead` whose session was removed is cleared and the topic reopens with no chief. Binding a worker to a done topic reopens it but resumes no PM.
- An unknown id exits 3, `no topic <id> on this node`. A worker that runs any `op topic` verb but `members` exits 13; the node logs the decision.

Completed worker answers are message rows too, including the first answer without
`op send chief`. Text output reads, for example, `<time>  local/w1 -> operator  hello`;
JSON retains the reply ID and full stored text, and `entries` `{"first","last"}`: the worker transcript entries of that turn (left out on a session's first reply after a node restart). Repeated text on another turn is
another reply. Renaming or closing a topic keeps its log; a late answer may append
to closed history without reopening it. A PM's reply is a message row too: at the end of each PM turn with reply text the log gains
`{"kind":"message","id":"reply/<PM guid>/<turn>","from":"<node>/<PM>","from_session":"<PM>","to":"operator",...}`, cut to 128 KiB,
after that turn's tool rows. A PM turn that took an owner message (`op send`, or an owner `op answer`; not the post itself) sets the topic's `bumped_at` (RFC 3339 UTC, left out until set) in `op topic ls --json`; so does an `op ask` by the PM or a worker of the open topic when the topic is held on the asking session's node (a worker bound from another node forwards its ask, which does not bump the coordinator's topic), and `op topic done` sets it to `closed_at`. Worker replies and `DONE` reports do not. Only messages sent while bound to a topic appear in its topic log.
An `op send` by the owner, a chief or a topic's PM to a worker on another node is logged on this node too, in the newest open topic that lists the worker; a PM's goes in its own topic only, with no `id`.

The PM leads one change and reports to the root chief. It follows the supplied brief or starts plain chat,
coordinates workers and writes no code. Its separate conversation context reads its
own transcript with `op peek "$OP_SESSION" -n 200`, not `op peek chief`.
The PM suffix overrides inherited root-chief identity and recovery instructions.
Authority stays unchanged. JSON `lead`, session metadata `lead_of`
and session names `lead-<suffix>` remain compatibility names; a PM's stored role is `chief`.

A random id is the first 8 hex characters of the node's own id, a dash and 32 random hex characters (16 random bytes), so two nodes never make the same id and a random id cannot be guessed. An issue topic's id is `<project>-<issue>`. Random ids made before this form have 6 random hex characters and still work. The title is cut to one line of 80 characters. The record is `<state>/topics/<id>/topic.json`: `id`, `title`, `status`, `waiting_on_owner` (always a boolean), `participants` (`session`, `harness` and, when the worker started with one, `agent`), `workflow` (when assigned), `issue` (when supplied, with or without a workflow), `project` (when supplied) and `project_dir` (the resolved folder for a local project, omitted for a global project), `lead` (empty for a legacy label, otherwise the session of the topic's PM; it stays when that PM stops, is removed or the topic closes; delivery to an unavailable recorded PM refuses without clearing it, and only explicit `op topic reopen` clears it when the session is gone), `lead_tool`, `lead_model` and `lead_effort` (left out unless `--tool`, `--model` or `--effort` was given), `created_at`, `last_message_at`, `closed_at` and `reopened_at` (each left out until set), and `pending_reap` (the nodes whose containers a close left to remove; left out when empty).

**A worker's topic.** A worker a topic's chief starts with no `--topic` joins that chief's topic; the node reads the chief's own record, so its workers can message each other and the chief. A worker holds one current topic, kept in its `meta.json` as `topic`; it survives `op resume`. A plain `op send` keeps the topic. Messages the operator or the chief sends to a worker carry the worker's topic; a worker's messages to another worker carry the sender's topic and never bind a worker with no topic into it, so only the operator or a chief moves a worker in. Every `op send` to or from a worker, and every ask between two workers, is a line of the topic log. Topics are node-local. A peer's worker's message is stamped with the coordinator's open topic by matching its qualified participant identity; multiple matches refuse with `bad_params`, `worker belongs to multiple open topics`. Other tailnet callers carry no topic.

**`--topic <id>`.** `op send <worker> --topic <id>` and `op start ... --topic <id>` move the worker to that topic. The topic it leaves stays open. A done topic is reopened. Only the operator or a chief on this node may pass it: a worker or a caller over the tailnet exits 13 and nothing changes. `op start <host> ... --topic <id>` lists a worker on another host in the topic on this node. An unknown id exits 3 before any session starts; a join failure after the start exits non-zero and names the target and says when the first message was not sent. `op send <chief> --topic <id>` as the operator labels the message with that topic and binds nothing.

**Closing.** A topic closes only when the owner, a chief or its PM runs `op topic done <id>` (the page's Mark done runs it). It never closes by itself: not when its workers end or are killed, not when a PM exits or fails to resume, and not at a node restart or upgrade, which suspends its sessions and keeps the topic open. A topic with no worker is valid, a plain chat with its PM. Topic membership adds no stop or kill refusal: the owner (page or CLI), chief and PM may stop or kill members under the normal control permissions. Stopping or killing a member leaves the topic open. `op cancel` and `/clear` stay allowed. While a close runs, a bind to that topic fails with `topic <id> is closing; retry after it finishes`.

When a local worker ends with any pending `op ask`, including `--no-forward`, its current topic retains `waiting_on_owner: true`. This single marker survives worker removal, node restart and later close checks; it does not archive questions. A worker without a topic retains nothing.

Reply with `op send chief --topic <id> "Proceed"` to clear that topic's marker after delivery is accepted. Rejected sends and messages from workers or chiefs do not clear it. The reply does not dismiss the worker's questions or immediately close the topic while the chief handles it; normal close checks apply afterward. `op topic done <id>` clears the marker and closes even if session questions remain. Explicitly completed topics are not reopened by old questions; answering an ended worker remains refused.

A worker's `op ps` lists only its own row; a worker of a peer node gets an empty list with exit 0. The operator, a chief and any caller a peer stamps other than `worker` see every row. `op ps` adds a topic column after the title; a session with no topic shows `-`. `op ps --json` rows always carry `topic` (`""` when none).

## `op usage`

```
op usage [--json]
```

`op usage` asks this machine's node for the rate-limit windows of each tool that reports them (Claude, Codex and agy today), from the node's `usage` method (docs/PROTOCOL.md). Claude's
windows come from the rate-limit events of the sessions the node already runs, with no prompt, and are kept in `~/.op/usage-observed.json` across a node restart. When they are missing, incomplete or older than the interval, the node runs
`claude -p /usage --output-format json --no-session-persistence` (no token); failing that, the status-line file answers for any window (5 hr or 7 day) not observed live. On the chief node the readings also include the claude turns of its peer nodes (the `tag:op-worker` and pinned `tag:op` nodes relay each report there, assuming one Claude account across the mesh). Codex reads `codex app-server`. `agy` runs `agy -p /usage --output-format json` using the cached `agy` login and is listed only when `agy` is installed and signed in (omitted when absent, signed out, or `OP_USAGE_POLL=off`). One line per tool and window, each tool's windows grouped by pool (agy: Gemini, then 3p) and shortest first within a pool: `<tool>  <window>  <n>% used
  resets <time>` (`stale` is added for a reading older than the interval); a tool with no windows prints `<tool>  no reading`.
`--json` prints the node's object, `{"tools": [{"tool", "label", "windows": [{"name", "label", "used", "resets_at"}], "taken_at", "stale"}]}`,
with `windows` an empty array when there is none. The operator, chief and lead may run it; a worker exits 13. An unknown flag or an extra argument
exits 2. `OP_USAGE_POLL=off` in the node's environment stops every read: non-optional tools answer with no windows, optional tools such as `agy` are omitted, and nothing is logged.
The node reads every `OP_USAGE_INTERVAL` (default 5m) only while someone watches: a one-shot `op usage` keeps reads going for one interval, and the page keeps them going while it is open (a hidden tab too, until its connection closes); after that the node makes no vendor call until the next request, which wakes a fresh read.

## `op version`

`--version` is an alias for `op version` and also accepts `--json`.

`op version` prints one line: `op` and then `v0.7.0 abc1234 linux/arm64 built 2026-10-30T05:58Z`. The build time is UTC, to the
minute. `--json` gives `{"version", "commit", "os", "arch", "built"}` and the `trace` every `--json` document has, with `built` in RFC 3339 to the second, such
as `2026-10-30T05:58:00Z`. `scripts/build.sh` reads the clock once per run, so every target of one run shows the same
time. A build made without the stamp, such as a plain `go build`, gives `unknown` in both forms, as `commit` does.
A swap compares the version, never the build time, so two builds of one commit with
different `built` times match. `op ps`, `op node ls` and `op node top` do not show it.

