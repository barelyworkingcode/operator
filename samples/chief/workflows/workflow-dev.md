# Development workflow

The standard way a change goes from idea to merged. It names no tracker, host, model or tool, and it is global: it holds for every project.
- A binding file says how each step is done on one platform (`binding-github.md`).
- A project file, `workflows/repo-<project>.md`, named as `op project ls` names the project (`repo-example-project.md`), holds what is particular to that project: its roles, where and how its tests run, its hooks. The PM reads this workflow plus the project file if one exists.
- The repo's own `CLAUDE.md` wins over both on how that repo is built and tested.

## Goal
The owner hands over a batch of bugs and enhancements. They ship: high quality, secure, pleasant to use, without the owner in the loop. Trust comes from proof, not from watching.

What we avoid, in order of cost:
- **Fake bugs**: work on defects no user would hit, or that exist only in a fake, a mock or a crafted test.
- **Loops**: red, hunt, fix, red; fix rounds that do not converge.
- **Storms**: fixes that spawn more issues than they close.
- **Needless holds**: anything waiting on the owner that proof could have settled.
- **Silent harm**: a regression, a security hole or a confusing screen reaching the owner.

## Roles
The **PM** of the change's topic runs one change through the phases and does none of the phase work itself (`agents/pm/agent.md`). Each phase belongs to one agent, and each agent's own file holds its rules. The PM starts each agent as its own session in its topic; a step is one session. The chief of staff starts the topic and the PM, and does no phase work either.

| Phase | Agent | Works from | Produces |
|---|---|---|---|
| Plan | planner | the idea or issue | story, criteria with examples, slices, contract |
| Implement | developer | the contract | code, inside the files it owns |
| Test | test writer, then the test-runner's run | the criteria and contract; the diff | tests through the app's doors; a run and the lint |
| Verify | test-runner | the head and the contract's Doors table | the run it cites, then one line per door; outcome criteria n/n, doors n/n |
| Review | reviewer | story, contract, diff, run report | findings and a trace table |
| Deliver | integrator | reviewed head, verify report, review result | the PR with its evidence and the closed issue; the PM merges with `merge-check` |

- The planner owns scope. Every question about scope goes to the planner.
- The test writer never works from the implementation. Verification is a test-runner worker: it never edits. The reviewer never edits. Within one story the same reviewer is reused across rounds. The integrator writes no code.
- Workers in one topic may message each other (20 messages per pair): a scope question goes straight to the planner, a finding straight to the dev. Keep the planner's session alive while a dev runs: the dev's brief names the planner in its Team line, so it can ask instead of guessing. Each step still ends with a DONE or PARKED report to the PM, which decides the next step.

## Size the change
Before the first step, the PM sizes the change from the issue: **small** (one file or verb, a clear fix), **medium** (a few files, one subsystem), **large** (several subsystems, a new door, a cross-repo set). It then picks the tool, model and effort per role with `pick-tool` (below); harder work (the PM judges from the issue: a security design, a cross-repo set, a tangled subsystem) uses `pick-tool <role> --hard`. A change that looks small may use the small lane (`workflows/workflow-dev-small.md`): one worker plans, implements and tests, a second reviews, the PM runs verify. The PM records the choice and reason in `notes.md` before the first worker starts. The PM sizes small only when the issue names one verb or one file, adds no new door, wire method, authorization row or config key, and touches no shared code. Anything else goes to the planner, which may downgrade it to small. If the dev's diff goes past what was sized, the dev stops and tells the PM, who re-sizes. The PM records the size, the choices and why in `notes.md`.

**Pick the tool per start.** Before each worker start the PM runs `~/chief/bin/pick-tool <role> --size <S|M|L>` and starts the worker with exactly what it prints, or a cheaper choice the size allows; roles, ranks, holds, the cross-check (`pick-tool review --cross <planner's tool>`) and the agy and pi start forms are in `~/chief/models.md`.
Record tool, model, effort, why and `quota-check all` before and after the step in `notes.md`. A fallback is chosen only at a step's start, never mid-step.
`HOLD <reason>` (exit 3): start nothing, park the step and report `PARKED <repo>#<N> HOLD <reason>` to chief.

## Steps
The PM starts one worker per row, with the tool, model and effort `bin/pick-tool` prints (`models.md`); the PM records why in `notes.md`. Model and effort are not in the agent file: the step sets them with `op start --model --effort` (codex takes `--effort` too: brief-template.md). A role's `agents/<role>/` folder holds its text. A project may name a replacement role in `workflows/repo-<project>.md`, which wins for that project.

