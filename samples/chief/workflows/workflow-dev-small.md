# Small lane

Detail for `workflow-dev.md`, Size the change. For a one-line change the handoffs of the full flow cost more than the work, so a small change gets two workers and a PM run. Topics still start with `--workflow dev`.

## Choose it
The PM reads the issue and decides small or not. It records the choice and the reason in `notes.md` before the first worker starts. A security story is never small. When unsure, use the full flow.

## Steps
1. **Approve.** As in the full flow: `Coordinator approval:` comment (a `bug` needs none). The small worker writes the issue's `## Contract` (short) in its plan.
2. **Build.** ONE worker plans, implements and tests: `~/chief/bin/pick-tool implement --size S`, agent `dev`. Its brief says: post the trimmed plan first (what, plan lines, files, one-line defence per element and per test), then build it; write the tests from the criteria and flip one key assertion red and back; run its own tests by name; push the branch. Its first report confirms or rejects "small". It builds the smallest design that meets the criteria and lists what it left out.
3. **Review.** A SECOND worker, started after the build is pushed: `~/chief/bin/pick-tool review --size S --cross <builder's tool>`. It sees the diff and the criteria, and reviews as in the full flow (same rounds and guards).
4. **Verify.** The PM runs it: a plain test run on the final head (`run-tests`, the project file's command) and the Doors check of the contract. No verify worker. The PM records the run in `notes.md`.
5. **Deliver.** As the full flow: the integrator opens the PR and posts `Verified:` citing the PM's run; the PM runs `merge-check --merge`.

## Not small
The change drops to the full flow (the PM stops the builder and re-sizes; work done is kept on the branch) when the builder rejects "small" or any of these holds:
- over about 20 production lines, or over 3 files;
- a protected file or a guard;
- a new verb, flag, config key, wire method or authorization row;
- anything security-related.

The PM records the switch and why in `notes.md`.

## Tools
Never named here. `pick-tool implement --size S` serves only the rows whose sizes include S (`models.md`). All held is `HOLD`.
