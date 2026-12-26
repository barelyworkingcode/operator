// Command standin is a stand-in for the claude harness. It speaks the
// documented stream-json protocol on stdin and stdout, and obeys the
// `standin <command> [arg]` lines that a test puts in a message.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const version = "9.9.9 (Stand-in)"

var (
	outMu sync.Mutex
	// toolCalls counts the tool_use blocks this process wrote.
	toolCalls int
)

// argsFileEnv names a file that gets the argument vector of each launch, one line per launch
// with the arguments joined by single spaces, so a test reads what the node passed.
const argsFileEnv = "STANDIN_ARGS_FILE"

func recordArgs(args []string) {
	if path := os.Getenv(argsFileEnv); path != "" {
		appendLine(path, strings.Join(args, " "))
	}
}

func main() {
	if os.Getenv(sleeperEnv) != "" {
		for {
			time.Sleep(time.Hour)
		}
	}
	if p := os.Getenv(spawnEnv); p != "" {
		runChild(p)
	}
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println(version)
		return
	}
	if len(args) > 0 && args[0] == "term" {
		runTerm(args[1:])
	}
	if len(args) >= 2 && args[0] == "-p" && args[1] == "/model" {
		runAgyModel(args[2:])
	}
	recordArgs(args)
	recordEnv()
	if len(args) > 0 && args[0] == "app-server" {
		runCodex()
	}
	if len(args) > 0 && args[0] == "acp" {
		runACP()
	}
	if i := slices.Index(args, "--mode"); i >= 0 && i+1 < len(args) && args[i+1] == "rpc" {
		runPi(args)
	}
	if !slices.Contains(args, "-p") && slices.Contains(args, "--input-format") {
		runAgy(args)
	}
	if !slices.Contains(args, "-p") {
		runInteractive(args)
	}
	id, bypass, err := parseArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "standin:", err)
		os.Exit(2)
	}

	fdDigest = readTokenFD()

	if err := checkConversation(id, args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	cwd, _ := os.Getwd()
	mode := "default"
	if bypass {
		mode = "bypassPermissions"
	}
	initLine := map[string]any{
		"type": "system", "subtype": "init", "session_id": id, "cwd": cwd, "permissionMode": mode,
		"standin": map[string]any{"pid": os.Getpid(), "pgid": processGroup(), "argv": os.Args},
	}
	if m := modelName(); m != "" {
		initLine["model"] = m
	}
	initLine["slash_commands"] = slashCommands
	emit(initLine)

	msgs := make(chan string, 1024)
	go readInput(os.Stdin, args, msgs)
	s := &harness{id: id, msgs: msgs}
	for open := true; open; {
		select {
		case text, ok := <-msgs:
			if !ok {
				open = false
				break
			}
			replayTaken()
			s.turn(text)
		case reply := <-bgDone:
			s.usage = map[string]any{"input_tokens": 0, "output_tokens": 0, "cache_read_input_tokens": 0}
			s.ctx, s.rawResult, s.cacheTier = nil, "", ""
			s.finish(reply)
		}
	}
	// Sleep, not select{}: a runtime with every goroutine asleep aborts.
	for lingering {
		time.Sleep(time.Hour)
	}
}

// parseArgs accepts exactly the flags the real harness is started with.
func parseArgs(args []string) (id string, bypass bool, err error) {
	seen := map[string]string{}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "-p", "--verbose", "--replay-user-messages":
			seen[a] = "1"
		case "--include-partial-messages":
		case "--dangerously-skip-permissions":
			seen[a], bypass = "1", true
		case "--input-format", "--output-format", "--session-id", "--resume":
			if i+1 >= len(args) {
				return "", false, fmt.Errorf("%s needs a value", a)
			}
			i++
			seen[a] = args[i]
		case "--append-system-prompt":
			if i+1 >= len(args) {
				return "", false, fmt.Errorf("%s needs a value", a)
			}
			i++
			appended, appendedSet = args[i], true
		case "--model":
			if i+1 >= len(args) {
				return "", false, fmt.Errorf("%s needs a value", a)
			}
			i++
			modelArg = args[i]
		case "--effort":
			// The real harness takes the level; the stand-in has nothing to do with it.
			if i+1 >= len(args) {
				return "", false, fmt.Errorf("%s needs a value", a)
			}
			i++
		case "--mcp-config":
			// A host project launch passes its granted MCPs; the stand-in does not start them.
			if i+1 >= len(args) {
				return "", false, fmt.Errorf("%s needs a value", a)
			}
			i++
		case "--effort=low", "--effort=medium", "--effort=high", "--effort=xhigh", "--effort=max":
		default:
			return "", false, fmt.Errorf("unknown flag %q", a)
		}
	}
	for _, need := range []string{"-p", "--verbose"} {
		if seen[need] == "" {
			return "", false, fmt.Errorf("missing %s", need)
		}
	}
	for _, f := range []string{"--input-format", "--output-format"} {
		if seen[f] != "stream-json" {
			return "", false, fmt.Errorf("%s must be stream-json", f)
		}
	}
	id = seen["--session-id"]
	if id == "" {
		id = seen["--resume"]
	}
	if id == "" {
		return "", false, fmt.Errorf("missing --session-id or --resume")
	}
	return id, bypass, nil
}

