package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// bgDone carries the reply of each finished bg command to the main loop,
// which writes it as a turn of its own.
var bgDone = make(chan string, 16)

// runShell runs the command line with /bin/sh, in the harness's environment,
// and returns "sh: exit=<code> out=<first stdout line>". When the folder that
// holds the suite's built op sits beside this stand-in's folder, it leads PATH;
// else PATH is left as it is, as in a container.
func runShell(line string) string {
	cmd := shellCommand(line)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = os.Stderr
	return shellReply("sh", cmd.Run(), out.String())
}

// startBackground runs the command line as runShell does, without waiting.
// Its reply goes to bgDone when it exits.
func startBackground(line string) {
	cmd := shellCommand(line)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		bgDone <- shellReply("bg", err, "")
		return
	}
	go func() { bgDone <- shellReply("bg", cmd.Wait(), out.String()) }()
}

// shellCommand is /bin/sh -c line in the harness's environment; on Windows it
// is PowerShell.
func shellCommand(line string) *exec.Cmd {
	cmd := exec.Command("/bin/sh", "-c", line)
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", line)
	}
	cmd.Env = os.Environ()
	if exe, err := os.Executable(); err == nil {
		opDir := filepath.Dir(filepath.Dir(exe))
		if st, err := os.Stat(filepath.Join(opDir, "op")); err == nil && !st.IsDir() {
			env := []string{"PATH=" + opDir + string(os.PathListSeparator) + os.Getenv("PATH")}
			for _, kv := range cmd.Env {
				if !strings.HasPrefix(kv, "PATH=") {
					env = append(env, kv)
				}
			}
			cmd.Env = env
		}
	}
	return cmd
}

// shellReply is "<word>: exit=<code> out=<first stdout line>".
func shellReply(word string, err error, stdout string) string {
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	first, _, _ := strings.Cut(stdout, "\n")
	return fmt.Sprintf("%s: exit=%d out=%s", word, code, first)
}

// pathFirst answers path-first from the harness's own environment.
func pathFirst() string {
	first, _, _ := strings.Cut(os.Getenv("PATH"), string(os.PathListSeparator))
	return "path:" + first
}

// backgroundToolCall writes the Bash call of a bg command with its result, so
// a reader of out.jsonl sees the one call the turn made, and starts the command.
func backgroundToolCall(line string) {
	toolCalls++
	id := fmt.Sprintf("toolu_standin_%d", toolCalls)
	assistant(map[string]any{
		"type": "tool_use", "id": id, "name": "Bash",
		"input": map[string]any{"command": line, "run_in_background": true},
	})
	toolResult(id, "started")
	startBackground(line)
}
