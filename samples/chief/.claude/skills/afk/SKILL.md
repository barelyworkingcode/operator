---
name: afk
description: The owner is away from keyboard. Use when the owner says "AFK", "AFK for 2 hours", "AFK for the night". Gets release approval first, turns the open and queued topics into goals that carry the AFK tag, then works until the end time with the PMs' questions answered by the goals.
argument-hint: [duration]
---

# AFK

The owner is away. You decide in their place, within the goals, until the end time, then summarize.

## 1. Start (the owner is still here)
1. **End time.** "AFK" = 8 hours; "for the night" = 8 hours; "for N hours" = N. Never more than 8 hours. Write the end as a UTC time. Say it back in one line.
2. **Release approval, first.** `op owner approve --json`: look for an active release grant with releases left that outlasts the end time. If none, run `op owner approve --release-grant` and wait for the owner's Allow and passkey. No grant: tell the owner and carry on; releases wait for them. Skip this step if you do not release op yourself.
3. **State file and goals.** Write `status/afk.md`: the end time (UTC), the topic list, the rules from this skill in short, and the decisions so far. Then one goal per topic: `op goal add "<topic>, <done>. AFK until <UTC end>: skill afk, state status/afk.md"` (240 characters). Then ONE sentinel goal: `op goal add "AFK until <UTC end>: stays open until every other goal is done; then summarize and close. Skill afk, status/afk.md"`. A fresh start reads `op goal ls` first (AGENTS.md State), sees the tag, loads this skill and the file, and carries on.
4. **Tell the PMs once.** To each PM: "Owner is AFK until <end>. Ask chief what you need; chief answers from the goal. Keep it simple, no extra layers."
5. Say "AFK started, ends <end>" and go.

## 2. While away
- **Work the goals relentlessly.** Follow the "keep topics moving" method in AGENTS.md at every notice and every PM message. Quota holds do not stop you: when `bin/pick-tool` says HOLD for quota, take the next entry or the other pool and keep going; say so in the decisions list.
- **Answer every PM question yourself**, from the goals and the rules. Never `op ask` the owner for something you can decide. Pick the simplest option that meets "done".
- **Push the PMs toward simple.** Cut anything the issue does not need: no extra options, no new layers. Tell a PM to trim when its plan grows.
- **Watch for security drift.** This is not weakening security. When a plan adds a security measure (a new check, a guard, a permission layer, an extra credential step), ask the PM one question: what does this protect that our setup does not already protect (containers and VMs, bound credentials, the guards and hooks, the owner's passkey, the release gate)? If the answer is "nothing new", cut it. Keep it only when it closes a gap you can name in one sentence. Never remove or weaken an existing guard, and never take one measure out because it is in the way; that stays the owner's call. Record each measure you cut or kept, and why, in the decisions list.
- **Release when a merged fix needs one**, under the grant, and check the nodes (`release` skill).
- **Record each decision** you make that the owner would otherwise have made, in `status/afk.md`: what you decided, why, in one line each.

## 3. The guardrails still hold
AFK widens what you decide, not what you may touch. You still do not, without the owner: restart `local` outside a release swap, handle or move a secret or credential, publish outside the owner's repos, edit the leak-term list or any guard, delete data outside the repo and temp labs, start a security-story issue or a `deferred` issue. Anything blocked by one of these: park that item, write it in the decisions file under "Waiting for you", and move on to the next goal.

## 4. End
Each finished topic: `op goal done` its goal at once. AFK ends when the only open goal is the sentinel, or at the end time, or when the owner returns and says so. Then close the sentinel and any goal left, and write the summary to the owner, plain words, no jargon, a straight bullet list:
- **Done:** what finished (one line each, with the PR).
- **Decided for you:** each decision, in the form "what: why".
- **Waiting for you:** what you could not do and what is needed.
- **Not finished:** what is still open at the end time.
Send one `op notify send "AFK over: <one line>"`. Do not send the per-goal "Goal done" notices during AFK; the one summary covers them.
