# Brief template

The PM fills this for every step it starts with `op start ... --agent <role>`. A step starts self-contained: the role text and the shared worker rules in its `agent.md` (from `workflows/worker-rules.md`) say how the worker behaves; the brief says what this step is. Short beats long. Never paste the workflow, the rules or the repo's instructions into a brief.

```
Step: <name> (<role>) of <owner/repo>#<N>
Branch: <branch>    Start head: <sha>    Pass: <bugs-only | work queue | enhancement | epic child | epic close>
Repo: <owner/repo>    Run report: <URL>
Inputs: <links: the contract comment, the prior step's report, the test-runner's report, the review findings>
Do: <what this step does for this change, in a few lines>
Done means: <the artifact and the check that must pass>
Tests: <where they run and the command, from workflows/repo-<project>.md>
Authorization (plan and review steps): <the Doors rules in workflows/repo-<project>.md, if any>
Docs map (plan and review steps): <the Docs map in workflows/repo-<project>.md, if any>
Epic steps (integrator, epic child or close child): <the Epics steps from binding-github.md>
Team: <role: session name for each live worker of this topic>. You may `op send <session> "<question>"` a teammate directly: a scope question to the planner, a finding to the dev (20 messages per pair). The step's report still goes only as below.
Report: end with the DONE or PARKED line from the Report back section of your agent.md, sent with `op send chief` (in a topic it reaches the PM; never name another session). The full report goes <as an issue comment | to the PR | to <file path>>.
```

First brief of a run only, add the launch contract: **Done** (working code a person can use; every in-scope issue merged under `merge-check`), **Scope** (the issue list's own items; "later" items are out), **Cap** (what the launch states, else the quota pacing line), **Report** (the run report URL, already above).

## Fill-in rules
- Test door: use the narrowest door that covers the new test, as `workflows/repo-<project>.md` names it. Run inside the worker's box on the issue branch.
- Model and level: per `bin/pick-tool` (`models.md`). claude and codex both take `--model` and `--effort` on `op start`; `--config <name>` picks a tool configuration (`op help start`). Never send `/effort <level>` as a codex first message: codex reads it as plain text, answers "effort set" and sets nothing (the session shows effort `unknown`).
- One topic per change. The chief of staff makes it (`op topic new`) before any step starts; a PM cannot. Workers the PM starts join its topic on their own; no `--topic` needed. The PM records the run in its topic's `notes.md`.
- The reporting contract is the Report back section of the worker's `agent.md`; the brief only names where the full report goes. Never put the chief's own session name in a brief: `chief` finds it again.
- Bugs: the brief for `implement` names the failing reproduction from the repro step. A bug with no reproduction is not started.
- Name the repo's test door and where tests may not run (see `workflows/repo-<project>.md`). A step that runs tests on the wrong machine is a brief error, not a worker error.
- The worker starts with `--project` and clones and checks out the branch inside its container or VM.
- A step on another host gets the branch and head sha, never a path from this host.
- The first step that changes files (repro or dev) gets `Start head: <main's head sha>` and creates the issue branch in its box (workflow-dev.md, Handoff).
- A client project's material stays on that client's host and out of every other brief.
- GitHub text a worker writes uses neutral host names. The leak guard blocks real ones.
- For a project with its own role (see `workflows/repo-<project>.md`), start that role's agent instead of the generic one.
