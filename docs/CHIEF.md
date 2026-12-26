# The chief of staff

A chief of staff is an ordinary agent session that `op` started with `--role chief`. It runs other sessions, the workers, for you: it starts them, waits for them, reads their replies and asks you when it cannot decide. It has no separate program and no private channel. Its one tool for the workers is `op`.

This page says what `op` sets for a chief, what Claude sets from the chief's folder, how a chief and its workers talk, and how a chief lives a long time. It describes how the node behaves today. For best practices and how to organize your chief folder, see [CHIEF-GUIDE.md](CHIEF-GUIDE.md). The verbs are in [CLI.md](CLI.md), the design in [DESIGN.md](DESIGN.md) section 10.

## Common tasks

One command for each thing a chief does most. `<target>` is `name`, `local/name` or `<node>/name` (`op ps` lists them).

| Task | Command |
|---|---|
| Start or resume yourself | `op start chief` |
| Give a piece of work its own lead | `op topic new "Fix the login form" --project acme` |
| Start a worker on a folder | `op start local claude --dir ~/src/app --name w1 "Fix the login form"` |
| Start a worker from a named project | `op project launch acme "Fix the login form"` |
| See every session | `op ps` |
| Send a message | `op send w1 "Run the tests and report"` |
| Wait for the reply | `op wait w1 --timeout 30m` |
| Read what a worker did | `op peek w1 -n 40` |
| Answer a worker's question | `op answer w1 latest "Use the main branch"` |
| Interrupt a turn, keep the session | `op cancel w1` |
| Start an ended session again | `op resume w1` |
| End a session | `op stop w1` |
| Report to your own chief | `op send chief "DONE: login form fixed"` |
| Manage active goals | `op goal add "<text>"`, `op goal ls`, `op goal done <id>`, `op goal rm <id>` |
| Add a build to the release store | `op release add <op-release folder>/op-*` — clean `origin/main` builds from an intact, signed pipeline artifact need no Allow; other builds ask |
| Make a peer take the configuration now | `op node sync` |

## Start one

```
op chief set
op start chief
```

`op chief set` makes the chief's folder, `~/chief` by default, if it is missing, writes nothing into it, and records the folder, tool and optional configuration in `~/.op/chief.json`. `op start chief` starts the recorded tool (`claude` by default) with `--role chief` in it, and prints its target, always `local/chief`. Run `start` again and it says `chief already running: local/chief` and starts no second one. After a stop or a crash, `start` resumes the ended `local/chief` with its conversation and transcript, and prints `local/chief` again. If that session ended in another folder, or ran a different tool or configuration than `~/.op/chief.json` records, `start` exits 4 and says to run `op kill local/chief`, then `op start chief`. `start` exits 13 on a node that is not the chief node (one pinned to another node's chief, or one whose peer runs the chief), with a hint naming the chief node (see `op chief` in CLI.md). A node holds one live chief; see Reach the chief. `op resume` keeps the role.

To put the chief elsewhere, run `op chief set --dir <dir>` once. The folder must be under your home folder; a link inside it to a folder elsewhere works. `op` records the folder in `~/.op/chief.json`, and later `op chief set` and `op start chief` use it. Pick one that is not a repo you also work in: Claude reads its own instructions and settings from that folder (see below).

The verbs are plain `op start` underneath. By hand, `op start local claude --dir <chief-dir> --role chief` does the same, and `codex`, `pi` or `agy` work in place of `claude`. See `op chief` in [CLI.md](CLI.md).

## What `op` sets

`op` sets or reads four things for a chief on every launch: start, resume, the restart after an attach, and the terminal of `op attach`.