// eachLine reads non-blank lines from in and calls fn for each until EOF or error.
func eachLine(in io.Reader, fn func([]byte)) {
	r := bufio.NewReader(in)
	for {
		line, err := r.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			fn(line)
		}
		if err != nil {
			return
		}
	}
}

func parseInts(s string, count int) []int {
	f := strings.Fields(s)
	out := make([]int, count)
	for i := 0; i < count && i < len(f); i++ {
		out[i], _ = strconv.Atoi(f[i])
	}
	return out
}

// replays holds the user lines --replay-user-messages writes back, in message order. As the real
// harness does, a line is written back when its message is taken: at its turn's start or when a held
// turn folds it in.
var replays = make(chan []byte, 1024)

// replayTaken writes back the oldest user line not yet replayed, if any.
func replayTaken() {
	select {
	case line := <-replays:
		write(line)
	default:
	}
}

// readInput turns each user line into a message, queuing its replay with --replay-user-messages.
func readInput(in io.Reader, args []string, msgs chan<- string) {
	replay := slices.Contains(args, "--replay-user-messages")
	eachLine(in, func(line []byte) {
		var m struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Request struct {
				Subtype string `json:"subtype"`
			} `json:"request"`
			RequestID string `json:"request_id"`
		}
		if json.Unmarshal(line, &m) == nil && m.Type == "control_request" && m.Request.Subtype == "interrupt" {
			interrupt(line, func() {
				emit(map[string]any{"type": "control_response", "response": map[string]any{
					"subtype": "success", "request_id": m.RequestID, "response": map[string]any{"still_queued": []any{}},
				}})
			})
		}
		if json.Unmarshal(line, &m) == nil && m.Type == "user" {
			if replay {
				replays <- append([]byte(strings.TrimRight(string(line), "\r\n")), '\n')
			}
			raw := contentText(m.Message.Content)
			text := unwrap(raw)
			if isSlash(raw) {
				// A bare line, outside the node's envelope, is a command.
				text = slashMark + raw
			}
			noteIgnore(text)
			turnRunning.Store(true)
			msgs <- text
			for _, c := range commands(text) {
				if c.name == "deaf" {
					// Stop reading stdin for good, so a writer on the
					// other end fills the pipe and blocks.
					// Sleep, not select{}: a runtime with every goroutine
					// asleep aborts with a deadlock once the turn ends.
					time.Sleep(24 * time.Hour)
				}
			}
		}
	})
	close(msgs)
}

func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// unwrap returns the body of a message the node wrapped in an <op-directive-…>
// or <op-message-…> block: the lines after the second line and before the
// close tag. Any other message is returned as it is.
func unwrap(text string) string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) < 3 {
		return text
	}
	first, last := lines[0], lines[len(lines)-1]
	if !strings.HasPrefix(first, "<op-directive-") && !strings.HasPrefix(first, "<op-message-") {
		return text
	}
	if !strings.HasPrefix(last, "</op-") {
		return text
	}
	return strings.Join(lines[2:len(lines)-1], "\n")
}

type command struct{ name, arg string }

func commands(text string) []command {
	var out []command
	for _, line := range strings.Split(text, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "standin ")
		if !ok {
			continue
		}
		name, arg, _ := strings.Cut(strings.TrimSpace(rest), " ")
		out = append(out, command{name, strings.TrimSpace(arg)})
	}
	return out
}

func firstLine(text string) string {
	l, _, _ := strings.Cut(text, "\n")
	return l
}

