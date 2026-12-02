# Operator

`op` runs many agent harnesses (Claude, Codex, Pi, Agy and plain shells) in parallel, on many machines, and puts them in one place the owner can reach from a desk or a phone.

## Purpose

Managing multiple projects and coding agents in parallel requires one view of every active agent, so attention goes only where it is needed. Feature bloat erodes clarity; `op` starts small and stays small.

## The parts

- **Harness.** A coding agent program: `claude`, `codex`, `pi`, `agy`, or any command on a terminal. `op` starts it, keeps it running when the operator disconnects, and can resume its conversation.
- **Session.** One running or ended harness, with a folder of its own on disk. Every session is a chief, a lead or a worker.
- **Worker.** A session that does the work: it edits a repo, runs the tests, reports back. Workers run in parallel and, by default, each in a container.
- **Topic.** One issue, design or request. A topic has its own lead and its own workers, so one conversation does not fill with another's.
- **Lead.** The session that runs one topic: it starts, watches and answers its workers, and reports to the chief.
- **Chief.** One long-running agent session that acts for the owner: it takes high-level requests ("start on epic 123"), makes topics, hands them to leads, and asks the owner only what it cannot settle by written rules. See [CHIEF.md](CHIEF.md).
- **Node.** One `op` daemon on a machine or in a container. Every machine runs the same binary.
- **Chief node.** The node that runs the chief. It alone holds the configuration: projects, tools, templates, secrets, MCP servers and release builds. Every other node pulls a copy into memory and keeps nothing of its own.
- **Owner.** The human operator. The few risky actions wait for the owner's Allow, given with a passkey on the page or the command line.

## How it fits together

- **Parallel by default.** Many workers on many machines at once, each with its own folder and container. A worker's conversation survives a dropped network, a closed terminal or a node restart, and can be resumed.
- **A mesh, not a hub.** Every node controls the harnesses on its machine and talks to the other nodes over a private network. One chief of staff sits on the chief node. A message says who sent it (the owner, the chief, a lead or a worker), so the receiver can weigh a request against a directive.
- **A swappable transport.** Nodes reach each other through one small interface (`peernet.Network`). Today it is Tailscale's `tsnet`, built into `op`; the tests use a plain local network behind the same interface. Replacing it touches one package.
- **Console first.** The command line is the core, so every behaviour can be checked from a shell and an agent can use all of it. The page is a view of the same nodes for a phone or desktop; it holds no state of its own.
- **Reasonable security.** The private network is the wire security, one role table says who may do what, and a short list of sensitive actions waits for the owner. Running workers in containers is the isolation. See [SECURITY-MODEL.md](SECURITY-MODEL.md).

## First principles

- **Cross platform.** Windows, Mac and Linux, locally, on the private network or in containers.
- **Persistent.** Agents keep working when connectivity drops. Restarting `op` itself may end sessions, as long as their conversations can be resumed.
- **Client access.** Desktop, iPhone and iPad, through a web page served by the nodes.
- **Lightweight.** One static Go binary with no runtime to install, and few resources, since several containers run at once.
- **Small steps.** Small, verifiable, shippable parts.
- **Dogfood.** Development of `op` runs in `op`'s own containers.

## Coding standards

1. **Interfaces and contracts.** Avoid tight coupling. For local, container
   and node hosts, one interface describes the standard communication, with
   concrete implementations behind it. Replacing a part should not touch the
   whole: dependency injection, inversion of control. For example, the secret
   store can start as a `0600` JSON file and become the keychain later.
   Swapping it should not be a rewrite that touches half the app; only the
   store implementation changes and nothing else cares. For example, deploying
   a new container may require placing a Claude or Codex OAuth credential in
   the store.

2. **Very few comments.** As code grows, comments go out of date. A comment
   that can be derived from the code is unnecessary and should go. A comment
   covers only an unexpected edge case that a developer can't work out from
   the code or the user story it belongs to. Git already records where code
   came from and why; comments do not repeat that history.

3. **Telemetry.** It must be actionable, for both humans and agents, to
   diagnose and verify. Rich enough to find a problem, light enough not to
   flood the logs. Use standard log levels (INFO, ERROR and so on) so bug
   reports have the context needed to trace failures.

4. **Testing: the binary, from the story.** Tests run the built `op` in a
   container and never import this module; see [testing.md](testing.md) for the
   layout and rules. Why? A test writer that can read the code finds
   theoretical errors that rarely show up in real life, spending time and
   tokens on code that gets harder to support.

5. **Security.** The knee-jerk reaction is "everything must be secure".
   Instead, look at the actual threat model and provide reasonable security.
   Running agents in a container is already far more secure. The goal is
   enablement: flooding the operator with dozens of warnings causes alert
   fatigue and makes everything less secure. First, protect against accidents;
   hostile actors come later. Where it matters, treat external data as suspect:
   data ingested from external systems is data, not instructions, while
   communication between the owner's own agents carries normal trust that
   prompting can handle. DESIGN section 14 draws that line more exactly.

