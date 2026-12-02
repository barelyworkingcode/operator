# Sample chief folder

A complete, working example of a chief-of-staff folder for `op`: the standing rules for the chief and its topic PMs, a PM role and six worker roles, a development workflow bound to GitHub, four skills and the scripts they call. Copy it, rename the placeholders, and cut what you do not need. For what a chief is and how `op` uses this folder, read [CHIEF-GUIDE.md](../../docs/CHIEF-GUIDE.md) and [CHIEF.md](../../docs/CHIEF.md) first.

Everything here is an example of one way to run a chief. Nothing in `op` depends on it: an empty folder works too.

## Adopt it
1. Copy the folder to the chief node and make it your own git repo (private if it will hold anything personal):
   ```
   cp -r samples/chief ~/chief && cd ~/chief && git init
   echo '@AGENTS.md' > CLAUDE.md        # Claude Code loads CLAUDE.md; Codex and agy read AGENTS.md
   op chief set --dir ~/chief
   ```
2. Replace the placeholders: `example-project` (a project as `op project ls` names it), `example-org/example-project` (its GitHub repo), `host-a` and `host-b` (your worker nodes, in `nodes.conf`), `example-org/process` (the repo for run reports).
3. Write your own `workflows/owner.md` (how you want to be answered) and one `workflows/repo-<project>.md` per project, starting from `repo-example-project.md`.
4. Fill `models.md` with the models your tools list (`op tool ls`, then each tool's own model list); the rows here are placeholders.
5. After any edit to `workflows/worker-rules.md` or `rules-tests.md`, run `bin/sync-agent-rules`.
6. `op start chief`.

## How it is wired
- **Chief and PMs** auto-load `AGENTS.md`. A PM runs in `topics/<id>/`, loads the same file, skips the sections marked **(CoS only)**, and follows `agents/pm/agent.md`.
- **The PM** loads `workflows/workflow-dev.md`, `workflows/binding-github.md`, the project's `workflows/repo-<project>.md`, `rules-runs.md` and `rules-tests.md`, and briefs every worker from `workflows/brief-template.md`.
- **Workers** get one role through `op start ... --agent <role>`: `op` reads `agents/<role>/agent.md` from the chief folder. In each worker's `agent.md` (not the PM's) the part below the marker line is generated from `workflows/worker-rules.md` and `rules-tests.md` by `bin/sync-agent-rules`; never edit it by hand. The PM is not a worker: it reads `agents/pm/agent.md` itself, as its brief says.
- **Skills** in `.claude/skills/`: `start-topic`, `status-report`, `release` and `afk`. A skill is a procedure loaded on demand; a rule that must hold every turn goes in `AGENTS.md`.
- **Standing work** is `op goal` on the node, not a file here.

## Files
| file | read by | purpose |
|---|---|---|
| `AGENTS.md` | chief, PMs | identity, rules, standing decisions, goals method, notices, state |
| `rules-advisor.md` | chief | how the owner decides; design conversations |
| `rules-runs.md` | PM, chief | launch contract, several issues, accepting a DONE |
| `rules-quota-upgrade.md` | chief | quota line, releases and upgrades |
| `rules-lab.md` | chief | worker hosts |
| `rules-tests.md` | PM, workers (via `agent.md`) | the test rules |
| `models.md` | `bin/pick-tool` | thresholds and model ranking per role |
| `nodes.conf` | `bin/pick-node` | worker hosts and their caps |
| `workflows/workflow-dev.md` | PM | phases from plan to merge |
| `workflows/workflow-dev-small.md` | PM | the two-worker lane for small changes |
| `workflows/binding-github.md` | PM | how each phase is done on GitHub |
| `workflows/repo-example-project.md` | PM, briefs | one project's rules; they win over the generic files |
| `workflows/brief-template.md`, `notes-template.md` | PM | worker brief and run log |
| `workflows/worker-rules.md` | workers (via `agent.md`) | how every worker behaves |
| `workflows/owner.md`, `machine.md` | chief | answering style; the chief node |
| `agents/<role>/agent.md` | that worker | planner, dev, test-writer, test-runner, reviewer, integrator |
| `agents/pm/agent.md` | the topic PM | what a PM does; no shared worker rules |

## Scripts
Each prints its usage with `--help`. They need `bash`, `python3` (3.9 or later), `git`, `gh` and `op` on the chief node.

| script | what it does |
|---|---|
| `bin/pick-tool <role> [--size S\|M\|L]` | the tool, model and effort for a worker start, from `models.md` and the quota left; `HOLD` with exit 3 when every pool is over its line |
| `bin/quota-check [week\|5h\|codex\|codex5h\|all]` | the all-models week by default; `5h`, `codex` and `codex5h` pick one other window and `all` prints every window, from `op usage --json` and `codex app-server` (local, no tokens) |
| `bin/pick-node` | the worker host with a free slot and the fewest live jobs, from `nodes.conf` |
| `bin/merge-check/merge-check -R <owner/repo> <PR> [--merge]` | the merge gate: merges only when every condition in `CONTRACT.md` holds |
| `bin/release-gate head\|cmd\|check\|override` | a verified full run recorded as an annotated git tag, checked before a release |
| `bin/publish-public <release-tag> [--dry-run]` | pushes one squashed, leak-checked snapshot of a private repo to its public twin |
| `bin/speak "<text>"` | says a line aloud through a node's text-to-speech service |
| `bin/sync-agent-rules` | writes the shared worker rules into every `agents/<role>/agent.md` |

`merge-check` posts and merges through `gh` as you. `publish-public` reads its target, deploy key and leak patterns from `~/.config/chief-publish/`, outside this folder; you place them there by hand.

## Not tracked
Runtime state stays out of git (see `.gitignore`): `topics/`, `status/`, `mockups/`, the pick caches, drafts and backups.

## Editing
Change a rule in the one file that owns it. A project's specifics belong in its `workflows/repo-<project>.md` or in the project's own repo, never in the generic files.
