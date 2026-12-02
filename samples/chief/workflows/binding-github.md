# Binding: GitHub

How the steps of `workflow-dev.md` are done on GitHub with `gh` and `merge-check`. It adds mechanics, never rules. Not a git repo, or no remote: skip the issue and PR steps and say so.

Standing permission: issues, branches, commits, pushes, PRs and merges under `merge-check` in the owner's repos.

## Terms a repo may define
Each applies only where the repo's agent instructions name it.
- **Verify harness**: journeys that drive the real app end to end, and the command that runs them.
- **Feature map**: the repo's list of features and where each surfaces, updated in the PR that changes a feature. A row is user-visible when a person reaches it: a screen, the tray, the command line. Each user-visible row names its simple door and its power door, or `none`.
- **Threat model**: the repo's attackers, assets and promises.
- **Theoretical list**: `docs/THEORETICAL.md` where the repo has one, else the run report's list.

**User-noticeable** means the change touches a user-visible feature row, a screen, a command or flag, a message the owner acts on, config the owner edits, or a prompt.

## Issues
- Bug: Problem / Root cause / Fix. Enhancement: user story, acceptance criteria with examples, **What I'd notice** (one line; "nothing" is valid), task checklist, and a `## Contract` section the planner writes into the issue body (exact heading; it ends at the next `## ` line, so use `###` inside it; file ownership as backticked paths). merge-check fails without it.
- Labels: `needs-review` (waits for approval), `deferred` (approved, not scheduled: never start one), `flake`.
- Approval: the PM, before the implement step, removes `needs-review` (at approval, so merge-check does not trip on it) and comments `Coordinator approval: default, <date>` (or `owner asked` when the owner named the issue) from the owner's account, and records it in `notes.md`. merge-check needs that comment unless the issue has a `bug` label or a removed `needs-review`. Log each default approval on the run report as an intent comment.
- A defect found while working another issue is fixed in that issue's change and listed in the PR as `Also fixes:`. No new issue. Ideas and tidy-ups go in the run report, not in issues. Only chief decides a find is too large to fold in.
- A ref to another repo is `owner/repo#N`.
- Before starting an open issue, read the merged PRs that name it: `gh pr list --search "#N" --state merged`.
- Decisions and contract amendments are dated lines on the issue. One that changes behaviour edits the criteria it changes.

## Branches and PRs
- One issue is one branch and one PR; work that needs separate PRs is an epic (below).
- Branch `feat|fix|chore/<N>-slug` off `main`. A standalone PR targets `main`; no stacked PRs.
- No CI runs on a PR; local hooks build and lint.
- `--no-verify` only for checkpoint commits on a feature branch before the test phase, and the message says so. Never on the final commit or a push.
- No session links in any commit, PR, issue or comment.
- The PR body says `Closes #N`, naming the one issue it finishes; never `Part of`. It states the fix attempts and cost, and ends with the evidence lines `merge-check` reads, one per line, `Key: value`. `~/chief/bin/merge-check/CONTRACT.md` defines them: `Review`, `Red on main`, `Real-app check`, `Criteria: n/n` (every non-bug PR), `Journey`, `Harness weakening`, `Main harness vs head`, `Break-and-restore`, `Weakening reviewed: <what, why>`, `Trivial: yes`. A later PR comment may restate a line; the last one wins.
- A removed journey, timeout, feature row, pending item or criterion is never cleared by `Weakening reviewed`, only reported.

