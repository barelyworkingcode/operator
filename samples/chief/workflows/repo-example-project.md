# Project: example-project

What is particular to `example-org/example-project`, named `example-project` in `op project ls`. The repo's own `CLAUDE.md` (or `AGENTS.md`) is the authority; this file says what the PM puts in a brief and which roles to start. Where they differ, the repo wins. Copy this file to `repo-<project>.md` for each project and replace every line with that project's facts.

## Roles
The generic roles serve this project. The test writer follows `## Tests` below as well as its agent file; this file wins where they differ. A project that needs its own role names it here (for example `agents/example-dev/`), and the PM starts that role instead of the generic one.

## Tests (the test writer reads this)
Method: the repo's testing doc (for example `docs/testing.md`). The repo's lint judges test work, not the reviewer.
- Black-box: tests go through the app's doors (its CLI, its API, its pages) and never import internal packages. Assert exit codes, state changes and rows that appear, never reply wording.
- **Budget: fill it, never enlarge it.** The contract names the tests by name and count; without one, no more than about 150 net new test lines per slice. Need more: ask the planner.
  - New command: one happy-path test. Changed command: edit its existing test. Bug fix: extend the existing test with one regression assertion and an `// evidence:` line (fails on old code, passes on the fix). Refactor, docs or internal change: no tests.
  - Any extra test needs an `// evidence:` line from real use or a real bug.
- Prove it can fail: invert one key assertion of each new or extended test, see red, restore. Run each new test by name three times in a row; one failure in three is a bug in the test or the product, never retried to green.
- Commit only your test files and the doc lines they own. A failure caused by production code is a finding for the dev.

## Where things run
- **Where:** every worker, shell and test of this project runs in the topic's container or VM on a worker host: `op start <host> <tool> --project example-project --agent <role> ... "<brief>"`. The host comes from `bin/pick-node` for the topic's first worker only. **One host per topic:** the PM records `Host: <host>` in `notes.md` at that first start, and every later worker of the topic starts on that same host, so no two containers of a topic work from different copies of the code. The worker clones and pushes inside its box with the project's bound credentials. Never a host session, never the chief node.
- **How:** the repo's one test command, for example `make test`; one test by name, for example `make test RUN='^TestName$'`. Then the lint, for example `make lint`.
- **How much:** one full run on the first verify of a change; fix rounds run only the failed tests by name, the packages the fix touched, and the lint. A full run is never a way around a failing test.
- **Live node:** a step never runs `op node up|down|upgrade|restart` against the live node and never touches `~/.op` or its ports.
- **notes.md test time:** the summary line the test command prints, for example `tests: pass N fail M skip S (12.3s)`.

## Doors
- The doors here are the commands, the API routes, the page's actions, and what the services and hooks start. One door can carry several callers (the owner at the page, the chief, a worker): each is its own row when the change touches who may do what.
- A page door's proof is a browser test, run by name. A page door with no test gets a new one, or `owner pass`.
- For the planner: before you state behaviour criteria, read the command and API docs (Docs map), so the criteria match what the commands and API already do.
- Authorization rows, for the reviewer: compare every new or changed authorization rule with the nearest sibling. A gate stricter than the sibling's, with no owner quote in the issue asking for it, is a blocking finding.

## Docs map (the brief carries this to the planner and reviewer)
Commands, flags, exit codes and config keys -> `docs/CLI.md`. API routes and shapes -> `docs/API.md`. Who may call what -> `docs/SECURITY.md`. Design rationale -> `docs/DESIGN.md`. New user-visible feature -> `docs/FEATURES.md`. Testing -> `docs/testing.md`.

## PR evidence
- The repo's pre-push hook runs the leak checks and the build.
- The `Verified:` text quotes the test command's summary line.
- Hooks: a worker sets `git config core.hooksPath .githooks` in its clone, where the repo has one.

## Codex workers
Codex reads `AGENTS.md`, not `CLAUDE.md`. Where the repo has only a `CLAUDE.md`, the brief for a Codex step says "Read the repo's CLAUDE.md first." on its second line, never its first: the page titles a session from the first line of its brief, so the first line is the `Step:` line, as for every step.
