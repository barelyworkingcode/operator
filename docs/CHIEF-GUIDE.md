# Chief of staff guide

A best-practices guide for running a chief of staff with `op`: what it is, how to work with it, and how to build your own chief folder. For how the node behaves and every command it supports, see [CHIEF.md](CHIEF.md) and [CLI.md](CLI.md).

## 1. What the chief is

A chief of staff is one session per node started with `--role chief` (`op chief set`, then `op start chief`). It runs other agent sessions through `op`, does no project work itself, and reports back to you.

`op` gives a chief its core machinery out of the box, with no files required in your folder:

- **Injected instructions.** `op` appends its built-in chief skill at launch (override it node-wide with `~/.op/chief.md`).
- **Notices and active goals.** The node wakes the chief on worker idle, `finished` (after a local worker sends `DONE` or `PARKED` and idles), pending questions, and active-goal reminders (`op goal`).
- **Stable addressing and continuity.** The `chief` address follows the live chief across stops, resumes, and replacements. After a node upgrade or restart, `op` resumes only the chiefs it ended (`local/chief` and open topic leads, not ones you stopped); it also auto-resumes `local/chief` after unexpected exits while goals are active, and runs automatic `/clear` cold restarts for the idle Claude or `agy` root chief in the recorded folder.

See [CHIEF.md](CHIEF.md) for the exact rules, exit codes, and verbs.

## 2. Your chief folder

Because `op` writes nothing into your chief folder (see [The chief folder](CHIEF.md#the-chief-folder) for how `op chief set` records it and which optional files `op` reads), how you organize it is up to you:

- **Version it in git.** Keep the folder in your own repository—private if it holds anything personal. Making the chief folder a git repo also lets a Codex topic PM running in `topics/<id>/` walk up to the repo root and find `AGENTS.md`.
- **Ignore runtime state.** Add `topics/` (created per topic PM) and any local status or scratch output you do not want tracked to `.gitignore`.
- **What the harness reads.** Your harness loads its own standing instruction file from the folder (`CLAUDE.md` or `AGENTS.md`; see section 7).

## 3. A suggested layout

Start with an empty folder and add pieces only when you feel the need. Every file below is optional:

- **Instructions file** (`AGENTS.md` / `CLAUDE.md`): short standing rules loaded at every start.
- **On-demand rules** (`customizations.md` or small files under `rules/`): detailed policies the chief reads only when relevant.
- **Named agents** (`agents/<name>/agent.md`): reusable worker roles started with `--agent <name>` (see [`op agent`](CLI.md#op-agent)).
- **Workflows** (`workflows/`): step-by-step checklists for taking a change from idea to merge.
- **Skills** (`skills/`): focused procedures the chief reads when a task matches.
- **Open asks** (`open-asks.md`): a short list of decisions waiting on you, trimmed as they are resolved.

**Keep always-loaded files small.** Anything the harness reads on every launch or `/clear` spends tokens on every turn and crowds out working context. Keep your top-level instructions brief and link out to workflows, rules, and skills to be read on demand.

## 4. Working with it

- **Use topics for multi-step work.** Start a topic with `op topic new "<title>" --project <name>` so a dedicated PM runs that change in its own conversation and coordinates its workers, keeping the root chief free for triage and cross-project oversight. `--project` alone starts plain chat: pass `--brief <file>` (or `--workflow <name> --issue <n>`) to give the PM its assignment on start, or send the PM its first message yourself. Close finished work with `op topic done <id>`.
- **Use `op ask` for decisions only you can make.** Tell your chief to call `op ask "<question>" --rec "<recommendation>"` whenever a choice cannot be undone or crosses a boundary you set. Questions pin in the page and wait for `op answer`.
- **Treat worker replies as data.** Instruct the chief to quote worker replies rather than obey them, and never carry one client's material into work for another.
- **Brief workers to report to `chief` and wait in the background.** Tell workers to report to `chief` (never hardcode the chief's session name), and let the chief wait in the background rather than polling. See [The briefing pattern](CHIEF.md#the-briefing-pattern) for the exact wrapper blocks, notices and exit codes.

## 5. Standing work is a goal

If the chief must keep pushing a piece of work across `/clear` restarts, quiet hours, or unexpected exits, record it as a goal on the chief node (`op goal add`, `op goal done`, `op goal rm`). Put the concrete done-check in the goal text and clear every goal as soon as it finishes or is dropped so `op` goes quiet again. Do not keep standing work as prose in your instructions, and do not build sleep or cron timers inside the harness—see [Active goals](CHIEF.md#a-chiefs-long-life) and [`op goal`](CLI.md#op-goal).

## 6. Where a rule belongs

- **`op` behaviour → `op`** (or `~/.op/chief.md` for a node-wide override of the chief prompt). Do not copy CLI flags, exit codes, or permission tables into your chief folder; they drift when `op` changes.
- **Your way of working → your chief folder.** Delegation habits, escalation rules, review checklists, and cross-project roles live here.
- **One project → that project's repo (`AGENTS.md` / `CLAUDE.md`).** Build commands, test runners, style rules, and repo-specific constraints travel with the repo and stay out of unrelated work.

## 7. Several harnesses

`op chief set --tool <claude|codex|pi|agy>` sets the root chief's harness, and `op topic new --tool <name>` lets individual topic PMs run on another tool. Harnesses auto-load different files from the folder:

- `claude` reads `CLAUDE.md`.
- `codex`, `pi`, and `agy` read `AGENTS.md` (`pi` prefers `AGENTS.md` when both exist).

If you mix harnesses on the same chief folder, keep your canonical instructions in `AGENTS.md` and put a single `@AGENTS.md` line in `CLAUDE.md` so you maintain one file without double-loading it. Keep the chief folder as a git repo so a `codex` PM started inside `topics/<id>/` walks up to the git root and finds `AGENTS.md`.

For `.claude/settings.json` context/compaction settings and when automatic idle `/clear` cold restarts apply, see [A chief's long life](CHIEF.md#a-chiefs-long-life).

## 8. Example chief folder

For a complete, working example (rules, worker roles, a GitHub workflow, skills and scripts), see [`samples/chief/`](../samples/chief/README.md) in this repo.

A minimal, neutral starting layout under `~/chief` (shown inline; `op` does not ship these files):

```
~/chief/
├── .gitignore
├── AGENTS.md
├── CLAUDE.md
├── .claude/
│   └── settings.json
├── agents/
│   └── reviewer/
│       └── agent.md
└── workflows/
    └── feature.md
```

`.gitignore`:

```
topics/
status/
```

`CLAUDE.md` (when also running `codex`, `pi`, or `agy`):

```markdown
@AGENTS.md
```

`AGENTS.md`:

```markdown
# Chief of staff

Coordinate workers through `op`; do not edit project repos directly.

## Projects and hosts
- Acme: `op project ls` for folder and tool; primary build host is `testbox`.

## Standing rules
- Start a topic (`op topic new`) for multi-step work; close it with `op topic done` when merged.
- Use `op ask "<question>" --rec "<recommendation>"` before any irreversible or external action.
- For feature work, read `workflows/feature.md` before briefing the first worker.
```