## Verification line
The verification step posts one line on the PR or its issue:
`Verified: <head sha> · <method>: <result> · ... · log: <link or path>`
Methods: `repo-suite` (the full run, naming the command), `selected-suite` (a fix round's by-name run: the command and n of m), `harness`, `real-app`. Results as the tools print them. `merge-check` matches the sha to the head, so a push means a new line.

## Merge
Run `~/chief/bin/merge-check/merge-check -R <owner/repo> <PR> --merge` on the chief node. It merges when all hold:
- **approved**: the PR closes one issue, and that issue passed approval;
- **target**: open, not a draft, not conflicting, aimed at `main` or its own epic's branch;
- **ci**: no check is required; a check posted on the head that is not green blocks;
- **verified**: a `Verified:` line naming the head;
- **contract**: every changed file is in the issue's ownership list or a dated amendment;
- **evidence**: the lines for review, for a bug's red test and real-app check, for a journey where a harness exists, and for a harness change;
- **owner**: a gate or secret path touched never blocks; it merges and the hit goes in the run report;
- **weakening**: a removal or added skip never blocks; it merges and the hit goes in the run report, in bold.

An owner pass never holds the merge: the PR states `Owner pass: pending: <what to check>`, the PM's DONE lists it under "owner must still do", and it is filed as an `owner-check` issue.

`merge-check` cannot read one thing: no open blocking finding. Fix it before the merge. Merge commit, delete the branch, one comment naming the conditions. A PR closed without merging deletes its head branch too.

## Epics
A change that ships as more than one PR. The linear-children and union rules below are computed by `merge-check`; a worker's claim is no proof.

- **Shape.** A parent issue (type Feature) holds the story, the cross-repo contract and the batch list. Each batch is a child (type Task or Bug) linked as a sub-issue, with its own criteria, contract and tasks. Each PR closes exactly one child.
- **Cross-repo.** One parent per repo. The owning repo's parent holds the story and the cross-repo contract; the others link to it and hold their own batch list.
- **Branch.** Children branch off and merge into `epic/<N>-slug`, N being that repo's parent. The PM creates it at the start and opens the epic's draft PR to `main` when the first child merges.
- **Closing children.** `Closes #N` does not fire off the default branch. Each child is closed by hand with a comment naming its PR. A child dropped on purpose is closed as not planned, and the parent carries `Dropped: <owner>/<repo>#<N>: <why>`.
- **Size.** More than four batches is too big for one campaign: split into this epic and a follow-on.

The last child is the **close child**. Its checklist:
1. Sync: merge `main` into the epic branch by a PR from `sync/<N>-main` whose body says `Closes #<close child>`. Resolve conflicts there. `merge-check` judges it on the files that differ from `main`.
2. Verify the epic head: the full run on the epic head (the line says `repo-suite (union)`), then the harness run where the repo has one, then the real-app check. The union run may be skipped when `merge-check` proves from git that each child's `Verified:` sha is an ancestor of the next child's head, the close child's head is the epic head, and the sync diff is empty.
3. Any push after step 2 means step 2 runs again.
4. Every other child is merged to the epic branch and closed.
5. `merge-check` passes on the epic-to-`main` PR. It fails while any sub-issue of the parent is open, except the one the PR closes.
6. Merge. Confirm `main` is still green on the full run. Close the parent with one comment listing the merged PRs (GitHub does not close it for you). Delete the epic branch.
7. Write the run report's final body.

Reverting an epic is reverting its merge commit in each repo, in reverse merge order.

**Cross-repo sets**: every PR links the others; verification runs against all heads built together; none merges until all are green; they merge in the order the contract names, each step working with what is already on `main`.

## Reporting
A run is one topic: one issue or epic, one PM, one report. A topic with no issue (design, process work) gets a short report when it closes.
The report is one issue in the owner's process repo, labelled `report` and `repo:<name>` for each repo the topic touches, assigned to the owner. The PM writes it with `gh issue create`, `gh issue comment` and `gh issue edit`. Workers put their gate, secret and outward-action hits in their report; the PM logs them.
- Open it (`gh issue create`) when the topic starts. An epic's parent gets a `Report:` line and the report an `Epic:` line. The report is never a sub-issue.
- Log each hit as an issue comment, when it happens: `<what triggered it> -> <what you did, why> · revert: <PR, commit>`. One claim, about 25 words.
- At the end the PM rewrites the body (`gh issue edit --body-file`) from the logged comments:
  1. a headline, 👍 or ⚠️, one line, and the tally;
  2. **Needs you**: what only the owner can settle, queued outward actions with exact commands, parked items, a broken `main`;
  3. **Gate changes**, in bold, each with its revert;
  4. **For the retro**: what went badly, from the run's numbers, each with a proposed rule change;
  5. **Run summary**, from the PM's `notes.md`: timeline (one line per step: step, tool and model, minutes), totals (wall time, test time, quota per pool, workers, fix attempts, review rounds, parks), what worked, what didn't, suggestions. The PM puts it after the retro lines, under a `#### Run summary` heading. Each line is 40 words at most and writes refs as `repo#N`;
  6. folded: defects fixed before merge, each epic's issues and PRs, decisions, secrets, ideas filed, the theoretical list.
- The report stays open until the owner closes it. It never blocks anything.
- A flake seen in two sessions gets a `flake` issue the same day; every rerun-to-green links one; the report counts new flakes per repo.
- A worker ends with `DONE` or `PARKED` to its PM; the PM ends with one to chief.