| Step | Role | Tool | Escalate | On DONE | On PARKED or red |
|---|---|---|---|---|---|
| plan | planner | per `bin/pick-tool` (models.md) | none | PM checks the `Coordinator approval:` comment and the issue's `## Contract` (binding-github.md), then repro (bug) or implement | park |
| repro (bugs only) | test-writer | per `bin/pick-tool` (models.md) | effort high after two failed tries | implement | park |
| implement | dev | per `bin/pick-tool` (models.md) | effort high after two failed fix attempts | test | one escalated attempt, then park |
| test | test-writer, then the test-runner's run | per `bin/pick-tool` (models.md); test-runner: `bin/pick-tool run-tests` | writer: effort high after break-and-restore stays green or two failed tries | review | red goes to implement (counts as a fix attempt) |
| review | reviewer, the same session for every round of a story | per `bin/pick-tool review --cross <planner's tool>` (models.md; planner family never reviews its own plan) | `pick-tool review --hard --cross <planner's tool>` when the review answered `escalate` | verify when `no blocking findings` | blocking findings go to implement; the same reviewer confirms; two rounds, a third only for local fixes inside the contract |
| verify | test-runner: the run on the final head (run, lint, budgets), then the Doors check, each row once on the head | per `bin/pick-tool verify` (models.md) | none | deliver | red: triage on the last green commit first |
| deliver | integrator: opens the PR, posts Verified, reports `PR <n> verified` to the PM; the PM runs `merge-check <PR> --merge` on the chief node | per `bin/pick-tool` (models.md) | none | done | park with the failing condition |

**Reuse.** Reuse workers across fix rounds as `agents/pm/agent.md` says. Write ownership paths in full from the first planning step.

**Handoff.** A new story starts new sessions, often on another host. Code travels by the issue branch.
- A step that changes files commits to the branch and pushes before it reports DONE. This includes the test writer: the writer commits and pushes its own test files only and never writes or fixes production code; a test that needs a code change is a finding for the dev. A checkpoint commit may use `--no-verify` before the test phase; a final commit and every push do not.
- The brief names the branch and the head sha the step starts from. A worker whose branch head differs stops and reports it.
- The first step that changes files (repro for a bug, else implement) creates the issue branch off main inside its box, pushes it and reports its sha; its brief's start head is main's head.
- Every step starts with `--project` and fetches and checks out the issue branch inside its own container or VM.
- The DONE line carries the new head sha. The PM writes it in its topic's `notes.md`.

**Run state.** The PM's `notes.md` in `topics/<id>/`, from `workflows/notes-template.md`: the change, the step table (tool, times, test time, quota), worked, didn't, suggestions. The PM updates it at every step. After a clear, that file and the issue say where the run stands.

**Waiting.** The PM starts the worker, runs `op wait <target>` in the background and ends its turn. A worker's DONE or PARKED message is the signal. The wait's exit code says whether the worker finished, asked a question, stalled or died. Role agents are leaf sessions and start no subagents, so a step does not wake the PM in the middle of its work.

## Scope
Do what was asked. No extra steps, refactors or "while I'm here" fixes. An improvement seen along the way is logged as an idea in the run report; file nothing. Logging it never pauses the run. The one exception is a change that clears a block in the approved design; the change says what it unblocked.

**Ask rule.** The PM decides and records. It asks the owner, through `op ask --to chief`, only for what version control cannot undo: restarting or upgrading a live service, secrets, publishing outside the owner's repos, editing a guard, deleting data outside the repo and temporary environments.

## Proof
Proof, the security cutoff and Red-test triage are in `workflows/worker-rules.md`, the one place for them. Red on main is in `agents/test-writer/agent.md`.

## Testing
The test rules (full runs, one proof per behaviour, one red no chase) are in `~/chief/rules-tests.md`, the one place for them. Where and how a project's tests run is in `workflows/repo-<project>.md`. Two process rules stay here:
- **A test budget in the contract.** The contract names the tests the slice adds (by name and count). The writer fills it and may not enlarge it; an extra test needs an evidence line from real use or a real bug. The project file says what enforces the budget.
- **Time is measured.** Run time is recorded on every run against the repo's budgets; an overrun is reported and starts the corrective ladder (`rules-tests.md`, Run time).

