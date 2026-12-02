//go:build darwin || linux

package serve

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const fallbackShell = "/bin/sh"

// LoginShell returns this node account's login shell.
func LoginShell() string {
	return shellOf(accountName())
}

// shellOf is the login shell. It does not trust the environment alone: `container exec --user`
// sets neither USER nor SHELL.
func shellOf(name string) string {
	if s := os.Getenv("SHELL"); s != "" {
		return s
	}
	if s := accountShell(name); s != "" {
		return s
	}
	return fallbackShell
}

func accountShell(name string) string {
	if name == "" {
		return ""
	}
	switch runtime.GOOS {
	case "linux":
		return passwdShell("/etc/passwd", name)
	case "darwin":
		out, err := exec.Command("dscl", ".", "-read", "/Users/"+name, "UserShell").Output()
		if err != nil {
			return ""
		}
		_, shell, _ := strings.Cut(strings.TrimSpace(string(out)), ":")
		return strings.TrimSpace(shell)
	}
	return ""
}

func passwdShell(path, name string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Split(sc.Text(), ":")
		if len(fields) == 7 && fields[0] == name {
			return fields[6]
		}
	}
	return ""
}

func checkExecutable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if info.IsDir() || info.Mode()&0o111 == 0 {
		return fmt.Errorf("%s is not an executable file", path)
	}
	return nil
}

// findTool asks the login shell. It returns "" when the shell does not know the name. A profile
// may print to stdout, so the answer is the last line, and only a path counts:
// an alias or a function prints a word.
func findTool(ctx context.Context, shell, name string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "-l", "-c", `command -v "$1"`, "sh", name)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("the login shell %s did not answer for %s within %s", shell, name, toolTimeout)
	}
	// A profile may leave a background child holding stdout; the output read so far is the answer.
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if _, isExit := err.(*exec.ExitError); isExit {
			return "", nil
		}
		return "", fmt.Errorf("run the login shell %s: %w", shell, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	found := strings.TrimSpace(lines[len(lines)-1])
	if !filepath.IsAbs(found) || checkExecutable(found) != nil {
		return "", nil
	}
	return found, nil
}