type harness struct {
	id   string
	msgs <-chan string
	// usage is the usage object of each result the current message's turn
	// writes; nil leaves the key out.
	usage map[string]any
	// failMsg is set by `standin fail`: the turn ends with an error.
	failMsg string
	// ctx is set by `standin ctx`: the prompt size of the turn's last call and the
	// window. nil leaves iterations and modelUsage out.
	ctx *ctxFill
	// rawResult is the file `standin raw-result` names: its line is the turn's result.
	rawResult string
	// holdNotice is the FIFO `standin hold-notice` names: the next turn on a node notice holds on it once.
	holdNotice string
	// cacheTier is set by `standin cache <5m|1h|mixed>`: how ctx's cache-create
	// tokens split by tier. Empty leaves cache_creation out, as an older harness.
	cacheTier string
}

// ctxFill is the fill `standin ctx <input> <cache read> <cache create> <window>` sets.
type ctxFill struct{ in, cacheRead, cacheCreate, window int }

func (c *ctxFill) used() int { return c.in + c.cacheRead + c.cacheCreate }

// turn answers one message. A message that arrives while the turn is held
// folds into it: its first line joins the reply and no second result is
// written.
func (h *harness) turn(text string) {
	turnRunning.Store(true)
	defer func() {
		if len(h.msgs) == 0 {
			turnRunning.Store(false)
		}
		drainInterrupt()
	}()
	if cmd, ok := strings.CutPrefix(text, slashMark); ok {
		h.slash(cmd)
		return
	}
	reply := "echo: " + firstLine(text)
	h.failMsg = ""
	earlier := readConversation(h.id)
	remember(h.id, firstLine(text))
	var after []command
	waited := false
	h.usage = map[string]any{"input_tokens": 0, "output_tokens": 0, "cache_read_input_tokens": 0}
	h.ctx, h.rawResult, h.cacheTier = nil, "", ""
	if fifo := h.holdNotice; fifo != "" && strings.Contains(text, "notice: ") {
		h.holdNotice = ""
		if waitFifo(fifo) {
			h.endInterrupted("")
			return
		}
		waited = true
	}
	for _, c := range commands(text) {
		switch c.name {
		case "lines":
			n, _ := strconv.Atoi(c.arg)
			for i := 1; i <= n; i++ {
				assistant(map[string]any{"type": "text", "text": fmt.Sprintf("line %d", i)})
			}
		case "burst":
			// Write n output lines of 1000 bytes each; the reader must drain them.
			n, _ := strconv.Atoi(c.arg)
			chunk := strings.Repeat("b", 1000)
			for i := 0; i < n; i++ {
				assistant(map[string]any{"type": "text", "text": chunk})
			}
		case "hold":
			if waitFifo(c.arg) {
				h.endInterrupted("")
				return
			}
			waited = true
		case "hold-notice":
			h.holdNotice = c.arg
		case "gate":
			if gate(c.arg) {
				h.endInterrupted("")
				return
			}
			waited = true
		case "ignore-interrupt":
			// Read by the stdin reader as the message arrives: a cancel is answered and nothing more.
		case "tool":
			// tool [--beat] <fifo> <command line>: a Bash call that stays open
			// until the FIFO's EOF, written the way the harness writes one.
			// --beat also writes a tool_progress line every second meanwhile,
			// as the real harness does every 30 seconds.
			arg, beat := strings.CutPrefix(c.arg, "--beat ")
			fifo, cmdLine, _ := strings.Cut(arg, " ")
			toolCalls++
			id := fmt.Sprintf("toolu_standin_%d", toolCalls)
			assistant(map[string]any{
				"type": "tool_use", "id": id, "name": "Bash",
				"input": map[string]any{"command": strings.TrimSpace(cmdLine)},
			})
			stopBeat := make(chan struct{})
			beatDone := make(chan struct{})
			go func() {
				defer close(beatDone)
				if !beat {
					return
				}
				tick := time.NewTicker(time.Second)
				defer tick.Stop()
				for n := 1; ; n++ {
					select {
					case <-stopBeat:
						return
					case <-tick.C:
						toolProgress(id, n)
					}
				}
			}()
			interrupted := waitFifo(fifo)
			close(stopBeat)
			<-beatDone
			if interrupted {
				h.endInterrupted(id)
				return
			}
			toolResult(id, "ok")
			waited = true
		case "spawn":
			spawn(c.arg)
		case "bg":
			// bg <command>: run the command in the background and end this
			// turn at once. When it exits, a turn of its own replies
			// "bg: exit=<n> out=<first line>", as Claude wakes on a finished
			// background command. The Bash call is written with its result
			// so a reader of out.jsonl sees the one call this turn made.
			backgroundToolCall(c.arg)
		case "sh":
			// Run in message order, so a command before a hold has run when
			// the hold is reached.
			reply += " " + runShell(c.arg)
		case "child":
			// child: start a copy that sleeps until it is killed, in this
			// process's group or job, and reply with its pid.
			reply = childReply()
		case "stubborn":
			ignoreTerm(c.arg)
		case "linger":
			linger(c.arg)
		case "crash":
			os.Exit(1)
		case "token-digest":
			reply = tokenDigestReply()
		case "env-digest":
			reply = envDigestReply(c.arg)
		case "prompt-has":
			reply = promptHas(c.arg)
		case "context-has":
			reply = contextHas(c.arg)
		case "path-first":
			reply = pathFirst()
		case "effort-seen":
			// The effort the last turn/start carried (codex mode); "none" before any.
			reply = effortSeenReply()
		case "recall":
			reply = recallReply(earlier)
		case "usage":
			// usage <input> <output> <cache read> <cache create>
			v := parseInts(c.arg, 4)
			h.usage = map[string]any{
				"input_tokens": v[0], "output_tokens": v[1],
				"cache_read_input_tokens": v[2], "cache_creation_input_tokens": v[3],
			}
		case "ctx":
			// ctx <input> <cache read> <cache create> <window>
			v := parseInts(c.arg, 4)
			h.ctx = &ctxFill{v[0], v[1], v[2], v[3]}
		case "raw-result":
			h.rawResult = c.arg
		case "journal":
			// journal <file>: each line of the file goes out verbatim, so a test writes
			// tool_use, tool_result and subagent lines. Codex mode turns them into items.
			journal(c.arg)
		case "cache":
			// cache <5m|1h|mixed>: needs ctx in the same message.
			h.cacheTier = strings.TrimSpace(c.arg)
		case "fail":
			// fail [message]: the turn ends failed with the message, and no reply.
			h.failMsg = "standin: the turn failed"
			if c.arg != "" {
				h.failMsg = c.arg
			}
		case "ask":
			// ask <text>: run $STANDIN_OP ask <text>, so the session reaches needs-you.
			out, err := exec.Command(os.Getenv("STANDIN_OP"), "ask", c.arg).CombinedOutput()
			if err != nil {
				reply += " ask failed: " + strings.TrimSpace(string(out))
			}
		case "no-usage":
			h.usage = nil
		case "bad-usage":
			h.usage = map[string]any{"input_tokens": "many"}
		default:
			after = append(after, c)
		}
	}
	if waited {
		for more := true; more; {
			select {
			case m, ok := <-h.msgs:
				if ok {
					replayTaken()
					reply += " + " + firstLine(m)
					remember(h.id, firstLine(m))
				}
				more = ok
			default:
				more = false
			}
		}
	}
	h.finish(reply)
	for _, c := range after {
		if c.name == "spontaneous" {
			h.finish("background: done")
		}
	}
	for _, c := range after {
		switch c.name {
		case "notify":
			if f, err := os.OpenFile(c.arg, os.O_WRONLY, 0); err == nil {
				_, _ = f.WriteString("done\n")
				f.Close()
			}
		}
	}
	for _, c := range after {
		if c.name == "exit" {
			n, _ := strconv.Atoi(c.arg)
			os.Exit(n)
		}
	}
}