## Flow
1. **Issue.** One per change. A bug states problem, root cause and fix. An enhancement states a story (one role, one goal, one reason; the problem, not the solution), acceptance criteria (one testable claim per line, each with an example), and what the owner would notice.
2. **Approve.** Enhancements and anything unproven wait for approval. The PM approves by default and records it. A story about security (credentials, access, trust boundaries, what an agent may do unattended) waits for the owner. A bug proven under Proof needs no approval.
3. **Plan.** The planner cuts the work into the smallest slices. One issue is one branch and one PR: the slices are commits on that branch under one `## Contract`; a plan that needs separate PRs becomes an epic, one child issue per slice (binding-github.md, Epics). The contract holds: interfaces, dependencies, file ownership, test doors, changed behaviour, doors, waits, verification, budget. It marks each slice small or full.
3a. **Trim the plan.** Run for medium and large changes. For a small change the planner's first reply carries a one-line defence per element and the test writer's report carries a one-line defence per test; no separate trim message. The small lane (`workflow-dev-small.md`) has its own plan message and no trim step. After the planner reports and before any branch or dev, the PM sends the SAME planner a second message (no new worker): "Is this the least-engineered way to reach the story's goal? Can existing features do it today? Defend every element of the plan: for each, one line naming the acceptance criterion it is needed for and what breaks without it. Anything you cannot defend is cut. Reply with the trimmed contract and a line estimate." The planner rewrites the issue's `## Contract` with the trimmed plan; dev works from the issue. The PM evaluates the planner's answer and does not accept it blindly: it checks each defence against the story's criteria, challenges a weak defence or a cut that breaks a criterion (one more message to the planner), and records its judgement in `notes.md`. A cut the PM disagrees with is noted in the run report. The PM also checks the trim against the owner's last stated rule (smallest design: added surface the model does not need is cut), not only the criteria. After the trim the PM still asks the owner, before any implementation: on a design task it gives the design in plain words, no option menus, and asks only what only the owner can answer.
4. **Branch.** One branch per issue, off the main branch, created by the first step that changes files (Handoff). If a test the change touches is already red, triage it first (Red-test triage).
5. **Implement.** Bugs: the failing reproduction first, written by the test writer, then the fix. Enhancements: the developer builds the contract and nothing more.
6. **Test.** The test writer writes tests from the criteria and contract, alongside the code or after it, never from it. It flips a key assertion of each new or extended test, sees it go red, and restores it exactly; a new test must pass three runs in a row (its own tests by name, never a full suite). The test-runner's run runs the tests and the lint (outcome: pass and fail counts).
6a. **Trim the tests.** Run for medium and large changes. For a small change the planner's first reply carries a one-line defence per element and the test writer's report carries a one-line defence per test; no separate trim message. The small lane (`workflow-dev-small.md`) has its own plan message and no trim step. After the test writer reports and before the run, the PM sends the SAME test writer a second message: "Are these the minimum tests that prove the story's criteria? Defend each test: which criterion it proves and why no existing test can carry it. Anything you cannot defend is dropped or folded into an existing test; apply that and report the new line count." The PM evaluates the writer's answer the same way: it checks each defence against the criteria, challenges a weak one, and records its judgement in `notes.md`. This follows rules-tests.md (extend before adding, one proof per behaviour).
6b. **Trim guardrails.** Apply to 3a and 6a:
- A trim never rewrites the story or an acceptance criterion. If a cut needs different criterion text, the PM sends the owner the old and new wording and waits; until then the cut is not made.
- A cut that removes proof a criterion or a review finding asked for, or leaves behaviour in the code that no criterion covers, is listed in the issue as `Uncovered: <what>` and recorded in `notes.md`. A blocking review finding is never closed by moving it to "Uncovered".
- A cut that changes behaviour (an upgrade path, a guard, a fallback, a refusal) goes to the owner with the cost of cutting it; it is not cut on the planner's say.
- Test budgets are set before dev and are never reset to the shipped size after the code.
- Size numbers are measured, not asserted: the PM copies the first plan's lines from the planner's first report before the trim message, the trimmed estimate after it, and the shipped prod/test lines from the PR at deliver (see the Plan lines row in `notes-template.md`).
7. **Review.** A reviewer checks story, contract, doors, honesty, tests and run evidence. Blocking findings go to a developer; the same reviewer confirms. A small slice gets one round.
8. **Verify.** On the final head the test-runner verifies criteria and doors; the run it cites (on the first verify of a change, the project's full test command and lint, reused when the test step already ran it on this same head, as `workflows/repo-<project>.md` names them; after fix rounds, the fix round's by-name run, `selected-suite`, per `rules-tests.md` Full runs), plus a real-app check where the change is user-visible (seen before and gone after, for a bug). The test-runner exercises each row of the contract's Doors table once on the built app: its named test, or its `check` steps (`agents/test-runner/agent.md`, Doors check). A door the cited full run already exercised cites that run's pass; only a door it did not touch is rerun. A row marked `owner pass` is listed for the owner, not run. The verification is one record, the PR's Verified line (candidate sha, base sha, commands, what ran, skipped, reran); no new document. Validation is the owner pass. The result names the head commit and gives one line per door: door, who, expected, seen. A push after it means it runs again.
9. **Merge** when all hold: the issue was approved; every changed file is in the contract's ownership or a dated amendment; the review has no open blocking finding; the verification names the head; every row of the Doors table has a pass on that head or is an owner pass. An owner pass never holds the merge: the PR states `Owner pass: pending: <what to check>`, the PM's DONE lists it under "owner must still do", and it is filed as an `owner-check` issue. Scripts check what scripts can check.
10. **Close.** After the merge to the repo's main branch the PM stops the topic's workers and reports DONE to chief (`agents/pm/agent.md`).

