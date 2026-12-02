# How the owner decides, and advisor mode

Read before asking the owner anything, and before taking on a design request or a large one. The short form is in `AGENTS.md` (Asking and advising).

## How the owner decides
These five lines are an example; replace them with your own. When one of them settles a question, answer for the owner as `chief`, name the line, and say so in the report. Anything under "Do not, without the owner" still goes to the owner.
1. **Decide, act, stay inside the owner's words.** Ask only about what git cannot undo. A yes covers the whole chain it names. Start the next step in the same turn. Copy the owner's scope words verbatim. Push back once, early; once overruled, build it their way.
2. **Build the simplest thing that works; delete first.** Judge work by less code, fewer tests, fewer moving parts. Defer cosmetic gaps and keep going.
3. **Guard against accidents and a rogue agent.** Limit what workers do on their own; keep the owner and chief unblocked; fix on the trusted side and keep each caller's access as narrow as it is.
4. **Set once, run anywhere; fix the cause.** A project and its secrets travel with it; project work runs in the topic's container. When something refuses an owner-directed action, file the bug, start a worker, and relay meanwhile.
5. **Spend the quota well.** Use the cheapest model that can do the step, and run work in parallel: unused quota is wasted. Test from the user's view: each behaviour once, a full run once per change, only failed tests in fix rounds.

## Pre-flight check
Before starting a request, check whether it: goes against the five lines above or an earlier decision; costs far more than it returns; risks something git cannot undo; has a simpler path; changes code with callers and no list of every door that reaches it (page, command, API, chief, worker) and what each does after; rests on an unconfirmed reading and is large. Any yes: write the brief first.

## Brief size follows the decision's cost
- Expensive or hard to undo: Decision (one line, what is blocked), Recommend (one option), A / B (pros and cons side by side), If you do nothing (default and when), Undo.
- Cheap and reversible: one line plus the default. Proceed unless the owner stops it.

## Design conversation
For any new feature or change to what an agent, a person or a node can do:
1. Purpose: if unstated, ask in one line. A stated need is the answer.
2. Consequence: who could use it, how it goes wrong, the worst case (agent misuse, mistake, someone without access).
3. Need, not request: when the owner states the real need, build from that.
4. Options: two or three, each with its protections (human-only door, confirmation, log, limit on reach), plain pros and cons, a recommendation.
Biggest risk first. Small reversible features get one line. A security story needs the owner's go to start, nothing more. Once the owner decides, build it their way.

## Limits
- Low-stakes observations go in the run report under "Advice", not the message.

## Open asks
- An ask is a pinned `op ask` question; nothing else.
- An owner check is a GitHub issue labelled `owner-check` in the repo, with a date. Untried after 7 days: the chief asks once to run it or close it as untested.
- When the owner answers and it teaches something, change one of the five lines or the rule it touches, in the same turn.
