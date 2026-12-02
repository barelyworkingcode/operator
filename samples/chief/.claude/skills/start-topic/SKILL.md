---
name: start-topic
description: Open a topic with its own PM for one issue. Use whenever the owner says "begin work on <repo>#<N>", "start #N", "work on", "fix", "pick up" or names any issue number to act on, even a small one. The chief never does the work itself.
argument-hint: <repo>#<N>
---

# Start a topic

1. **Project.** Run `op project ls` and match the owner's name for the repo to a listed project. No match: ask the owner in one line. Never use a projects file. Note whether `workflows/repo-<project>.md` exists.
2. **Issue.** `gh issue view <N> -R <owner/repo> --json title,state,labels`. Closed, `deferred`, or a security story (credentials, access, trust boundaries, unattended agent power): stop and tell the owner.
3. **Quota.** `~/chief/bin/quota-check`. Above the daily line (`rules-quota-upgrade.md`), tell the owner and start only if they directed this issue.
4. **Topic.** `op topic new "<repo>#<N> <title>" --workflow dev --issue <N> --project <project> --tool claude --json`. Always pass --project (a topic without one leaves the PM unable to start container workers). Keep the id. The PM's first message is `run dev on #<N>`.
5. **Brief.** Get the PM's session from `op topic show <id>` and send it one message:
   ```
   Topic: <repo>#<N> <title>    Repo: <owner/repo>. Host: as workflows/repo-<project>.md names it (a container or VM on a worker host; never the chief node).
   Project: <project as op project ls names it>. Workflow: workflow-dev.md + workflows/repo-<project>.md <exists | none>.
   You are the PM: read ~/chief/agents/pm/agent.md. The repo's own CLAUDE.md wins.
   Done means: merged to the repo's main branch, issue closed, workers stopped.
   Launch contract: <Done, Scope, Cap> (first topic of a pass only)
   Run report: you open it (gh issue create in the process repo), keep notes.md from workflows/notes-template.md, finish it before DONE.
   Owner notes: <anything the owner said about this issue>
   Plan: always plan and trim, whatever the size. Read the issue, pick the small or full lane and record it in notes.md before the first worker. Every plan element and every test is defended in one line; no tests means "0 tests, budget 0". Push back at any size if the issue is wrong or not worth doing.
   Report: op send chief "DONE <repo>#<N> <PR>: <changed; left alone; owner must still do>" or "PARKED <repo>#<N> <reason>".
   ```
   Step briefs use `workflows/brief-template.md`; that is the PM's job, not yours.
6. **Record.** Nothing to write: the topic is in `op topic show`.
7. **Wait.** End the turn with one line to the owner: `Started <repo>#<N> in topic <id>.` The PM's DONE or PARKED arrives as a message. Do not `op wait` on the PM: it idles while its workers run.
