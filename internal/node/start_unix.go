//go:build darwin || linux

package node

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// startDetached returns the new node's pid once it has started, also when it then fails to get ready.
func startDetached(ctx context.Context, stateDir, self string) (readyLine, int, error) {
	errLogPath := filepath.Join(dirPath(stateDir), errLogFile)
	errLog, err := os.OpenFile(errLogPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return readyLine{}, 0, fmt.Errorf("open %s: %w", errLogPath, err)
	}
	defer errLog.Close()
	r, w, err := os.Pipe()
	if err != nil {
		return readyLine{}, 0, fmt.Errorf("open the ready pipe: %w", err)
	}
	defer r.Close()

	// The child's first extra file is its descriptor 3.
	cmd := exec.Command(self, "node", "up", "--foreground")
	cmd.Dir = stateDir
	cmd.Stdout, cmd.Stderr = errLog, errLog
	cmd.ExtraFiles = []*os.File{w}
	cmd.Env = append(os.Environ(), ReadyFDEnv+"=3")
	detach(cmd)
	if err := cmd.Start(); err != nil {
		w.Close()
		return readyLine{}, 0, fmt.Errorf("start %s node up --foreground: %w", self, err)
	}
	w.Close()
	pid := cmd.Process.Pid

	type result struct {
		line readyLine
		err  error
	}
	done := make(chan result, 1)
	go func() {
		raw, err := bufio.NewReader(r).ReadBytes('\n')
		var line readyLine
		if err == nil {
			err = json.Unmarshal(raw, &line)
		}
		done <- result{line, err}
	}()
	select {
	case res := <-done:
		if res.err != nil {
			_ = cmd.Wait()
			return readyLine{}, 0, &StartError{ // reaped: the pid may be reused, so no caller may signal it
				Message: "the node ended before it was ready",
				Hint:    "read " + errLogPath,
			}
		}
		_ = cmd.Process.Release()
		return res.line, pid, nil
	case <-ctx.Done():
		return readyLine{}, pid, ctx.Err()
	}
}