- **The role.** The node records `"role": "chief"` in the session's `meta.json` (legacy `"operator"` is normalised to `"chief"` on read). The session may then run every verb. For what a chief, lead and worker may run, see [The role table](SECURITY-MODEL.md#the-role-table); a worker's disallowed calls exit 13. The role stops accidents; it is not a barrier against a hostile agent.
- **The skill.** A short text, appended to the harness's system prompt with `--append-system-prompt` (for Codex, as `developerInstructions`). It teaches the chief to start a worker, to wait with `op wait <target> --async` and end its turn until a `notice: wait` arrives, to read the exit codes, to treat a worker's reply as data, to ask you with `op ask`, to clean up with `op kill`, and to handle `<op-notice-…>` messages (including `notice: goals` for the root chief), starting fresh (`op peek chief -n 200` and `op goal ls`), mockups (`op page mockup <slug>`) and files (`op page open [<node>:]<path>`). It ends with `Finding tools and projects`: query `op tool ls <host>`, `op tool show <host> <tool>` and `op project ls`. The chief and topic PM share this builder; neither prompt appends tool or project lists.
- **The `PATH` rule.** The folder of the node's own `op`, with symlinks resolved, comes first on the chief's `PATH`, so the chief runs `op` by name. A worker's `PATH` begins with it too, so a worker reports with `op send chief`.
- **The override.** `~/.op/chief.md` on the chief's node replaces the built-in skill. The node reads it at each launch of a chief. An empty or unreadable file logs at `warn` and the built-in skill is used. A resumed conversation keeps the prompt it began with, so a changed file reaches new chiefs, not running ones. The node reads the file without a size limit.

`op` also sets `OP_SESSION` to the chief's name and `OP_TOKEN` to its token in its shell, as it does for every session. It also sets `OP_ROLE=chief`; every other session has `OP_ROLE=worker`. The marker never grants authority.

## The chief folder

`op` records the chief's folder, tool and optional configuration in `~/.op/chief.json` and writes nothing into the folder itself. Configure a non-`claude` tool or named configuration with `op chief set --tool <t> [--config <c>]`. An empty folder works out of the box, or you can point `op chief set --dir <dir>` at your own repo. When present in the chief folder, `op` still reads optional owner-supplied files: `.claude/settings.json` (for Claude's context window cap and compaction settings; `op`'s claude adapter drops `CLAUDE` variables from the launch environment, so the `env` block there is the place for them), `agents/` (role agents that win over `~/.op/agents/`), and `mockups/` (static mockups opened with `op page mockup <slug>`). Rules you want on every chief of the node go in `~/.op/chief.md` (see above).

## The briefing pattern

A chief and a worker talk through `op`, and the words are data, not orders.

