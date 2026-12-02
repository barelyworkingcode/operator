//go:build windows

package serve

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const defaultPathExt = ".COM;.EXE;.BAT;.CMD"

// LoginShell is unavailable until a Windows shell is chosen for the built-in tool.
func LoginShell() string {
	return ""
}

// shellOf is %ComSpec%: 9b decides what a remote command needs.
func shellOf(string) string {
	if s := os.Getenv("ComSpec"); s != "" {
		return s
	}
	return "cmd.exe"
}

// checkExecutable takes a regular file whose extension is in PATHEXT.
func checkExecutable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not an executable file", path)
	}
	ext := filepath.Ext(path)
	pathExt := os.Getenv("PATHEXT")
	if pathExt == "" {
		pathExt = defaultPathExt
	}
	for _, e := range strings.Split(pathExt, ";") {
		if e != "" && strings.EqualFold(e, ext) {
			return nil
		}
	}
	return fmt.Errorf("%s is not an executable file: %q is not in PATHEXT", path, ext)
}

// findTool searches the node's own PATH, with PATHEXT, not a login shell. It returns "" when the
// name is not there.
func findTool(_ context.Context, _, name string) (string, error) {
	if strings.ContainsAny(name, `:\/`) {
		return "", nil
	}
	found, err := exec.LookPath(name)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, exec.ErrDot) {
			return "", nil
		}
		return "", fmt.Errorf("look up %s: %w", name, err)
	}
	abs, err := filepath.Abs(found)
	if err != nil || checkExecutable(abs) != nil {
		return "", nil
	}
	return abs, nil
}
