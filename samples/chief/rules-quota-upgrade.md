# Quota, parallel work and upgrades

## Quota
- Run `~/chief/bin/quota-check` before starting a topic and at each status report. It prints `<pct> <reset>` for the all-models week. It reads Claude's windows from `op usage --json` (local, zero tokens, no token file) and Codex's through `codex app-server`; `quota-check all` prints every window, `5h` the five-hour one. If it prints `could not read usage`, run `op usage --json` and look there first.
- Soft daily line (`models.md`, Thresholds): cap minus (cap minus `*_daily_allow`) x hours-to-reset / 168, so a fresh week allows about the daily allowance and the line reaches the cap at the reset; `bin/pick-tool --table` prints it and applies it. Above the line, start no new topic; below it, start more, since only unused quota is wasted. A launch that states its own cap wins.
- At the cap, PMs finish their current step and start nothing; the CoS reports.
- After a limit reset, resume sessions one at a time a few minutes apart: each rebuilds its cache.
- How many topics at once: as many as `bin/pick-node` has free slots for (caps in `nodes.conf`), while `bin/pick-tool` prints no `HOLD`. Lower it when topics collide (merge conflicts, shared files). A topic the owner directs always starts.

## Upgrading nodes
- The step-by-step release (grant, gate, build, sign, add, check) is the `release` skill; the points below are the rules behind it.
- Add a release only after the owner says so, or under an active standing grant. Worker nodes may be restarted freely. Nodes upgrade themselves from the release store; there is no verb that pushes a build.
- Build from a clean checkout of `main` with the repo's build script; then `op release add` every platform's build in one command. A platform left out stays on its old build and the network ends on mixed versions. `op release ls` shows what is kept.
- A node swaps itself when no session is in a turn (job `upgrade`; `op node jobs run sync` pulls now). The chief node swaps too and ends its sessions; the chief and each topic's lead resume, workers stay exited.
- Rollback is automatic when the new build fails to start; `op node ls` and the node's upgrade status say what happened.
- A node whose `op` lives where only root writes cannot swap itself: replace it by hand with `op node down`, a copy, `op node up`.
- Before the add, record what to check after the restart as an `op goal add "After upgrade to <sha>: <checks>"` (it survives the restart and wakes the resumed chief); running topics are in `op topic show`. The restart ends the conversation.