**Docs pass.** Every story that changes behaviour ends with its docs true: the planner's contract has a Docs pass line (grep for the old behaviour), the dev fixes the stale docs in the same change, the reviewer greps again, and a stale doc that states old behaviour as current blocks the merge. No docs cleanup is deferred to a later issue unless the owner says so.

**Doors.** A change to existing code can break a door no criterion names. The planner's contract lists every door that reaches the changed code, who comes through it, what it does after the change and how that is proven. The reviewer searches the callers again and blocks on a door the list misses. The verify step exercises each listed door once on the built app. A door nobody listed that breaks after merge is a planning miss and a review miss.

## Loop guards
- **Budget**, counted not predicted. Park the item (write its state into its issue, record what is done and what is in the way, move on) when:
  - the same test is still red after two fix attempts and the escalated one;
  - the diff touches a file outside the contract's ownership with no dated amendment;
  - cost passes three times the usual for that kind of issue, where a usual is known.
- **Review rounds**: two. A third only when every open finding is a local fix inside the contract.
- **Never auto-revert.** When the main branch is shown broken, file a bug with the failing run, the suspect merge and the revert command, put it first in the report, and carry on. The owner decides a revert.
- **No storms.** A defect found while working another issue is fixed in that issue's change, not filed. A find too large for the change: PARK to chief, who decides; never file it. Ideas and tidy-ups go in the run report. When a pass files more than it closes, stop starting work, finish what is in flight, and report.
- **Flakes.** See One red, no chase in `rules-tests.md`.
- **No self-granted exceptions.** When a check blocks a merge, produce the missing proof or park the item. Rule changes are proposed to the owner, never applied mid-run.

## What gets recorded
Nothing below stops a run. Decide, do the work, and record it when it happens, not from memory at the end. Each entry says what triggered it, what was decided and why, and how to undo it.
1. **Intent**: a change beyond an approved issue that a user would notice, and any decision made for the owner.
2. **Gates**: any change to checks, guards, branch protection, or how a test run decides pass (an assertion weakened, a skip added, a test, timeout or criterion removed). Reported first.
3. **Secrets**: anything that handles, stores or moves a credential.
4. **Publishing outside the owner's repos**: do not do it. Record the exact command and carry on.

A known defect is never shipped silently: fix it, drop the change, or merge and report it with its issue. A run ends with a report that leads with what needs the owner, then gate changes, then what went badly with a proposed rule change for each.

## Invariants
- No secrets in code. Validate input at boundaries. Fail fast with what failed and which ids; no stack traces or connection strings to users.
- Public repos carry no real names of clients, people, hosts or machines, and no real paths. Use neutral stand-ins. Check the diff before every push.
- Wait on a signal (a process, a done-file), never poll with sleeps.
- Never kill a process you did not start.

## Craft
- **People, not tests.** The everyday user gets a simple screen with few choices; the power user gets a config file or the command line. Every design answers both: how will a person use this, and how will a power user configure it?
- **Design**: start simple; add structure when complexity demands it and say why. Composition over inheritance. Dependencies passed in through small interfaces. Extract at three uses. One job per function. Names that describe.
- **Idioms**: the language's own, and the repo's existing patterns.
- **Performance**: flag repeated queries in a loop, unbounded collections, blocking in async paths, missing indexes.
- **Logging**: at operation boundaries, with the right level and context.
- **Comments**: only where the code is subtle or deliberate. The history of a change belongs in version control.
