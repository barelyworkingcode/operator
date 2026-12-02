# merge-check: contract

`merge-check` decides whether one PR may merge, and what its run report must carry (`workflows/binding-github.md`,
Merge).
It reads the repo's own conventions and never names a repo. It checks what a machine can check
(labels, statuses, paths, the diff) and requires a written evidence line for what only the working
session can attest. The threat model is accidents and laziness, not a hostile agent.

## Shape
- Python 3, standard library only, one executable file `merge-check` (no `.py` suffix) beside this file.
- Every GitHub call goes through `gh`, which raises `GhError` on a non-zero exit unless the caller names
  the error as an absence (HTTP 404, no checks reported, no `ci` workflow).
- `evaluate_pr(repo, pr) -> (list[Result], head_sha)` does all the checking and never merges.
  `Result` is `id`, `status` (`PASS`, `FAIL`, `REPORT`, `NA`) and `reason`.

## CLI
```
merge-check <PR> [-R owner/repo] [--merge]
```
- `-R` defaults to the current directory's repo. A PR number is required; anything else is a usage error.
- Output: one line `<STATUS> <id>: <reason>` per condition, then the verdict: `MERGEABLE`,
  `MERGEABLE; report: <reasons>` when any condition is REPORT, or `BLOCKED (<ids>)`.
- REPORT never blocks: the PR merges and the reasons go in the run report.
- Exit codes: 0 no FAIL; 1 at least one FAIL; 3 usage or tool error. A GhError prints `merge-check: <stage>: <message>` to stderr, never a traceback.
- `--merge` acts only at exit 0: `gh pr merge <N> -R <repo> --merge --delete-branch --match-head-commit <head sha>`,
  then `gh pr comment` with `merge-check: merged. <PASS ids>`, plus a `Report: <reasons>` line when any
  condition is REPORT. A failed comment after a merge warns on
  stderr and still exits 0.

## Trust and reads
- Evidence lines, `Verified:`, `Coordinator approval:` and `Weakening reviewed:` count only from an author whose
  association is `OWNER`, `MEMBER` or `COLLABORATOR`. The PR body counts when the PR's author is trusted
  (read from `gh api repos/<repo>/pulls/<N>`). The repos are public: anything else is ignored.
- The repo's `CLAUDE.md` is read at the PR's **base** ref, never the head. Only HTTP 404 means "no conventions".
- Conventions read: `**verify harness** is \`<path>\``, `**feature map** is \`<path>\``.
- Changed files come from `pulls/<N>/files --paginate`, with `previous_filename` counted as well.
  3000 or more files exits 3. A sync PR uses `compare/<default>...<head>` instead (300 files cap, exit 3).
- A PR into `epic/<N>-slug` has no `closingIssuesReferences`; its one bare `Closes #N` (or `Closes owner/repo#N`) body line names the issue. A closing issue in another repo is read from that repo.

