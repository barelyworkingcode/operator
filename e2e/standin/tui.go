package main

import (
	"bufio"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
)

// runInteractive is the stand-in's terminal mode, selected when it starts
// without -p. It shows a small screen on a terminal: a ready line, each typed
// line echoed back, and the new size after a resize. It writes no stream-json.
// It never returns. SIGHUP and SIGTERM end it by their default action.
func runInteractive(args []string) {
	var id, tool string
	var err error
	codexTerminal := slices.Contains(args, "--dangerously-bypass-approvals-and-sandbox")
	if codexTerminal {
		id, err = codexTerminalID(args)
	} else {
		id, tool, err = parseInteractiveArgs(args)
	}
	if err == nil && !stdinIsTerminal() {
		err = fmt.Errorf("stdin is not a terminal")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "standin:", err)
		os.Exit(2)
	}
	// Like the real tool, a start flag the conversation state refuses prints
	// the tool's own message and exits 1.
	if tool == "claude" {
		if err := checkConversation(id, args); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	fdDigest = readTokenFD()
	switch {
	case tool == "agy":
		agyTyped(id)
	case tool == "pi":
		piTyped(id)
	case codexTerminal:
		codexTyped(id)
	default:
		claudeTyped(id)
	}

	size, _ := stdinSize()
	// Lines end in \n: the cooked terminal turns it into CRLF.
	redraw := func(line string) {
		write([]byte("\x1b[2J\x1b[H" + line + "\n"))
	}
	onResize(func() {
		size, _ := stdinSize()
		redraw("standin-tui size=" + size.String())
	})
	redraw(fmt.Sprintf("standin-tui ready session=%s size=%s lines=%d", id, size, len(readConversation(id))))

	in := openInput()
	for in.Scan() {
		line := strings.TrimRight(in.Text(), "\r")
		name, arg, _ := strings.Cut(strings.TrimPrefix(line, "standin "), " ")
		switch {
		case line == "/exit":
			write([]byte("standin-tui bye\n"))
			os.Exit(0)
		case strings.HasPrefix(line, "standin ") && name == "env-digest":
			write([]byte(envDigestReply(strings.TrimSpace(arg)) + "\n"))
		case strings.HasPrefix(line, "standin ") && name == "prompt-has":
			write([]byte(promptHas(strings.TrimSpace(arg)) + "\n"))
		case strings.HasPrefix(line, "standin ") && name == "path-first":
			write([]byte(pathFirst() + "\n"))
		case strings.HasPrefix(line, "standin ") && name == "child":
			write([]byte(childReply() + "\n"))
		case strings.HasPrefix(line, "standin ") && name == "flood":
			flood(arg)
		case strings.HasPrefix(line, "standin ") && name == "token-digest":
			write([]byte(tokenDigestReply() + "\n"))
		case line == "":
			// Enter on an empty prompt or a start dialog submits nothing: the real tool writes no conversation.
		default:
			remember(id, line)
			if codexTerminal {
				writeRollout(id)
			}
			write([]byte("typed: " + line + "\n"))
		}
	}
	os.Exit(0)
}

// lineSource gives the lines typed at the terminal.
type lineSource interface {
	Scan() bool
	Text() string
}

// stdinLines reads cooked lines from stdin: the terminal has already ended each with a newline.
func stdinLines() lineSource { return bufio.NewScanner(os.Stdin) }

// flood writes kib KiB of numbered 64-byte lines, then "flood done".
func flood(arg string) {
	kib, err := strconv.Atoi(strings.TrimSpace(arg))
	if err != nil || kib < 0 {
		write([]byte("flood: needs a size in KiB\n"))
		return
	}
	const lineLen, perKiB = 64, 16
	n := 0
	for i := 0; i < kib; i++ {
		var b strings.Builder
		for j := 0; j < perKiB; j++ {
			head := fmt.Sprintf("flood %07d ", n)
			b.WriteString(head)
			b.WriteString(strings.Repeat("x", lineLen-1-len(head)))
			b.WriteByte('\n')
			n++
		}
		write([]byte(b.String()))
	}
	write([]byte("flood done\n"))
}

// parseInteractiveArgs accepts --dangerously-skip-permissions and either Claude's
// --resume/--session-id or agy's --conversation/--effort flags, or pi's --session-id alone.
// It returns the conversation and the tool: claude, agy or pi.
func parseInteractiveArgs(args []string) (string, string, error) {
	id, conv, bypass := "", "", false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--dangerously-skip-permissions":
			bypass = true
		case a == "--resume" || a == "--session-id":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("%s needs a value", a)
			}
			i++
			id = args[i]
		case a == "--conversation":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("%s needs a value", a)
			}
			i++
			conv = args[i]
		case a == "--append-system-prompt":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("%s needs a value", a)
			}
			i++
			appended, appendedSet = args[i], true
		case a == "--model":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("%s needs a value", a)
			}
			i++
			modelArg = args[i]
		case a == "--effort":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("%s needs a value", a)
			}
			i++
		case strings.HasPrefix(a, "--effort="):
		default:
			return "", "", fmt.Errorf("unknown flag %q", a)
		}
	}
	if !bypass && id != "" && !slices.Contains(args, "--resume") {
		return id, "pi", nil // pi runs its terminal with --session-id and no permission flag
	}
	if !bypass {
		return "", "", fmt.Errorf("needs --dangerously-skip-permissions and --resume <id> or --session-id <id>")
	}
	if id == "" {
		if conv == "" {
			conv = newUUID() // as agy, a terminal with no --conversation begins a new one
		}
		return conv, "agy", nil
	}
	return id, "claude", nil
}

type termSize struct{ cols, rows uint16 }

func (s termSize) String() string { return fmt.Sprintf("%dx%d", s.cols, s.rows) }