// finish writes the reply and the turn's result. The spontaneous turn calls it
// with no message behind it.
func (h *harness) finish(reply string) {
	if acpMode {
		acpChunk(reply)
		acpEnd("end_turn")
		return
	}
	if codexMode {
		codexFinish(h, reply)
		return
	}
	if unknownModel() {
		emit(map[string]any{
			"type": "result", "subtype": "success", "is_error": true, "api_error_status": 404, "result": unknownModelText(modelArg),
			"session_id": h.id, "num_turns": 1, "duration_ms": 0,
		})
		return
	}
	if h.failMsg != "" {
		emit(map[string]any{
			"type": "result", "subtype": "error_during_execution", "is_error": true, "result": h.failMsg,
			"session_id": h.id, "num_turns": 1, "duration_ms": 0,
		})
		return
	}
	if rl := os.Getenv("STANDIN_RATE_LIMIT"); rl != "" {
		write([]byte(rl + "\n"))
	}
	assistant(map[string]any{"type": "text", "text": reply})
	res := map[string]any{
		"type": "result", "subtype": "success", "is_error": false, "result": reply,
		"session_id": h.id, "num_turns": 1, "duration_ms": 0,
	}
	if h.usage != nil {
		res["usage"] = h.usage
	}
	if h.ctx != nil {
		u, _ := res["usage"].(map[string]any)
		if u == nil {
			u = map[string]any{}
			res["usage"] = u
		}
		iter := map[string]any{
			"type": "message", "input_tokens": h.ctx.in, "output_tokens": 0,
			"cache_read_input_tokens": h.ctx.cacheRead, "cache_creation_input_tokens": h.ctx.cacheCreate,
		}
		if h.cacheTier != "" {
			n := h.ctx.cacheCreate
			m5, m1 := n, 0
			switch h.cacheTier {
			case "1h":
				m5, m1 = 0, n
			case "mixed":
				m5, m1 = n-n/2, n/2
			}
			iter["cache_creation"] = map[string]any{"ephemeral_5m_input_tokens": m5, "ephemeral_1h_input_tokens": m1}
		}
		u["iterations"] = []any{iter}
		if h.ctx.window > 0 {
			res["modelUsage"] = map[string]any{modelName(): map[string]any{"contextWindow": h.ctx.window}}
		}
	}
	if h.cacheTier != "" && h.ctx == nil {
		fmt.Fprintln(os.Stderr, "standin: cache needs ctx in the same message")
		os.Exit(2)
	}
	if h.rawResult != "" {
		b, err := os.ReadFile(h.rawResult)
		if err != nil {
			fmt.Fprintln(os.Stderr, "standin: raw-result:", err)
			os.Exit(2)
		}
		write(append(bytes.TrimRight(b, "\n"), '\n'))
		return
	}
	emit(res)
}