## Evidence lines
`Key: value`, read from the PR body then each comment, leading `-`, `*` and `**` ignored, case-insensitive.
The last line of a key wins. Keys: `Trivial` (first word `yes`), `Review`, `Red on main`, `Real-app check`,
`Journey`, `Harness weakening`, `Main harness vs head`, `Break-and-restore`, `Weakening reviewed`,
`Verified`, `Main delta`, `Criteria`. `Verified` is also read from trusted comments on the issue the PR closes, and any matching
line counts, not only the last:
```
Verified: <head sha, 7 to 40 hex> · <method>: <result> · ... · log: <link or path>
```
Methods: `repo-suite` (the repo's full test command), `selected-suite` (the tests a
repo's selection command picked for the head; the line names the command and "n of m"), `harness`
(the repo's verify-harness journeys), `real-app` (a hand check on the test machine).

## The eight conditions, in output order
1. **`approved`**: the PR closes exactly one issue (else FAIL). The issue has no `needs-review` label (else
   FAIL). Then PASS for Trivial, for a `bug` label, when the timeline shows `needs-review` removed, or
   when a trusted issue comment has a line starting `Coordinator approval:`. Else FAIL.
2. **`target`**: state `OPEN`, not a draft, not `CONFLICTING`. The base is the default branch, or
   `epic/<N>-slug` where the closing issue is a sub-issue of epic `<N>` (else FAIL, "stacked PR" or "not a
   sub-issue"). An **epic PR to the default branch** (head ref `^epic/<N>-`) also needs the default
   branch's head in the PR head (compare status `identical` or `ahead`) and every sub-issue of `<N>`
   closed, except the issue the epic PR itself closes (its `Closes #N` closes it on merge). Either gap FAILs.
3. **`ci`**: no check is required: no checks posted is NA. A check posted on the head whose bucket is not
   `pass` or `skipping` FAILs.
4. **`verified`**: a PR into an epic branch (a child or a sync PR) and a Trivial PR are NA. Any other PR to
   the default branch needs a trusted `Verified:` line whose sha is a prefix of the PR head (else FAIL).
   A push after verifying needs a new line. An **epic PR to the default branch** also needs a union run on that
   line (a `selected-suite` or `repo-suite` segment whose label says `union`), unless git proves all three: (1) each merged child
   PR's trusted `Verified:` sha is a prefix of that child's head and an ancestor of the next child's head (`compare` status `identical` or
   `ahead`; a child with no sha fails it); (2) the last merged PR's head or merge commit is the epic head;
   (3) the sync PR's files list is empty (no sync PR: nothing to merge in). Any failed part FAILs a line that
   lacks the union segment, naming the parts. A claim in the line's text never counts. A trusted `Main delta: <PR>, files: <...>, tests: <...>` line
   whose files or tests part is not `none shared` also needs the default branch's head in the PR head (compare
   status `identical` or `ahead`), else FAIL. `none shared`, or no line, adds no check.
   The result of each method (`repo-suite`, `selected-suite`, `harness`, `real-app`) is read too. A failure
   word (`fail*`, `error`, `panic`, `timed out`, other than `0`/`no`/`zero` before it) FAILs, naming the method and
   text. `n of m` with n below m FAILs unless the text says `not run` or `skipped`; `n of m picked` is a
   selection count, not a result. optest's own `optest: pass N fail M skip S` is read as printed: it passes when M
   and S are both 0 and FAILs otherwise. `pass*` or `ok` passes. Any other form is REPORT, never a block. Other
   methods and `log:` are not read. When several lines name the head, one clean line is enough.
5. **`contract`**: Trivial and sync PRs: NA. The issue body has a `## Contract` section with at least one
   backticked token holding `/` or `.`. Every changed path equals a token, matches it as a glob, or lies
   under it as a directory, or matches such a token in the issue's `## Decisions made for the owner`
   section. Else FAIL, listing the paths.
6. **`evidence`**: Trivial skips the first three bullets. `Review` must contain `no blocking`. A `bug`
   issue needs `Red on main` and `Real-app check`. A named harness needs a `Journey` that does not start
   with `none` (`n/a: <why>` counts). A non-bug PR with a closing issue (not a sync PR) needs a `Criteria: n/n` line, n equal both sides
   and, when the issue has a `## Acceptance criteria` section, equal to its bullet count; else FAIL naming the line. A changed non-`.md` file under the harness path needs `Harness
   weakening` containing `none` or `no `, plus `Main harness vs head` and `Break-and-restore`, even for
   Trivial. All gaps are listed in one FAIL.
7. **`owner`** (REPORT): a changed path under `.github/workflows/` or `.githooks/`, named `CODEOWNERS`,
   or containing `merge-check` is clause "2. The gates themselves". A path segment containing
   `secret`, `credential` or `keychain`, or ending `.pem`, `.p12`, `.key`, is "3. Secrets".
8. **`weakening`** (REPORT, never FAIL): see below.

Sync PR: head `sync/<N>-...` into `epic/<N>-...`. `contract`, `evidence` and `owner` judge its delta from
the default branch. It is the only second definition of a sync PR.

## Weakening
Compares the PR with its merge base, so it is meaningful only before merge. The diff detectors are NA on a
sync PR and on an epic PR to the default branch (judged child by child). The criterion check runs on every PR.

| Finding | Reads | Class |
|---|---|---|
| journey removed | an id in `frozen.json` at the merge base and gone at head (invalid JSON at head too); or a Go journey literal under the harness path removed and not re-added | exact |
| journey timeout | `timeoutMs` of a kept journey grew | exact |
| feature row | a row id removed from the feature map, moved to pending, or a proof item lost | exact |
| pending list | a new goal key in a `pending.txt` outside `testdata` | exact |
| criterion | an approved acceptance bullet missing from the current body, compared after lower-casing and collapsing whitespace | exact |
| test removed | a test name (`test`/`it`, `func Test`, `def test`) removed and not added by the same name anywhere in the PR, or a whole test file removed | name |
| skip added | `.skip`, `.only`, `t.Skip`, `xfail`, `knownBug`, `stateNotRun` and the like, added more often than removed | name |

- Any exact finding: REPORT. No line clears it.
- Only name findings: REPORT, unless a trusted `Weakening reviewed: <what, why>` line exists. Then PASS,
  quoting the line.
- At most 20 findings are listed. Not seen: an emptied test body, Go subtests, skips through a helper,
  a timeout loosened in harness code (covered by `evidence`), a renamed test (reported).

## Reads at a glance
PR (`gh pr view` fields `number,state,isDraft,baseRefName,headRefName,headRefOid,mergeable,body,author,comments,closingIssuesReferences`),
PR files, default branch, checks, issue with its comments and timeline, sub-issues, compare status and files (epic PR and sync PR), file contents and merge base (weakening),
issue body edit history (graphql, 100 edits cap, exit 3 past it).