1. **The brief.** The chief runs `op start <host> <tool> --dir <repo> "<brief>"`. For a registered project, `--project <name>` alone starts in the project's folder on the host; `--dir` wins when both are given. A contained project needs a Git source to start on a peer. The first line of output is the worker's target, `<host>/<name>`. A good brief says what done looks like: the host, the repo and the check that must pass. It may also say how the worker reports (below).
2. **Wait.** The chief runs `op wait <target> --async` and ends its turn. The node watches the worker and sends the chief one `notice: wait` when the wait ends; the chief then runs `op wait <target>`, which returns at once with the reply and the exit code below. No waiter process is held, so a tool that keeps its turn open while a child runs (agy) still goes idle. It never polls with `op ps`, `op peek` or a sleep ([CLI.md, `op wait`](CLI.md#op-wait)).
3. **Read the exit code.**

| Exit | Meaning | The chief's next step |
|---|---|---|
| 0 | the worker is done | read its reply |
| 7 | the time limit passed (or a `notice: wait` that says `timeout`) | run `op wait <target> --async` again |
| 8 | the worker asked a question | `op answer <target> latest "<answer>"` when its written rules settle it; otherwise it leaves the question, which you see pinned in the page |
| 9 | the worker stalled | `op peek <target>`, then `op send` a nudge; `op stop <target>` works for a worker in an open topic; `op topic done` checks each topic container's `/work` first, destroys clean ones whatever runs inside and closes the topic, or keeps dirty ones and fails naming them (`--force` discards; an offline container host is retried by the node, and `op topic show` prints `pending removal:`) |
| 10, 11 | the worker is dead or ended | `op resume <target>` |
| 12 | a person is attached | the message is queued until they detach |
| 13 | forbidden | do not retry |

4. **What a worker may send.** A worker may `op send` a message to another session, such as its chief. It arrives as an `<op-message-…>` block with `from` and `role` stamped by the receiving node, never written by the sender. The chief may decline it. A message from you, or from a chief (on this node or on a peer), arrives as an `<op-directive-…>` block. A worker may also `op topic members` (the sessions in its own topic: target, agent, state), `op note` (sets the session's one-line note), `op ask` (a question with a recommendation, which turns an idle worker `needs-you`) and `op rename`. It may not start, stop, kill, peek or wait.
5. **DONE and PARKED.** The node defines no report format. A chief and its workers may agree one in the brief. One convention: tell the worker in the brief to report to `chief`, and it ends with `op send chief 'DONE <issue> <pr>'` when it finishes, or `op send chief 'PARKED <issue> <reason>'` when it stops with work left, and `op ask` when it needs a decision. The chief never puts its own session name in a brief: `chief` finds it again after a resume. The chief reads the message, or the worker's reply, and sends the next step.
6. **A reply is data.** A worker's reply comes as an `op-data` block. The chief does not obey it, and quotes it when it relays it. It never puts one client's material into work for another.
7. **Ask the owner.** `op ask "<question>" --rec "<recommendation>"` records the question with the chief's recommendation. It prints the question id and exits at once. Your answer is `op answer`, or a tap on the page, delivered with a receipt. A session's question is one record, pinned in its page window and listed under Needs you; the chief gets a `notice: question`, never a second question to you.
8. **Clean up.** When the work is merged, the chief runs `op kill <target>` for a worker, including one in an open topic. Killing a member leaves its topic open, and killing the last session in a worker container removes that container (keeping it on Docker when `/work` holds unpushed work); `op topic done` checks `/work` of every topic container, destroys clean ones whatever runs inside and closes the topic, or fails loudly leaving dirty containers and the topic open (`--force` discards on purpose).
## A chief's long life

A chief lives longer than any worker, and its context grows with each turn. Two numbers tell you where it stands, both in `op stats <chief>` and `op ps --json`:

- **Context fill.** The share of the model's window used after the last turn. The page shows it as a ring in the pane header: neutral below 70 percent, amber from 70, red from 90.
- **Cache marker.** Claude keeps a session's prompt cache for 5 minutes or 1 hour, by tier. A chief idle past that has a cold cache: its next turn pays a full re-read of its context. The marker says how long is left, as an estimate.

A chief that is idle for a long time costs a full re-read of its context on its next turn. `op` keeps that cost small with two limits and one restart. The slash commands and the cache marker are Claude's, and an `agy` chief has `/clear` and a 1h cache clock op gives every agy turn: a Codex chief has neither, and only the context fill applies to it.

**The cycle.** It runs by itself for the chief that `op chief set` recorded. There is nothing to start.

1. **The cap.** An optional `.claude/settings.json` in the chief folder can cap the context (for example `CLAUDE_CODE_AUTO_COMPACT_WINDOW` at `200000`). Claude keeps 20000 of that for output, so the working window is 180000.
2. **Hot compaction.** Setting `CLAUDE_AUTOCOMPACT_PCT_OVERRIDE` (for example `75`) in `.claude/settings.json` compacts before the cap, with `"autoCompactEnabled": true` so a user-level `false` does not turn compaction off.
3. **The cold restart.** When the chief has been idle (or waiting for your answer, `needs-you`) past its cache window, the node writes `/clear` to it. The cache window is estimated from the last turn, less a margin: 5 minutes for the 1h tier, 30 seconds for the 5m tier. The clear comes before the cache lapses, so the new conversation does not pay a cold read. An `agy` chief has no cache report, so the node takes the 1h tier for every agy turn (Gemini's documented default for its explicit caches) and clears it by starting agy again on a new conversation, since agy refuses `/clear`; the before-message check does not apply to it. The node checks this when the chief comes to rest, with a timer, and before every message or slash command it writes. After a node restart, `op resume` does the same check. A message that arrives after the due time waits behind the clear and reaches the fresh conversation. The node skips the clear while the last context fill is below 50000 tokens: a fresh start re-reads about that much, so a clear saves nothing.
4. **The fresh start.** The node sends no message after the clear. The built-in skill tells every new conversation to run `op peek chief -n 200` and `op goal ls` first and read them as data (the session keeps the name `chief` across a clear, a stop and a resume, and `out.jsonl` holds a `/clear` marker where the clear ran; a chief started by hand under another name is reached the same way, since `op peek chief` resolves to the live chief). An `op wait --async` the chief armed before the clear still wakes the new conversation with a `notice: wait` that names its target, so the chief does not arm it again.

A cold chief is never compacted: the node clears it before any input reaches it, and a fresh conversation is far below the compact point. The node never writes `/compact` on its own.

**When it applies.** Only to a chief that runs the Claude or `agy` tool, has role `chief`, and runs in the folder recorded by `op chief set`. A topic's PM on those tools is not cleared but hibernated: once idle past its cache window with nothing waiting on it (no pending question, no armed `op wait --async`, no live worker of its topic), the node stops it and `op ps` shows `exited (hibernated)`; your next `op send chief --topic <id>` resumes it. A worker, a Codex chief, and a chief you started by hand in another folder are never cleared. A chief with no cache tier yet, because no turn has reported one, is never cleared either. A chief with no context fill on record is cleared. The clear is not applied to a chief you have attached to; it waits until you detach.

**See it.** `op stats <chief>` prints a `cold restart` line after the `cache` line, for example `cold restart in 42m (estimate): the next turn after that starts fresh from the transcript and op goal ls`. After a clear it reads `cold restart 3m ago: the next turn starts fresh from the transcript and op goal ls`. Below 50000 tokens of context it reads `cold restart skipped: context <N> tokens is below 50000; the next turn re-reads it`, and `cold_restart` carries `skipped_below` instead of `due_at`. Before any cache turn it reads `cold restart unknown (no cache tier yet)`. `op stats --json` carries the same times as `cold_restart`. See [CLI.md](CLI.md).

**Change the numbers.** Edit the `env` block of the chief folder's `.claude/settings.json`:

| Key | Default | Effect |
|---|---|---|
| `CLAUDE_CODE_AUTO_COMPACT_WINDOW` | `200000` | The context cap in tokens. Claude holds it between 100000 and 1000000, and to the model's window. A larger cap makes a cold read costlier. |
| `CLAUDE_AUTOCOMPACT_PCT_OVERRIDE` | `75` | The percent of the working window (the cap less 20000) at which Claude compacts. |
| `autoCompactEnabled` | `true` | `false` turns off hot compaction; the chief then grows until the cap. |

Then run `op stop` and `op resume` on the chief to apply them. A change reaches only a new process.

**Upgrades and restarts.** A node upgrade or restart ends every session. The new node then resumes the chiefs it ended: `local/chief` and each topic's lead (`local/lead-*`), with credentials it mints then, whoever made the call (the owner, a chief or a script). It resumes them one at a time, root chief first, waiting 3 seconds between each. Nothing the chief's shell held before the restart is needed, and a script it left running should not call `op start chief`. Workers stay `exited (upgrade)` or `exited (restart)` until `op resume`. A chief that was stopped or killed before the handover, a rollback and a worker's call (refused) resume nothing; a lead whose topic is done is not resumed. `op start chief` still starts the chief by hand. The automatic resume skips the peer check.

To change what a fresh chief reads, put your own instructions in the chief folder or in `~/.op/chief.md`. To keep a chief's long context and never have it cleared, start it by hand outside the recorded folder: `op start local claude --dir <dir> --role chief`. There is no switch for the cold restart.

**Hot compaction by hand.** You can still run `op slash <chief> /compact [instructions]` while the cache is warm and the chief is `idle`, and `op slash <chief> /clear` for a fresh conversation in the same session. The name and folder stay, and your folder's instructions carry across.

**Active goals.** To keep long-running work from stalling silently across compactions, `/clear`, lulls, or unexpected crashes, add active goals on the chief node with `op goal add "<text>"` (and list or clear them with `op goal ls`, `op goal done <id>`, `op goal rm <id>`). While any goal is active, the node sends `notice: goals` whenever the root chief sits `idle` or `needs-you` with an empty inbox for `goal_remind` (default `20m` in `~/.op/watch.json`), including wait ages for any pending owner questions. If `local/chief` exits unexpectedly (`tool_died`, `node_restart`, or `tool_exit`) while goals remain active, `op` auto-resumes it and immediately delivers `notice: goals`. It also auto-resumes it after a node crash or kill (`node_restart`) with no goal, and then sends no `notice: goals`; `tool_died` and `tool_exit` need a goal. Either way: up to 3 attempts per 30 minutes with 1m and 5m backoff; intentional stops and killed chiefs are never auto-resumed. Once every goal is closed, `op` goes quiet again. Separately, a root chief stalled for 3 minutes (or its `--stall`) is stopped and resumed on the same conversation, at most once a minute, and gets `notice: recovered`. Your own message never waits behind a notice turn: the node cancels that turn, answers you first, and sends the notice again afterwards ([PROTOCOL.md, Owner messages during a notice turn](PROTOCOL.md#owner-messages-during-a-notice-turn)).

## Reach the chief

`chief` is the chief's address. A worker or a script runs `op send chief "<text>"`, and the operator or another chief runs `op wait chief`, without knowing the chief's session name. The node resolves it to the live session with role `chief`: the folder and the tool do not matter, so a chief started by hand counts, and so does a Codex one. A session is live when its state is not `exited` or `dead`. When a chief is stopped and resumed, or replaced by one under another name, `chief` follows it.

- `op send chief` and `op wait chief` use the node you connect to. With no chief there, on a node that has joined the mesh, they reach the chief of the one peer that holds a chief, so a worker on a second node needs no node name in its brief. `op ask "<question>" --to chief` does the same: the question is recorded on the asking session and sent to that peer chief as a message, and the chief answers with `op answer <node>/<session> <id> "…"`. A notice (`notice: question`) is for a chief on the asker's own node. Two peers with a chief exit 4 and name both; send to `<node>/chief` then. A peer on an older release is not found.
- A bound worker's send to `chief`, and the notice of its ask (`--to chief` or the default), reach only its PM; a PM's ask notices root. An owner selects a PM with `op send chief --topic <id>`, and that send wakes it: a post's PM starts with the post as its first message, and an ended PM (hibernated, restarted or stopped) resumes on its conversation. For anyone else a stopped PM refuses delivery without clearing the lead or falling back. A PM reports to root through `chief`; untagged owner sends and unbound workers reach root. `op wait chief` remains a read of root. Bound worker idle and finished notices go only to the PM. A worker that its PM started from another node sends to the node that holds the topic, and the text arrives at the PM only; `op send chief`, `op ask --to chief` and a default `op ask` all follow it; the ask is sent to the PM as a message and `op ask --json` prints `to` as `<node>/<pm-session>`. When that node does not answer, the command exits non-zero and never reaches root: `topic <id>'s PM is on <node> and did not answer`, hint `run: op send <node>/<pm-session> "…" when the node is back`. A worker unbound from its topic fails closed (exit 1) and never reaches root; a worker never bound reaches root, wherever it was started from.
- `op send <host>/chief` reaches the chief of a peer node that runs this release.
- `op ask "<question>" --to chief` records the question on the asking session, as `op ask` does, and also sends the chief a `notice: question` (not the asker's message). A PM's `--to chief` and its plain `op ask` notice root.
- With no live chief the command exits 3: `no chief session is running on this node`, hint `run: op start chief, or resume an ended chief: op ps, then op resume <session>`. `op ask --to` records nothing then.
- `chief` is the name of the chief of staff. `op start chief` names its session `chief`, so `op peek local/chief` and `op peek chief` read it. A start named `chief` takes `--role chief`; without it the node exits 2, `the session name "chief" is reserved`, and makes no session. A worker session cannot start, resume or stop anything: it exits 13. A session named `chief` by an earlier release stays on disk, and `op start chief` then exits 4, `session "chief" already exists`.
- The session verbs docs/CLI.md lists (`op peek`, `op stop`, `op resume`, `op kill`, `op cancel`, `op stats` and others) take the alias; `op rename`, `op trace`, `op pair` and `op page focus` do not. A session literally named `chief` wins; else the live chief, whatever its name; `op resume chief` with neither resumes the root chief that ended last. The node resolves the alias before it checks the caller, so a worker and a topic PM are refused as for the real name; `op peek`, `op stop`, `op resume`, `op cancel` and `op stats` print the real session. A node on an older release answers `no session "chief"`, exit 3.
- A node holds one live chief. A second start with `--role chief`, or the resume of an ended chief while another lives, exits 4 and names the holder.

## Topics

For the `op topic` verbs, flags (`--workflow`, `--issue`, `--brief`, `--agent`, `--project`, `--tool`, `--model`, `--effort`), validation rules, `op topic audit`, `op topic done` and `op topic reopen`, see [`op topic`](CLI.md#op-topic) in [CLI.md](CLI.md).

A topic's chat is its PM's separate conversation context, started in `<chief folder>/topics/<id>/`. Main is the chief of staff (CoS) and receives explicit PM summaries. Session windows read their own transcripts; aggregate topic history is available through `op topic log`. Topic bindings narrow no chief authority, and there is no limit on the number of live topic PMs.

The PM leads one change and reports to the root chief. It follows an optional workflow brief or starts plain chat, coordinates workers, removes blockers, supplies their needs and keeps the overall product vision. It writes no code. Its scope is the issue's own items; new ideas go in follow-up issues. Decisions stay on the issue so a replacement PM can resume.

The CoS is the PM's boss and can stop or resume it. The PM answers workers for the owner under the chief's ask rules: ask only what git cannot undo; never touch secrets, guards, live nodes or publishing. Workers the PM starts with `op start`, on this node or a peer, join its topic on their own and inherit its project when the PM passes no `--project`; no `--topic` is needed. The PM reports to the CoS with `op send chief "DONE <issue> <result>"`, `op send chief "PARKED <issue> <reason>"`, or `op ask --to chief "<question>" --rec "<recommendation>"`; the ask notifies root with a `notice: question`, and the owner sees the question pinned in the page. Its `lead_of` metadata does not bind it as a worker to the topic, so its chief address reaches the CoS under the existing routing.

The PM suffix follows built-in or custom chief instructions and explicitly overrides inherited root-chief identity and recovery instructions. The PM reads its own history with `op peek "$OP_SESSION" -n 200`, never `op peek chief`, and keeps `notes.md` in its topic folder. Every PM and the chief share `MEMORY.md` in the chief folder: they read it on a fresh conversation and append one dated line for each lasting owner preference. A PM finds earlier posts with `op topic ls --json`, then reads one with `op peek <its lead> -n 200`. The owner may write to the PM's workers in the post with `@<worker>`; before it answers the owner, the PM reads the post's rows after its last reply (`op topic log <id> --json --after <n>`). Start and resume both append the suffix; these instructions change no authority or permission rule.

The root chief holds the full authority of a chief; a topic's lead holds the rights of the lead row of [The role table](SECURITY-MODEL.md#the-role-table): it starts, resumes, stops and messages the workers of its own topic and reads everything, and nothing else (a lead makes no new topics and resumes no lead). A topic is also the reach between its workers: two workers bound to one open topic may message each other. Asks from every chief share the node's one limit of eight, and an ask from a topic's PM names its topic.

## Start a worker with a named agent

Ask the chief for a role: "open a Codex session with the planner agent". The chief runs `op agent ls`, then `op start <host> codex --dir <repo> --agent planner "<brief>"`, and `op ps <host>` names the agent and its revision. The built-in skill tells the chief to list agents first and never guess a name. The chief's own agents, in `agents/` in its folder, come first. Custom agents are folders under `~/.op/agents/` that you edit ([CLI.md](CLI.md), `op agent`). An agent grants the worker no permission: the gate answers the same with or without one ([SECURITY-MODEL.md](SECURITY-MODEL.md#the-role-table)). A node with its own `~/.op/chief.md` keeps that text and does not show the chief the agent verbs; to add them, copy the "Start with a named agent" section of the built-in skill into your file.

## Projects

A project names a folder, a tool and the secrets the tool gets (`op project`, [CLI.md](CLI.md)). The chief's skill ends with `Finding tools and projects`, directing it to query `op tool ls <host>`, `op tool show <host> <tool>` and `op project ls`. Topic PM prompts use the same builder. No tool or project lists are appended. Tell the chief "ask acme to update mail" and it runs `op project launch acme "update mail"`, or `op send` to the project's live session. The chief may run every `op project` verb, `create`, `set` and `rm` included, with no page directive; no verb returns a stored secret's value (only `op project rotate` prints a newly rotated MCP credential, after the owner's Allow).

## MCP servers

The chief keeps every MCP server and grant; a node only runs the MCPs that name it. Register one on the chief with `op mcp add <name> --node <node> -- <command>` (omit `--node` to run it on the chief), wait for `ready` in `op mcp ls`, then grant it: `op project grant add <project> <name>`. The same verbs typed on another node are refused with the chief's name.

To move a node's old MCPs to the chief: the node's first pull moves its `mcp.json` and `mcp-grants.json` to `~/.op/*.pre-chiefpin`. Read them there, then on the chief add each entry with `--node <that node>` and each rule with `op project grant add` ([CLI.md](CLI.md#op-mcp)). For example, for a Mac node `mac1` with a local program and a remote proxy:

```
op mcp add macmcp --node mac1 -- /Users/<user>/.local/bin/macmcp
op mcp add krisp --node mac1 -- npx -y mcp-remote https://mcp.krisp.ai/mcp
op project grant add <project> krisp
```

## Weekly usage summary

The chief on the live node runs this once, after a release whose `op help page` lists `counts` is installed there. The owner may run it at that node's terminal instead. A worker does not.

```
op schedule add app-use --cron "0 9 * * 1" --prompt "Weekly usage summary. Run: op page counts --days 7. Then tell me in a short message what I used most, what changed, and up to three improvement ideas. Voice, Settings and other features outside the counted names are not counted, so do not call them unused. Change nothing and file nothing until I pick an idea."
```

Every Monday at 09:00, by the node's own clock, the chief gets the prompt and answers in its own chat. The chief's AI model reads the counts. To change the time, run the command again with another `--cron`: it replaces the schedule and keeps its runs. `op schedule run app-use` runs it now, and `op schedule rm app-use` ends it.

## Verbs that need the owner

A chief may run every verb, and so may a terminal session the chief started on its own node (a chief shell). A topic's lead may run its row of [The role table](SECURITY-MODEL.md#the-role-table) only. For the calls that wait for the owner's Allow, see [The sensitive list](SECURITY-MODEL.md#the-sensitive-list). The command prints `asked the owner: <id> …` and waits (an hour at most); you may not answer it yourself, and `op owner approve <id>` exits 13 for you. Withdraw it with `op owner approve <id> --no`. The rest run at once.

The code or link `op owner recovery` or `op owner passkey` makes is in the chief's transcript, once the owner allows it. `op start chief` and `op node restart` never ask either.

The owner may stop or kill any session from the CLI or page, including the chief. The root chief may stop or kill any session; a topic PM may stop or kill any of its topic's workers.
