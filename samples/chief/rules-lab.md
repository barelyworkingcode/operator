# Worker hosts

Read when choosing a host or briefing work on a worker host.

- The chief runs on its own node (`local`): no workers, builds or tests there, apart from the release build in the `release` skill.
- Worker hosts are the nodes in `nodes.conf` (container or VM hosts); `bin/pick-node` picks one. Which host serves which project is in `workflows/repo-<project>.md`.
- Workers there run in a container or VM started with `--project`: they clone and branch inside it with the project's bound credentials, and the host itself never runs git network work.
- `op start <host> <tool> --project <p>` hands the session its project's secrets. A host listing fewer secrets is not a block and never a question for the owner; start the work and let the worker find any real gap.
- Look at a host through op (`op node ls`, `op container`, a shell session started with `op start <host> shell`), not through ssh.
- A worker may push and open PRs; the PM merges with `merge-check` on the chief node. Brief it to never print or store a token.
- `op setup` and `op owner login --enroll` are the owner's; scratch nodes cannot start sessions without an owner passkey. Test with the repo's own test path and stand-in tools.
- A host that is also a hypervisor or a model server runs workers only through op's VM or container path, never directly.
