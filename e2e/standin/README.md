# standin

The model for every test. A `package main` that stands in for `claude` (and for the codex app server, the pi rpc harness,
the agy stream-json harness and a terminal TUI), plus a mock MCP server. Std lib only; it imports nothing from this module and is not `op`.
Tests never assert on model reply content; they drive the stand-in with `standin <cmd>` lines and read what it wrote.

Build: `go build -o /tmp/optest/claude ./e2e/standin` (name the binary `claude` so a node finds it as the harness).

## Modes
- default (`-p --input-format stream-json --output-format stream-json --session-id <id>`; `--mcp-config <v>` is taken and ignored): stream-json `system/init`, then per
  message an `assistant` line (`echo: <first line>` unless a knob changes it) and a `result` line.
- `app-server`: the codex app server (JSON-RPC over stdio); obeys the same `standin` lines.
- `--mode rpc`: the pi harness. It records `--append-system-prompt` and answers `prompt-has <arg>` like the claude mode.
- `--input-format stream-json --output-format stream-json` (without `-p`): the agy harness (`agy-stream-json`). It reads the `<op-instructions>` block at the head of a user event for `prompt-has <arg>`, streams `agent_response` `text_delta` chunks, tracks conversations by `--conversation <id>`, and omits `init.model` when `--model` is not passed. `-p /model --output-format json` answers the agy model probe with `command.data.id` (`--model`, else `standin-agy-<effort>`, else `standin-agy-model`, or `""` with `STANDIN_NO_MODEL`) without recording argv/env. Each turn appends a `USER_INPUT` and a `PLANNER_RESPONSE` step to agy's own log, `$HOME/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript.jsonl`.
- `term [args]`: a terminal program for the terminal view; typed `/` commands below.
- no `-p`: interactive TUI. As agy (`--conversation <id>`, else a fresh id per launch, as the real tool), it first logs each line of `standin-typed` in its working folder to agy's own log as a typed turn: `USER_INPUT`, a `GENERIC` tool result `tool output: <line>`, and `PLANNER_RESPONSE` `typed: <line>`. As Claude (`--session-id` or `--resume <id>`), it first appends each line of `standin-typed` to the conversation file (`~/.claude/projects/standin/<id>.jsonl`, which the headless mode also keeps, one Claude `user` line per message) as a `user` line and an `assistant` line `typed: <line>`. As Codex, it first appends them to the thread's rollout as `event_msg` `user_message` and `agent_message` `typed: <line>`. As pi (`--session-id <id>` with no permission flag), it first appends them to pi's session file `~/.pi/agent/sessions/standin/0_<id>.jsonl` as `message` entries, user and assistant `typed: <line>`. A line typed in the TUI is not replayed by the next headless start, as with the real tools.
- `mcp [--pid-file <p>] [--context-schema]`: the mock MCP server (below).
- `--version`: prints `9.9.9 (Stand-in)`.

## Knobs in a message
A line `standin <cmd> [arg]` anywhere in a user message. Directive and message envelope lines are stripped first.
- `lines <n>`: n assistant lines `line 1..n`.
- `burst <n>`: n output lines of 1000 bytes.
- `hold <fifo>`: block until the FIFO closes or an interrupt arrives.
- `gate <file>`: write a line every 200 ms until the file ends or an interrupt.
- `ignore-interrupt`: answer a cancel and do nothing more.
- `tool [--beat] <fifo> <cmd>`: a Bash tool call held open until the FIFO ends; `--beat` adds a `tool_progress` line per second.
- `spawn <path>`: start a child process of the stand-in at path.
- `bg <cmd>`: run in the background, end the turn, then a turn replies `bg: exit=<n> out=<first line>`.
- `sh <cmd>`: run a shell command now; its output joins the reply.
- `child`: start a sleeping child in this process group and reply with its pid.
- `stubborn <arg>`: ignore SIGTERM.
- `linger <arg>`: stay alive after stdin closes.
- `crash`: exit 1 at once.
- `exit <n>`: exit with n after the turn.
- `spontaneous`: an extra turn `background: done` after the reply.
- `notify <fifo>`: write `done` to the FIFO after the turn.
- `ask <text>`: run `$STANDIN_OP ask <text>`, so the session reaches needs-you (`op wait` exit 8).
- `token-digest`, `env-digest <arg>`, `prompt-has <arg>`, `context-has <arg>`, `path-first`, `effort-seen`, `recall`: the reply reports that fact.
- `usage <in> <out> <cache read> <cache create>`: usage block. `no-usage` omits it; `bad-usage` makes it malformed.
- `ctx <in> <cache read> <cache create> <window>`: context fill. `cache <5m|1h|mixed>` sets the tier (needs `ctx`).
- `raw-result <text>`: the result line carries this text verbatim.
- `journal <file>`: each line of the file goes out verbatim (tool_use, tool_result, subagent lines).
- `fail [message]`: the turn ends failed, no reply.

## Environment
- `STANDIN_OP`: the `op` binary that `ask` and `/ask`, `/note` run.
- `STANDIN_ARGS_FILE`: gets each launch's argv, one line per launch.
- `STANDIN_ENV_FILE`: gets each launch's environment, one JSON object per line.
- `STANDIN_INTERRUPT_FILE`: gets each interrupt request line before it is answered.
- `STANDIN_NO_MODEL`: set, the init line reports no model and agy `-p /model` returns an empty id.
- `STANDIN_CODEX_HOME`: folder of codex conversations (else `CODEX_HOME/standin-threads`, else `~/.standin/codex-threads`).
- `STANDIN_CODEX_EFFORT`: codex effort default; `STANDIN_CODEX_REPORT`: the effort codex reports, a level or `none`.
- `STANDIN_CODEX_LIMITS`: the JSON that codex `account/rateLimits/read` answers as its result; unset, the method is refused.
- `STANDIN_PI_HOME`: folder of pi conversations.
- `STANDIN_AGY_HOME`: folder of agy conversations (default `~/.standin/agy`).
- `STANDIN_SPAWN_PATH`, `STANDIN_SLEEPER`: internal, set on the stand-in's own children.
- `CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR`: the token fd it reads (for `token-digest`).

## `term` commands (typed lines)
`/keys`, `/flood <n>`, `/title <t>`, `/osc52 <t>`, `/mouse`, `/link <url>`, `/env`, `/crlf`, `/c1`, `/note <t>`, `/ask <t>`, `/exit [code]`.

## Mock MCP: `standin mcp`
Stdio JSON-RPC, one message per line. `--pid-file <p>` writes its pid; `--context-schema` declares `serverInfo.contextSchema` (`mail_accounts` on `read_note`, `calendars` on `write_note`). Tools: `read_note` (readOnlyHint), `write_note` (no
annotations), `fetch_page` (openWorldHint). A call answers `<tool> <arguments>` as text, with ` _meta=<raw>` added when the call carried `_meta`.
