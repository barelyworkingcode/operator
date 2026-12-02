package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// runTerm is the stand-in's plain terminal tool, selected by `standin term`.
// It has no protocol: a ready line, the size after each resize, and a few
// slash commands. It never clears the screen. `term --note <text>` runs
// `op note <text>` right after the ready line, so a test that has no viewer
// waits on the note event. `term --flood <n>` first runs `/flood <n>`, so the
// ring fills with no viewer to be dropped as too slow. `term --exit <n>` then exits with n at once, so a
// test sees a tool end with no viewer attached. It never returns.
func runTerm(args []string) {
	if !stdinIsTerminal() {
		fmt.Fprintln(os.Stderr, "standin term: stdin is not a terminal")
		os.Exit(2)
	}
	size, _ := stdinSize()
	watchResize(func() {
		size, _ := stdinSize()
		write([]byte("standin-term size=" + size.String() + "\n"))
	})
	write([]byte("standin-term ready size=" + size.String() + "\n"))
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--flood" {
			termLine("/flood " + args[i+1])
		}
	}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--note" {
			termOp("note", args[i+1])
		}
	}
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--exit" {
			code, _ := strconv.Atoi(args[i+1])
			os.Exit(code)
		}
	}

	keys := false
	var line []byte
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		for _, c := range buf[:n] {
			if keys {
				write([]byte(fmt.Sprintf("standin-term key %02x\n", c)))
				continue
			}
			if c != '\n' && c != '\r' {
				line = append(line, c)
				continue
			}
			if len(line) == 0 {
				continue
			}
			keys = termLine(string(line)) || keys
			line = line[:0]
		}
		if err != nil {
			os.Exit(0)
		}
	}
}

// termLine runs one typed line and reports whether later input is echoed as keys.
func termLine(line string) (keys bool) {
	cmd, arg, _ := strings.Cut(line, " ")
	switch cmd {
	case "/keys":
		write([]byte("standin-term keys on\n"))
		return true
	case "/flood":
		n, _ := strconv.Atoi(arg)
		for i := 1; i <= n; i++ {
			write([]byte(fmt.Sprintf("standin-term flood %07d %s\n", i, strings.Repeat("x", 40))))
		}
	case "/title":
		write([]byte("\x1b]0;" + arg + "\x07standin-term titled\n"))
	case "/osc52":
		write([]byte("\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(arg)) + "\x07standin-term copied\n"))
	case "/mouse":
		write([]byte("\x1b[?1000h\x1b[?1002h\x1b[?1006hstandin-term mouse on\n"))
	case "/link":
		write([]byte("\x1b]8;;" + arg + "\x1b\\standin-term link\x1b]8;;\x1b\\\n"))
	case "/env":
		names := []string{}
		for _, kv := range os.Environ() {
			name, _, _ := strings.Cut(kv, "=")
			names = append(names, name)
		}
		write([]byte("standin-term env " + strings.Join(names, " ") + " end\n"))
	case "/crlf":
		write([]byte("standin-term crlf\r\r\n"))
	case "/c1":
		write([]byte("\u009b31mred standin-term c1\n"))
	case "/note":
		termOp("note", arg)
	case "/ask":
		termOp("ask", arg)
	case "/exit":
		code, _ := strconv.Atoi(strings.TrimSpace(arg))
		os.Exit(code)
	default:
		write([]byte("standin-term got: " + line + "\n"))
	}
	return false
}

// termOp runs the op binary that STANDIN_OP names; the session's own
// environment (OP_SESSION, HOME) carries through.
func termOp(verb, text string) {
	out, err := exec.Command(os.Getenv("STANDIN_OP"), verb, text).CombinedOutput()
	status := "ok"
	if err != nil {
		status = "failed: " + strings.TrimSpace(string(out))
	}
	write([]byte("standin-term " + verb + " " + status + "\n"))
}
