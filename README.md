# operator

You have three agents working tonight. Claude is fixing a test on your laptop. Codex is halfway through a refactor on the Linux box under the desk. A third, in a container, stopped a while ago to ask a question, and nobody saw it. You find out in the morning, when you open the right terminal on the right machine.

`op` puts all of them in one place. One small program runs on each of your machines and keeps its agents going when you close the terminal or the network drops. One page, on your desk or your phone, shows every agent, tells you which one needs you, and lets you answer with a tap. And if you want, an agent of your own, the chief, runs the others for you and asks you only what it cannot decide.

![The op page: agents on several machines, each with its state](docs/img/page-sessions.png)

## What you get

- One view of every agent on every machine, so your attention goes only where it is needed.
- An agent that runs your other agents and asks you only what it cannot settle ([the chief](#a-chief-of-staff-for-your-agents)).
- Agents that keep working when you disconnect, and conversations you can pick up again ([all your machines](#all-your-machines-one-private-network)).
- Workers boxed in containers or small virtual machines ([workers](#workers-in-containers-and-micro-vms)).
- Notice of a stall, an idle agent or a question, on the page or your phone ([nothing stalls quietly](#nothing-stalls-quietly)).
- Claude, Codex, Pi, Antigravity or any terminal program, with the model you choose ([any agent program](#any-agent-program-any-model)).
- Secrets that reach only the agent you bound them to ([secrets](#secrets-go-only-where-you-send-them)).

## Quick start

Build and install `op`. Go and git are the only things you need:

```
scripts/install.sh
```

Run a node, the small background program that keeps this machine's agents going:

```
op node up --page
```

Optional: run this once if you want your machines to reach each other, and the page to reach your phone. Skip it for a single machine.

```
op setup
```

Start an agent, then list your agents with `op ps`:

```
op start local claude --dir ~/work/acme "fix the failing test"
```

Open the page:

```
op page link --open
```

Or have your agent set it up. Give [INSTALL-PROMPT.md](INSTALL-PROMPT.md) to a coding agent in a checkout of this repo. It checks what your machine has, asks where the chief will run, whether you add other machines now, and which containers or virtual machines your workers use. Then it builds and installs `op`, starts the node and walks you through the Tailscale steps. It explains each command first and waits for your OK before it installs packages or changes system services. It never asks for a key or password in the chat (you type those in your own terminal), stops if `op` is already set up on the machine, and stops at your first passkey sign-in, which you do yourself. The machine that runs the chief must be Linux or a Mac; a Windows machine joins later.

The full walk, with adding a machine: [Getting started](docs/GETTING-STARTED.md).

![op ps in a terminal: agents on two machines with their state and topic](docs/img/cli-ps.png)

## A day with op

This is an illustration of how a day can go, not a recording. Each step is something `op` does.

- **Morning.** You tell the chief "start on the login bug in acme". It makes a topic (one piece of work, with its own lead and workers) and hands it to the topic's lead, the agent that runs that topic. The lead starts workers: agents that do the work, such as editing code, running tests and reporting back.
- **Roles.** The lead gives each worker a role, such as a planner, a developer or a reviewer, taken from your chief folder. Each worker runs in its own container.
- **You leave.** You close the terminal and walk away. The agents keep going.
- **Midday.** Your phone shows a notification that a worker needs you. Tap it to open the page, which shows the question and the worker's recommendation. One tap on "Use the recommendation" answers it.
- **Afternoon.** A test run hangs. `op` marks the worker stalled and names the command it is stuck on, and the lead decides what to do.
- **Your Claude week is nearly used up.** The sample chief folder starts the next worker on Codex instead.
- **Something risky.** The chief wants to replace a secret. It waits for your OK, which you give with a passkey tap (the fingerprint or face sign-in of your phone or laptop) on a card on the page.
- **Evening.** One goal is still open: "merge the login fix once the tests pass". While it sits open, the chief is reminded when it goes idle, so the work keeps moving. When the work is done the goal is cleared and `op` goes quiet.

## A chief of staff for your agents

*You say what you want once. An agent turns it into work and handles the routine.*

- The chief is one long-running agent that acts for you. It takes a request ("start on the login bug"), makes topics, hands them to leads, and asks you only what it cannot settle by your written rules.
- It runs on Claude, Codex, Pi or Antigravity: `op chief set --tool <t>`, then `op start chief`.
- It is woken, not polling: `op` tells it when a worker is idle, done, asks a question or stalls.
- Its working rules live in a folder you own and can keep in git. `op` writes nothing there. A complete sample folder ships in `samples/chief/`.
- Named roles, such as a planner or a reviewer, live in that folder, and a worker starts with one: `--agent <name>`.
- A long-lived Claude chief is restarted fresh before its prompt cache lapses, so a quiet chief does not pay to re-read its whole conversation. It picks up from its recent messages and open goals.
- Ask it for a design mockup and it opens in a pane on the page, on any device.

## Topics keep work apart

*Each piece of work gets its own conversation, so one job does not crowd out another.*

- A topic is one issue, design or request, with its own lead and its own workers.
- `op topic new "<title>"` starts one. The lead starts, watches and answers its workers, and reports to the chief.
- Workers in one topic can message each other. `op topic log <id>` reads the whole piece of work in order.
- `op topic done <id>` closes it, and refuses to throw away a worker's unsaved changes unless you say `--force`.
- Each topic's lead can run its own program and model: `op topic new --tool <t> --model <m>`.

![The page's topic list: open topics, each with its lead and workers](docs/img/page-topics.png)

## All your machines, one private network

*A laptop, a Linux box and a Windows PC act as one place.*

- Every machine runs the same `op`, on Windows, Mac or Linux. Its node keeps the agents running when you close the terminal or the network drops, and a conversation can be resumed.
- The machines reach each other over your private Tailscale network, built into `op`. There is no central server and nothing else to install.
- `op ps` lists the agents on every machine, and `op send <machine>/<name>` talks to any of them.
- A worker's message to a machine that is off waits and is delivered when it is back.
- Settings live on the machine that runs the chief. The others take a copy into memory, keep nothing of their own, and follow an edit within seconds.
- Add a release on the machine that runs the chief, and the other machines upgrade themselves when none of their agents is busy.
- Drop into any agent's own terminal from any of your machines with `op attach <machine>/<name>`. On the page, the Chat and Terminal switch does the same (see [the page](#the-page-on-your-desk-and-your-phone)).

## Workers in containers and micro VMs

*Let agents work freely without handing them your whole machine.*

- Each worker runs in its own container by default (`driver:docker` on macOS, Linux and Windows).
- `--isolation vm` runs a worker in a small virtual machine with its own kernel, on Linux.
- If a virtual machine cannot be made, the start is refused. `op` never quietly falls back to an ordinary container.
- A machine can require containers or VMs for every worker, and a project can only make that stricter.
- Each container or VM joins your private network as its own machine, and `op` talks to it over that network only.
- Workers on one topic share one container and one work folder. `op topic done` removes it once its work is saved.

## Nothing stalls quietly

*You hear about a stuck agent before it costs you a day.*

- `op` tells each agent's state apart: busy, idle, needs you, stalled, ended.
- A stall is a command running over 15 minutes, or no output for 5 minutes with nothing running. Both limits can be raised per agent with `--stall`, for long runs.
- `op` reports a stall with what the agent was running. It never acts on a worker's stall alone; a stalled chief is restarted on the same conversation after 3 minutes, so your messages reach it.
- The chief hears when an agent has sat idle for 30 minutes, or has gone quiet after reporting it is done.
- An agent that was waiting on a background command is nudged when that command ends.
- Open goals (`op goal add "<text>"`) keep unattended work moving. While any is open, an idle chief is reminded every 20 minutes by default, and a chief that stops unexpectedly is restarted.
- Your phone can get a notification when an agent needs you, stalls or dies, through the Pushover app (`op node up --notify`).

![The page's Goals view listing the chief's open goals](docs/img/page-goals.png)

## Any agent program, any model

*Use the agents you already pay for, and bring your own.*

- Claude, Codex, Pi and Antigravity are driven turn by turn. Any command that runs in a terminal works too, and a plain shell is built in.
- Pick the program and model for each agent: the chief (`op chief set --tool <t> --config <name>`), each topic's lead (`op topic new --tool <t> --model <m>`) and each worker (`op start ... --model <m>` or `--config <name>`).
- A program can have named setups: a model, arguments and the secrets it needs.
- Pi can use a model server on your own machine that speaks the OpenAI API. `--models-from openai=<url>` checks the model is there before the agent starts.
- To add a program: any terminal command is one `op tool add` command (see the [CLI guide](docs/CLI.md)). A new turn-by-turn program needs only the code that drives it, kept in one folder of the source.
- Give a project's agents the MCP servers you grant it. An MCP server is a tool server an agent can call. It runs on your own machine, and the agent never sees its credentials.

## Get the most from your subscriptions

*See how much of each plan is left, and spread work to match.*

- The page's Usage pane and `op usage` show how much of each subscription's limits is used (Claude's 5-hour and 7-day windows, Codex's and Antigravity's) and when each resets.
- The sample chief folder uses those numbers to pick, for each new worker, the program and model with the most room left, and the machine with the fewest running agents.
- When every plan is over its line, it holds and tells you. It never quietly switches to a lesser model.
- Pay-per-use API keys are used only when you allow them.

![The Usage pane: each subscription's windows, percent used and reset time](docs/img/page-usage.png)

## Secrets go only where you send them

*Your keys stay with you, and each agent gets only what its job needs.*

- API keys and tokens are kept on the machine that runs the chief. `op secret add <name>` asks for the value.
- You bind a secret by name to an environment variable for a program or project (`--secret <name>=env:<VAR>`). Only that agent gets the value, and it never appears in logs or listings.
- A worker in a container or VM gets only its own project's secrets, never your machine's secrets, environment, git or GitHub settings.
- Removing or replacing a secret waits for your OK.

## The page on your desk and your phone

*Everything above, in your pocket.*

- Every agent on every machine in one screen of panes, with counts of who needs you, who is stalled, busy or idle.
- A question pins at the top of its agent's pane with the agent's recommendation. "Use the recommendation" answers in one tap, or you type your own answer.
- A "Needs you" strip lists only what you can act on.
- Zoom to any pane, and press Esc to go back.

![One agent zoomed to fill the page: its conversation, a pending question and the answer box](docs/img/page-zoom.png)

- Read the tidy chat, or drop into the agent's real terminal and type when you need to take over: tap Terminal on a chat agent (on a phone, ⋯ then Terminal), tap Chat to go back. The node moves the agent to its terminal and back, and it is the same conversation both ways: the terminal opens the conversation you were having in chat, and going back to chat continues that same conversation. While you are in, its pane says `attached` and messages to it are held. `op attach <machine>/<name>` does the same from a shell.

![One agent in its Terminal view on the page, with the Chat and Terminal switch in its header](docs/img/page-terminal.png)

- On a phone the page turns into cards, the most urgent first. Tap one to open it and swipe to the next. You can add it to your home screen.

![The page on a phone: agent cards, most urgent first](docs/img/page-phone.png)

- Paste a picture into a message. With a speech service on one of your machines, you can speak your message and hear a reply read aloud (the mic needs a secure page).
- The page keeps no state of its own. It shows what the nodes say.

## You stay in charge

*Agents can do a lot alone, and the few risky things wait for you.*

- You sign in with a passkey.
- One table says who may do what. A worker cannot stop other agents, and a refusal tells the agent who acts next.
- A short list of risky actions waits for your OK even when the chief asks: removing or replacing a secret, adding an MCP server, a new release of `op`. You give it with a passkey tap on a card.
- Every message says who sent it (you, the chief, a lead or a worker), so an agent can weigh a request against an order.
- Your machines talk to each other only over your own private network.

## Small on purpose

*One tool that does one job, and stays out of your way.*

- One program with nothing else to install, the same on every machine.
- Everything is a command first, answered in text for you and in JSON for an agent, so an agent can use all of it. The page shows the same facts.
- It is small, and meant to stay small.
- `op` is built with `op`: its own development runs in its own containers.

## Guides

- [Getting started](docs/GETTING-STARTED.md): install, set up a node, add a host, start a session, open the page.
- [Chief of staff guide](docs/CHIEF-GUIDE.md): what a chief is, how to work with one, and how to organize your chief folder.
- [Architecture](docs/ARCHITECTURE.md): the pieces and where they live in the code.
- [Security model](docs/SECURITY-MODEL.md): roles, pairs, passkeys and what an agent may do alone.
- [Troubleshooting](docs/TROUBLESHOOTING.md): refusals and exit codes, with the fix.
- [Develop and test](docs/DEVELOP.md): where code is written and where it is tested.
- [Test guide](docs/testing.md): running tests in containers and in place.

## Reference

- [CLI](docs/CLI.md), [protocol](docs/PROTOCOL.md), [design](docs/DESIGN.md), [feature map](docs/FEATURES.md).
- [The chief of staff](docs/CHIEF.md), [tests and containers](docs/testing.md).
- [Vision](docs/VISION.md) and [roadmap](docs/ROADMAP.md).