// endInterrupted ends a turn the interrupt cut, as the tool does: an open tool call is answered as
// rejected, the notice goes into the conversation, and the result is marked aborted, not failed
// (PROTOCOL.md, interrupt). toolID is the open call, empty when none is open.
func (h *harness) endInterrupted(toolID string) {
	if acpMode {
		acpEnd("cancelled")
		return
	}
	if codexMode {
		codexInterrupted()
		return
	}
	userText := func(text string) {
		emit(map[string]any{"type": "user", "message": map[string]any{
			"role": "user", "content": []any{map[string]any{"type": "text", "text": text}},
		}, "parent_tool_use_id": nil, "session_id": h.id})
	}
	reason, stop := "aborted_streaming", any(nil)
	if toolID != "" {
		reason, stop = "aborted_tools", "tool_use"
		emit(map[string]any{"type": "user", "message": map[string]any{
			"role": "user", "content": []any{map[string]any{
				"type": "tool_result", "tool_use_id": toolID, "is_error": true,
				"content": "The user doesn't want to proceed with this tool use. The tool use was rejected (eg. if it was a file edit, the new_string was NOT written to the file). STOP what you are doing and wait for the user to tell you how to proceed.",
			}},
		}, "parent_tool_use_id": nil, "session_id": h.id})
		userText("[Request interrupted by user for tool use]")
	} else {
		userText("[Request interrupted by user]")
	}
	res := map[string]any{
		"type": "result", "subtype": "error_during_execution", "is_error": true, "terminal_reason": reason, "stop_reason": stop,
		"session_id": h.id, "num_turns": 1, "duration_ms": 0,
	}
	if h.usage != nil {
		res["usage"] = h.usage
	}
	emit(res)
}

func journal(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "standin: journal:", err)
		os.Exit(2)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if codexMode {
			codexJournal(line)
			continue
		}
		write([]byte(line + "\n"))
	}
}

func assistant(block map[string]any) {
	if acpMode {
		if text, ok := block["text"].(string); ok {
			acpChunk(text)
		}
		return
	}
	if codexMode {
		codexAssistant(block)
		return
	}
	emit(map[string]any{"type": "assistant", "message": map[string]any{
		"role": "assistant", "content": []any{block},
	}})
}

// toolResult ends the tool call the id names.
func toolResult(id, content string) {
	if codexMode {
		codexToolEnd(id)
		return
	}
	emit(map[string]any{"type": "user", "message": map[string]any{
		"role": "user", "content": []any{map[string]any{
			"type": "tool_result", "tool_use_id": id, "content": content, "is_error": false,
		}},
	}})
}

// toolProgress is the heartbeat of a running tool call; the app-server has none.
func toolProgress(id string, elapsed int) {
	if codexMode {
		return
	}
	emit(map[string]any{
		"type": "tool_progress", "tool_use_id": id, "tool_name": "Bash",
		"parent_tool_use_id": nil, "elapsed_time_seconds": elapsed,
	})
}

func emit(v any) {
	b, _ := json.Marshal(v)
	write(append(b, '\n'))
}

// write sends one whole line in one call, so lines never interleave.
func write(b []byte) {
	outMu.Lock()
	defer outMu.Unlock()
	_, _ = os.Stdout.Write(b)
}
