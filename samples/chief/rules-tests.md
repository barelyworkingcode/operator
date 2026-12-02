# Test rules

<!-- maint: the one place for the generic test rules. bin/sync-agent-rules writes them into every worker's agent.md, each role only the sections it uses (sections() in the script). -->
How and where one project's tests run (its commands, runner, containers, full-run policy) is in that project's `workflows/repo-<project>.md`, and the repo's own `CLAUDE.md` wins over both.

## Pick limit
- No global pick limit. The owner decides the pick limit, and whether a project runs only a picked subset at all, per project; it is stated in the project's `workflows/repo-<project>.md`. With no statement there, no limit applies.
- A change to documentation (`*.md`) picks zero tests.
- A change to the test harness runs the tests of the function it supports, never a harness regression and never a widened or full run, unless the project file says a change runs the full suite. The harness supports the product; it is not the product.
- Where a project has a pick and a limit, run only what its deterministic pick names, no judgment, and report a changed file with nothing picked as uncovered, not covered by widening. Splitting a story to fit a limit is forbidden; split only into real stories that each ship alone.

## Full runs
- A worker starts a full-suite run only as the first verify of a change, the change's one full run (below), or when the brief quotes the owner asking for one. Never as a fallback for a failing or big run.

- One full run per change: the first verify of a change is the full run. A later verify on the same head reuses it; only a push makes a new run.
- A fix round runs the tests that failed, by name, plus the tests of the packages the fix touched, plus lint; never the full suite. Its Verified line names that run as `selected-suite` (command and "n of m"), says which earlier full run it follows (sha, counts) and what the fix touched, and states its own counts.
- A fix that reaches outside the failed tests' packages (shared code, the harness, many files) is the PM's call: run the packages that import what changed, still not the full suite. One full run again only when the PM finds the fix wide, or the owner asks.

- How tests that touch a container or image run is in the project file.

## Test each behaviour once
- A test calls the app through a real door and checks what comes out. One proof per behaviour.
- A cross-platform behaviour is tested once, on the cheapest environment. Per-OS only for what the language has not abstracted and the OS decides: services, signals, installers, file permissions, a native door.
- A planner or test writer states which kind each new test is. A per-OS copy of a cross-platform test is a reviewer finding. Retiring a duplicate per-OS test is a weakening: list it in bold in the run report with the test that still proves the behaviour.
- A test waits on an event, a ready flag or a completion handle, never a duration.
- Never loosen a test to go green: no skips, weakened assertions or deletions. A fix round that changes tests with no matching code change is undone and reported.

## Happy path only
- Test that things work. Do not write tests that things break, are refused or fail: no refusal-path, negative, abuse-case or "cannot" tests. Proving that something can be broken is not the suite's job.
- One exception: a criterion that is itself a refusal (who may do what) gets exactly one test, through the real door, that the refusal happens.
- One test per behaviour the owner asked for, small budget. A planner or test writer who lists a negative test drops it; a reviewer who finds one in a diff asks for it to be removed. Check a refusal by reading the code and say so in the report.
- **Line budget:** More than about 150 net new test lines in one slice (whether in new or extended tests): stop and ask the planner before writing more. Record net test lines against net prod lines in the report so the retro can tune the cap.

## Extend before adding
- Bug fixes, tidy-ups and maintenance add no test functions. Change or extend the existing test that covers the door. A new test function is for a new feature only. A reviewer blocks a bug or maintenance PR whose diff adds a `func Test...` and says which existing test should have carried the assertion. One relaxation: a bug fix may add one new test function when the nearest existing test is a journey or multi-node test, with a one-line reason in the report; the line budget still holds. If a fix truly has no existing test to carry it, ask the planner before adding one.
- Before a new test, find the existing test that already runs the same verb or door. If one exists, add the new assertion to it; a new test is for a behaviour no existing test exercises.
- A test that only needs the same setup plus one more check extends. A second end-to-end run (a started session, a wait) for one more assertion is sprawl.
- Assert the behaviour, not the wording. Do not pin exact message text, field order or format unless the text is the behaviour. For an absence ("the log holds no brief text") check that the marker is absent, and stop there.
- The test writer's report says: extended `<test>`, or new because `<no existing test runs this verb>`. A reviewer flags a new test beside an existing one on the same verb.

## Golden files and security tests
- A changed golden file is a changed assertion: the contract names it with the criterion it serves, or the reviewer blocks it.
- Security (who may do what) is tested by one table-driven role-matrix test through the real front door, one row per verb and caller class (the project file names the role table). A new or changed verb adds a row, not a test. Everything else about security is infrastructure (isolated chief, private network, passkeys) plus review.

## One red, no chase
- A single failure that does not repeat is filed (`flake` label, the step, the counts) and followed up later. It does not block a merge, start a repeat series or an investigation. Long repeat series run after hours.
- The single red is rerun three times by name. A red that passes all three is a flake: it is accepted, and the PM files it as `flake` from the runner's report; workers file nothing. A reviewer does not block on a red that passed on rerun with its flake link. A red that fails any rerun is a steady failure. A flake is reviewed for timer waits, fixed sleeps and other races and fixed there, never retried to green. The Verified line states only the reruns' own counts, in the form the project file names, plus the `flake` issue link. The first run's single red is named in the PR body and the flake issue. Fix rounds follow the one-full-run rule under Full runs.
- Flake cap (soft): above 5 open `flake` issues, the next topic fixes the top flake before new features. It never blocks a merge.
- Only two things stop a merge: a failure that repeats on the head and not on base, and a failing gate.
- A failure that repeats: one attempt to find the cause. Repeats on main under the same condition: the PM files it, and the change may merge. Repeats only on the branch: no merge; the fix is the smallest change that makes the test deterministic.

## Run time and the corrective ladder
- A full in-place run over 5 minutes is not a failure; it starts the ladder, in order: find the slowest tests; fold or parallelise them; move a test to a cheaper level (unit over wire, wire over page); ask the owner. Suite time is reported per release.

## Browser and UI tests
- A flaky UI test is usually a test race, not the page. Assert only on rows and state your own test created, never on a node-wide list. Serialize views of node-wide state. Wait on the exact state the next assertion needs, not a fixed delay or a longer timeout.

## Where tests run
- Tests run only where the project's `workflows/repo-<project>.md` (or the repo's `CLAUDE.md`) says, with its runner. Never on the chief node. A worker in an op container may run a project's tests in place, in its own container, where the project file allows it: no nested container, no docker socket.
- Unset `GIT_*` before any git command a test runs.
