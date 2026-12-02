# Getting started

From nothing to an open page. Each step has one command and one link to the power door.

## 1. Install

Build `op` from a checkout (Go and git are the only needs) and put it on your `PATH`:

```
scripts/install.sh
```

It builds with `scripts/build.sh` (which empties `dist/` and writes `dist/op-<os>-<arch>`, with `.exe` on Windows) and links `dist/op-<os>-<arch>` as `op` in `~/bin`, or in `OP_BIN_DIR` if set. Check with `op version`.

## 2. Run a node

```
op node up --page
```

The node is the one long-lived `op` of this machine. It keeps your sessions alive when you close the terminal. To install and start it at every login as the live node (`~/.op/bin/op`), run `scripts/node-setup.sh --no-join --op dist/op-<os>-<arch>` instead (for development, use a scratch `HOME`). See "Node" in the [feature map](FEATURES.md).

## 3. Set up the tailnet (optional)

```
op setup
```

Run it once if you want your machines to reach each other and the page from your phone. It prints each step and checks it. Skip it for a single machine. Power door: [DESIGN.md](DESIGN.md) section 11.

## 4. Add a host

A host is a machine `op` can run sessions on. This machine is `local`. To add a machine, run `scripts/node-setup.sh` on it (`scripts/node-setup.ps1` on Windows; copy `op` there first), which installs and joins its node to the tailnet. Then, on this machine:

```
op node add testbox
op node ls
```

`op node ls` lists every host with its state. Power door: `op container` in [CLI.md](CLI.md).

## 5. Start a session

```
op start local claude --dir ~/work/acme "fix the failing test"
op ps
op send <session> "also update the docs"
```

`op ps` lists sessions. `op send` talks to one. Use `codex` in place of `claude` for Codex. A tool can have named configurations (a model, extra arguments, the secrets it needs): `op start local pi --config <name> --dir <folder>` picks one, and `op tool ls` lists them. The `--dir` is the folder the tool works in; `~` and `~/<folder>` mean your home folder (a tool started in the home folder itself can raise macOS prompts for Desktop, Photos and Documents; pick a project folder instead), `op start` and a project launch mark the folder trusted in Claude's config so the tool asks no trust question, and `op project create <name> --dir <dir> --tool <tool>` records a folder once so you never retype it. Power door: `op start` in [CLI.md](CLI.md).

## 6. Open the page

```
op page link --open
```

The page shows every session on every node, and you can answer questions from it. On a phone, use `op page link` and open the link. If a command is refused, see [TROUBLESHOOTING.md](TROUBLESHOOTING.md).

## Next

- Who may do what: [SECURITY-MODEL.md](SECURITY-MODEL.md). Log in with a passkey: `op owner login --enroll`.
- Let an agent run others for you: [CHIEF-GUIDE.md](CHIEF-GUIDE.md) (best practices and folder setup) and [CHIEF.md](CHIEF.md) (reference).
- Start a session with a named role, such as `op start local claude --dir <repo> --agent planner "<brief>"`: `op agent ls` lists the agents, and your own live in `~/.op/agents/` ([CLI.md](CLI.md), `op agent`).
