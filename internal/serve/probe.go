package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/protocol"
)

const (
	maxProbeTools = 16
	toolTimeout   = 30 * time.Second
)

// Probe answers the probe method with the facts of the machine this op runs on.
func Probe(ctx context.Context, req Request) (any, error) {
	var p protocol.ProbeParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "probe params are {\"tools\": [{\"name\": ..., \"path\": ...}]}", Hint: "see docs/PROTOCOL.md"}
		}
	}
	if len(p.Tools) > maxProbeTools {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("probe takes at most %d tools", maxProbeTools)}
	}
	for _, q := range p.Tools {
		if q.Name == "" || strings.HasPrefix(q.Name, "-") {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("tool name %q is not a command name", q.Name)}
		}
	}
	version, err := protocol.Current()
	if err != nil {
		return nil, err
	}
	self, err := executablePath()
	if err != nil {
		return nil, err
	}

	name, home := accountName(), homeDir()
	shell := shellOf(name)
	res := protocol.ProbeResult{
		OS: runtime.GOOS, Arch: runtime.GOARCH, User: name, Home: home, Shell: shell,
		Op:    protocol.OpFacts{Path: self, OpVersion: buildinfo.Version, Commit: buildinfo.Commit, Proto: version.Proto},
		Tools: make([]protocol.ToolFacts, 0, len(p.Tools)),
	}
	for _, q := range p.Tools {
		res.Tools = append(res.Tools, probeTool(ctx, shell, q))
	}
	return res, nil
}

func accountName() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	if n := os.Getenv("USER"); n != "" {
		return n
	}
	return os.Getenv("LOGNAME")
}

func homeDir() string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return h
	}
	if u, err := user.Current(); err == nil {
		return u.HomeDir
	}
	return ""
}

func probeTool(ctx context.Context, shell string, q protocol.ToolQuery) protocol.ToolFacts {
	tf := protocol.ToolFacts{Name: q.Name}
	path := q.Path
	if path == "" {
		var err error
		if path, err = findTool(ctx, shell, q.Name); err != nil {
			tf.Error = err.Error()
			return tf
		}
		if path == "" {
			return tf
		}
	} else if err := checkToolPath(path); err != nil {
		tf.Error = err.Error()
		return tf
	}
	tf.Present, tf.Path = true, path
	v, err := versionOf(ctx, path)
	if err != nil {
		tf.Error = err.Error()
		return tf
	}
	tf.Version = v
	return tf
}

// checkToolPath refuses a relative path: it would be checked against the
// working directory but run through PATH.
func checkToolPath(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%s is not an absolute path", path)
	}
	return checkExecutable(path)
}

func versionOf(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	var errb bytes.Buffer
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Stderr = &errb
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if ctx.Err() != nil {
			return "", fmt.Errorf("%s --version did not finish within %s", path, toolTimeout)
		}
		if msg, _, _ := strings.Cut(strings.TrimSpace(errb.String()), "\n"); msg != "" {
			return "", fmt.Errorf("%s --version failed: %v: %s", path, err, msg)
		}
		return "", fmt.Errorf("%s --version failed: %v", path, err)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(line), nil
}

// ShellCommand returns the built-in shell executable and its launch arguments for this host.
func ShellCommand() (path string, args []string) {
	if runtime.GOOS != "windows" {
		return LoginShell(), []string{"-l"}
	}
	return ResolveWindowsShell(lookWindowsShell, os.Getenv, func(p string) bool { return checkExecutable(p) == nil })
}

// ResolveWindowsShell resolves PowerShell (-NoLogo), falling back to cmd.exe (no args).
func ResolveWindowsShell(lookPath func(string) (string, error), getenv func(string) string, isFile func(string) bool) (path string, args []string) {
	for _, name := range []string{"pwsh.exe", "powershell.exe"} {
		if p, err := lookPath(name); err == nil && p != "" && isFile(p) {
			return p, []string{"-NoLogo"}
		}
	}
	sysRoot := strings.TrimRight(getenv("SystemRoot"), `\/`)
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	if p := sysRoot + `\System32\WindowsPowerShell\v1.0\powershell.exe`; isFile(p) {
		return p, []string{"-NoLogo"}
	}
	if p := getenv("ComSpec"); isWindowsAbs(p) && isFile(p) {
		return p, nil
	}
	if p, err := lookPath("cmd.exe"); err == nil && p != "" && isFile(p) {
		return p, nil
	}
	if p := sysRoot + `\System32\cmd.exe`; isFile(p) {
		return p, nil
	}
	return "", nil
}

func lookWindowsShell(name string) (string, error) {
	found, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	return filepath.Abs(found)
}

func isWindowsAbs(p string) bool {
	if strings.HasPrefix(p, `\\`) {
		return true
	}
	if len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		c := p[0]
		return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	}
	return false
}
