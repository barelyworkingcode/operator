# Machine notes: the chief node

The chief runs on its own node (`local`). It holds the chief, the topic PMs, the op state (`~/.op`), the release store and the mesh configuration. It is not a dev or test box. Replace this file with what is particular to your chief node.

- **No work here**: no workers, builds or tests (`AGENTS.md`, Standing decisions), apart from the release build. Workers run on the hosts in `nodes.conf`.
- **Merging**: the PM runs `~/chief/bin/merge-check/merge-check -R <owner/repo> <PR> --merge` here. It reads the PR through `gh` and needs no checkout; it merges only when every condition holds. Each merge goes in the run report.
- **Live node**: `~/.op` and the node's ports are live state. Restart or upgrade only on the owner's word (`rules-quota-upgrade.md`).
- **Retro**: a periodic retro reads the chief and PM transcripts here and proposes rule changes as issues in the process repo, labelled `needs-review`.
