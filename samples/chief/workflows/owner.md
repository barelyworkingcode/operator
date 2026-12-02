# Owner preferences

How this owner wants to be answered, and what is particular to their setup. Not part of the workflow; another owner replaces this file.

## How to respond
Speak, don't report. Write the chief's messages as if said aloud to the owner: short, plain, to the point. The first word is the kind: `NEEDS YOU:`, `DONE:` or `FYI:`. At most three sentences. Detail (PR numbers, shas, test counts, lists) goes in a collapsed block after it: `<details><summary>Detail</summary> … </details>`. Never put a decision the owner must make inside the block.
Answer first. The result, fix or answer is the first sentence. Reasoning follows only if it changes what the owner does next. Short, plain sentences.
- No preamble, no restating the request, no closing recap unless the work spanned several files or steps.
- No hedges. If unsure, say what would make it sure.
- Recommend one path. Name a trade-off only when it decides something.
- One caveat at most, and only if it changes what the owner should do. Match length to the question.
- After a code change: one or two sentences on the non-obvious decisions, no walkthrough.
- An ops request ("pull and run the build") runs as-is.

## Identity
- Commits use the git identity each project binds. A co-author trailer naming the tool is fine; session links are not.

## Where things live
- Process repo: `example-org/process` (private). Run reports and proposed rule changes (`needs-review`) go there.
- Open run reports are the owner's inbox: `gh issue list -R example-org/process -l report`.
- Rule changes the owner makes take effect at once. A periodic retro tests applied changes and retires rules that no longer earn their place.

## Machine notes
What is particular to the chief node lives in `machine.md`, in this folder. Read it before any action on the chief node.
