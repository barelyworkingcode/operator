---
name: status-report
description: Write the owner's status report to status/latest.md from op ps and op topic show. Use after a catchup notice, or when the owner asks "status", "where are we", "what's running".
---

# Status report

Build it from state commands only. Do not read transcripts (`op peek`) for it.

1. `op ps`, `op topic show` (every topic), `~/chief/bin/quota-check`, and `op questions <session>` for any session marked as asking.
2. Write `status/<UTC timestamp>.md` (format `date -u +%Y-%m-%dT%H-%M-%SZ`), then copy it to `status/latest.md`. `mkdir -p status` first.
3. Stale topics: for each open topic whose title is `<repo>#<N> ...`, run `gh issue view <N> -R <owner/repo> --json state`. A CLOSED issue means the work is done: confirm the merged PR with `gh`, run `op topic done <id>`, and list it under "Closed today". An open issue with an idle PM and no live worker goes under "Needs a look". Never close a topic with no issue number or an open issue.
4. Shape, phone-readable, under 25 lines:
   ```
   # Status <UTC time>
   Needs you: <owner questions, or "nothing">
   Quota: <pct> used, line <pct>, reset <when>
   ## Topics
   - <repo>#<N> <title>: <PM state>, <workers live>, <last DONE/PARKED>
   ## Other sessions
   - <session>: <state>
   Unreachable: <host since>, if any
   ```
5. Answer the owner (if they asked) with the `Needs you` line and the path. After a notice, end the turn.
