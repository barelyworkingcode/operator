# Models per role

`bin/pick-tool <role> [--size S|M|L] [--hard] [--allow-api]` reads this file and prints one line: `<tool> <model> <effort>`, or `HOLD <reason>` with exit 3. The PM calls it at each worker start (`workflows/workflow-dev.md`, Size the change). "Acceptable" means good enough for the role, not the same model.

The model names in the codex and agy rows are placeholders: replace them with what each tool lists on your nodes. A start checks the model against the tool's list, so a wrong name fails at once, naming it.

## Thresholds
One place for every number; `bin/pick-tool` reads them.

```
codex_hold_5h: 85
codex_hold_week: 75
claude_week_target: 98
claude_daily_allow: 20
claude_hold_5h: 90
agy_hold_5h: 65
agy_hold_week: 98
agy_daily_allow: 20
agy3p_hold_5h: 85
agy3p_hold_week: 75
```

- **claude** (pool `claude`, every Claude model alike): skipped when the all-models week is over the soft line (below), or the 5-hour session is over `claude_hold_5h`.
- **codex** (pool `codex`): skipped when the Codex 5-hour window is over `codex_hold_5h`, or the 7-day window over `codex_hold_week`.
- **agy** (pool `agy`, Gemini models): skipped when the 5-hour window is over `agy_hold_5h` or the week over its soft line (cap `agy_hold_week`, allowance `agy_daily_allow`). Read from `agy -p /usage` (cached 5 minutes), with `op usage --json` as the fallback. The model name carries the effort, so the effort column is `-` and the worker starts as `op start <host> agy --model <model>` with no `--effort`.
- **agy 3p** (tool `agy`, a `claude-*` model, pool `agy3p`): Claude models through agy's third-party pool, with its own 5-hour and weekly holds (`agy3p_*`).
- **pi:<config>** (tool `pi` with a configuration, pool `api`): a billed API key with no readable quota. Picked only with `--allow-api`; pick-tool prints `pi --config <config> <model> <effort>`, and the PM passes it to `op start` as printed.
- **Weekly cap and soft daily line**: the cap is `claude_week_target` / `agy_hold_week`; the daily allowance `<pool>_daily_allow` is what a fresh week may use at once. With `h` hours to the reset the week may be used up to `cap - (cap - daily_allow) * h / 168`: the daily allowance at 168 h, the cap at 0 h, straight between, so one day cannot burn the week. Raise or lower `*_daily_allow` to loosen or tighten it. `bin/pick-tool --table` prints the line. A pool with no `_daily_allow` line keeps a plain pace line (cap times the elapsed share of the week).
- An unreadable quota counts as usable, with a note on stderr.
- Every entry over its threshold prints `HOLD`, and the PM parks and reports. There is never a silent downgrade.

## Ranked lists
`sizes`: the sizes an entry serves. `burn`: quota points per step, measured; fill it from the before/after lines in topic `notes.md`, blank until measured. Codex takes `--effort` (`workflows/brief-template.md`).

| role | rank | tool | model | effort | sizes | burn |
|---|---|---|---|---|---|---|
| plan | 1 | codex | codex-model | high | SML | |
| plan | 2 | claude | claude-opus-5-5 | medium | SML | |
| plan | 3 | agy | gemini-model-medium | - | SML | |
| plan | 9 | pi:api | claude-sonnet-5-5 | medium | SML | |
| review | 1 | codex | codex-model | high | SML | |
| review | 2 | claude | claude-opus-5-5 | medium | SML | |
| review | 3 | agy | gemini-model-medium | - | SML | |
| review | 9 | pi:api | claude-sonnet-5-5 | medium | SML | |
| repro | 1 | claude | claude-sonnet-5-5 | medium | SML | |
| repro | 2 | codex | codex-model | medium | SML | |
| repro | 3 | agy | gemini-model-medium | - | SML | |
| implement | 1 | claude | claude-sonnet-5-5 | medium | SML | |
| implement | 2 | agy | gemini-model-medium | - | SML | |
| implement | 3 | codex | codex-model | medium | SML | |
| implement | 4 | claude | claude-opus-5-5 | medium | ML | |
| implement | 9 | pi:api | claude-sonnet-5-5 | medium | SML | |
| test | 1 | claude | claude-sonnet-5-5 | medium | SML | |
| test | 2 | agy | gemini-model-medium | - | SML | |
| test | 3 | codex | codex-model | medium | SML | |
| test | 4 | claude | claude-opus-5-5 | medium | ML | |
| verify | 1 | claude | claude-sonnet-5-5 | low | SML | |
| verify | 2 | codex | codex-model | medium | SML | |
| deliver | 1 | claude | claude-sonnet-5-5 | medium | SML | |
| deliver | 2 | codex | codex-model | medium | SML | |
| run-tests | 1 | claude | claude-haiku-5-5 | low | SML | |
| run-tests | 2 | claude | claude-sonnet-5-5 | low | SML | |
| run-tests | 3 | codex | codex-model | low | SML | |

- `watch-tests` is an alias of `run-tests`.
- Balance on headroom: the rank column is only a tie-break. `bin/pick-tool` drops every entry whose pool is over its hold, then picks the pool with the most headroom: the line minus the week used, less 5 points per start of that pool in the last 10 minutes (kept in `.pick-recent.json`). `--explain` shows every score; `--no-record` is for dry runs.
- Plan and review: no size counts as M; L or `--hard` keeps only the entries that serve L. The PM judges harder work from the issue, not on a bare guess, and records why.
- Cross-check: the reviewer comes from another family than the planner. The PM runs `pick-tool review --size <S|M|L> --cross <tool>` with the planner's tool; rows of that tool go last. If only the planner's family is usable the pick falls back to it, with a note, and the PM records that in `notes.md`.
- Run-tests, verify, repro and deliver stay on the cheap tiers.
