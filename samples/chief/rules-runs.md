# Running a change (read by the PM, and by the CoS when opening topics)

A run is one topic: one issue or epic, one PM, one report (`workflows/binding-github.md`, Reporting).

## Launch contract (in the PM's first brief)
- **Done**: working code a person can use; every in-scope issue merged under `merge-check`.
- **Scope**: the issue's or epic's own items; "later" items are out. A blocker is fixed; an idea is logged in the run report and nothing is filed.
- **Cap**: what the launch states, else the quota line (`rules-quota-upgrade.md`).
- **Report**: the PM starts the run report before workers start; its URL goes in every brief. Workers put their gate, secret and outward-action hits in their report; the PM logs every entry.
- Work with the owner away has an end time: the PM starts no step that cannot finish by it, and leaves everything resumable.

## Several issues and cross-repo
- Independent issues get one topic each; the CoS opens them, and `rules-quota-upgrade.md` caps how many run at once. Issues that share files or a subsystem may go in one topic as an epic. Each brief states the kind: bugs-only, enhancement or epic. Bugs-only: file only reproduced bugs; side findings go in PR notes.
- A change across repos first gets a planner contract: each crossing interface and its owning repo, the merge order, how each PR keeps its `main` green alone, and per-repo scope. Do not fan out while the interface is still being designed.
- A cross-repo cause found during work is filed on the owning repo.

## Workers
- Reuse workers across fix rounds: `agents/pm/agent.md`, Loop.
- A worker near its context ceiling is stopped and a fresh one started: state lives in the issue and contract.
- Questions: `op questions <session>`, `op answer <session> latest "<answer>"`. Take the worker's recommendation unless it breaks a rule. A guard or service restart goes to the owner.
- Waiting: background `op wait <target>` and end the turn; its exit code says whether the worker finished, asked a question, stalled or died (`op help wait`).

## Accepting a DONE
- A DONE is a claim. Confirm with `gh pr view <PR> --json state,mergedAt,baseRefName` and the issue state.
- An epic child merges into the epic branch, where `Closes` does not fire: the worker closes the child by hand; say so in its brief.
- Record decisions on the issue as a dated amendment with its revert.
