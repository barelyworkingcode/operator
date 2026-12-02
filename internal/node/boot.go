package node

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/protocol"
)

// BootResult is what InstallBoot wrote.
type BootResult struct {
	Mechanism string `json:"mechanism"`
	Path      string `json:"path"` // the file, or the task name
	Changed   bool   `json:"changed"`
	// Kind is "task" or "logon" on Windows: a task runs at startup, a Run entry at the user's logon. Empty elsewhere.
	Kind string `json:"kind,omitempty"`
}

// BootEntry is what a boot start runs.
type BootEntry struct {
	Self     string // the executable the entry runs
	StateDir string // the node's state folder
	Path     string // macOS: PATH for the node; "" leaves launchd's default
}

const (
	bootName = "op-node"

	// ServiceDirEnv and ServiceCtlEnv are the service seams: the folder for the service file and the
	// program that runs in place of each service tool. Both are set, or neither.
	ServiceDirEnv = "OP_SERVICE_DIR"
	ServiceCtlEnv = "OP_SERVICE_CTL"
)

// ServiceSeams returns the two variables. Either one alone is an error.
func ServiceSeams() (dir, ctl string, err error) {
	dir, ctl = os.Getenv(ServiceDirEnv), os.Getenv(ServiceCtlEnv)
	if (dir == "") != (ctl == "") {
		return "", "", fmt.Errorf("%s and %s are set together or not at all", ServiceDirEnv, ServiceCtlEnv)
	}
	return dir, ctl, nil
}

// runService runs a service tool. With OP_SERVICE_CTL set the program runs in its place, with the tool name first.
// Without it the tool is found on PATH. The error carries the tool's stderr; a tool that ran and failed is *exec.ExitError.
func runService(ctx context.Context, tool string, args ...string) error {
	_, ctl, err := ServiceSeams()
	if err != nil {
		return err
	}
	var cmd *exec.Cmd
	if ctl != "" {
		cmd = exec.CommandContext(ctx, ctl, append([]string{tool}, args...)...)
	} else {
		cmd = exec.CommandContext(ctx, tool, args...)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second // a job the tool starts can keep its stderr open
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return &serviceToolError{err: err, stderr: msg}
		}
		return err
	}
	return nil
}

type serviceToolError struct {
	err    error
	stderr string
}

func (e *serviceToolError) Error() string { return e.stderr }
func (e *serviceToolError) Unwrap() error { return e.err }

// Running returns the node's record when a node answers on its socket.
func Running(ctx context.Context, stateDir string) (Info, bool) { return running(ctx, stateDir) }

func bootFailed(hint, format string, a ...any) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf(format, a...), Hint: hint}
}

// writeIfChanged writes the file when its content differs and reports whether it did.
func writeIfChanged(path string, data []byte, mode os.FileMode) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	if err := atomicfile.Write(path, data, mode); err != nil {
		return false, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}
