package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/container"
)

const (
	opPath     = "/usr/local/bin/op"
	opUser     = "dev"
	opWorkDir  = "/work"
	stderrKeep = 1024
	writeWait  = 2 * time.Second
)

// Exit codes a shell gives for a command it cannot find or cannot run. The
// runtime's own exec reports both as 1, so Dial goes through sh.
const (
	exitNotExecutable = 126
	exitNotFound      = 127
	exitNoFile        = 3 // the probe script's own code for "no file at the path"
)

// containerExec reaches the op in a container through `container exec`.
type containerExec struct {
	rt   container.Runtime
	name string
	// attach dials a node that is the container's main process: the pipe waits for it and never starts one.
	attach bool
	// hostKey is the key whose hash the container's node accepts as the operator; "" for a container made before it.
	hostKey string
}

func newContainerExec(rt container.Runtime, name string, attach bool, hostKey string) Transport {
	return containerExec{rt: rt, name: name, attach: attach, hostKey: hostKey}
}

// HostKey is the key ConnectHello presents as the hello token.
func (c containerExec) HostKey() string { return c.hostKey }

func (containerExec) Kind() string { return "container-exec" }

type execResult struct {
	code           int
	stdout, stderr string
}

func (c containerExec) run(ctx context.Context, user string, stdin io.Reader, args ...string) (execResult, error) {
	var out, errb bytes.Buffer
	code, err := c.rt.Exec(ctx, c.name, container.ExecSpec{
		Args: args, User: user, Interactive: stdin != nil, Stdin: stdin, Stdout: &out, Stderr: &errb,
	})
	return execResult{code, out.String(), firstLine(errb.String())}, err
}

// firstLine keeps the runtime's one-line summary; its cause chain repeats it.
func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

func (r execResult) failure(what string) error {
	if r.stderr == "" {
		return fmt.Errorf("%s failed (exit %d)", what, r.code)
	}
	return fmt.Errorf("%s failed (exit %d): %s", what, r.code, r.stderr)
}

func (c containerExec) Platform(ctx context.Context) (Platform, error) {
	if !c.rt.Capabilities().Exec {
		// No command can run to ask: the image is Linux, built for the architecture the engine reports.
		arch, err := c.rt.Arch(ctx)
		if err != nil {
			return Platform{}, err
		}
		return Platform{OS: "linux", Arch: arch}, nil
	}
	r, err := c.run(ctx, "", nil, "uname", "-s", "-m")
	if err != nil {
		return Platform{}, err
	}
	if r.code != 0 {
		return Platform{}, r.failure("uname -s -m in " + c.name)
	}
	f := strings.Fields(r.stdout)
	if len(f) != 2 {
		return Platform{}, fmt.Errorf("uname -s -m in %s gave %q", c.name, strings.TrimSpace(r.stdout))
	}
	p := Platform{OS: strings.ToLower(f[0])}
	switch f[1] {
	case "x86_64", "amd64":
		p.Arch = "amd64"
	case "aarch64", "arm64":
		p.Arch = "arm64"
	default:
		return Platform{}, fmt.Errorf("container %s has the unsupported CPU %q", c.name, f[1])
	}
	return p, nil
}

// probeScript prints the SHA-256 of $1. It exits 127 without sha256sum, so the
// error can name the command, and 3 for a missing file.
const probeScript = `command -v sha256sum >/dev/null 2>&1 || exit 127
[ -f "$1" ] || exit 3
sha256sum "$1"`

func (c containerExec) sha256Of(ctx context.Context, path string) (string, error) {
	r, err := c.run(ctx, "root", nil, "sh", "-c", probeScript, "sh", path)
	if err != nil {
		return "", err
	}
	switch r.code {
	case 0:
		if f := strings.Fields(r.stdout); len(f) > 0 {
			return f[0], nil
		}
		return "", fmt.Errorf("sha256sum %s in %s gave no hash", path, c.name)
	case exitNoFile:
		return "", nil
	case exitNotFound:
		return "", fmt.Errorf("container %s has no sha256sum; the image build needs it", c.name)
	}
	return "", r.failure("sha256sum " + path + " in " + c.name)
}

const writeScript = `set -e
mkdir -p "$(dirname "$1")"
cat > "$1"
chmod 0755 "$1"`

func (c containerExec) Install(ctx context.Context, bin io.Reader, want string) (Installed, error) {
	if bin == nil {
		return Installed{}, errors.New("install: no binary to copy")
	}
	if !c.rt.Capabilities().Exec {
		return Installed{}, fmt.Errorf("cannot copy op into %s: its engine cannot run a command in a running VM; run op template build, then make the host again", c.name)
	}
	plat, err := c.Platform(ctx)
	if err != nil {
		return Installed{}, err
	}
	have, err := c.sha256Of(ctx, opPath)
	if err != nil {
		return Installed{}, err
	}
	if have == want {
		return Installed{Path: opPath}, nil
	}

	staged := opPath + ".new"
	// A cancelled ctx must not leave op.new behind.
	defer func() {
		rmCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = c.run(rmCtx, "root", nil, "rm", "-f", staged)
	}()

	r, err := c.run(ctx, "root", bin, "sh", "-c", writeScript, "sh", staged)
	if err != nil {
		return Installed{}, err
	}
	if r.code != 0 {
		return Installed{}, r.failure("writing " + staged + " in " + c.name)
	}
	got, err := c.sha256Of(ctx, staged)
	if err != nil {
		return Installed{}, err
	}
	if got != want {
		return Installed{}, fmt.Errorf("the copy in %s has SHA-256 %s, not %s", c.name, got, want)
	}
	if err := c.checkBuild(ctx, staged, plat); err != nil {
		return Installed{}, err
	}
	r, err = c.run(ctx, "root", nil, "mv", "-f", staged, opPath)
	if err != nil {
		return Installed{}, err
	}
	if r.code != 0 {
		return Installed{}, r.failure("moving " + staged + " to " + opPath + " in " + c.name)
	}
	return Installed{Path: opPath, Changed: true}, nil
}

// checkBuild runs the staged file's `version --json` and compares os and arch,
// so a file for another platform, or not an op at all, never replaces op.
func (c containerExec) checkBuild(ctx context.Context, path string, want Platform) error {
	notOp := func(why string) error {
		return fmt.Errorf("the file is not an op build for %s/%s: %s", want.OS, want.Arch, why)
	}
	r, err := c.run(ctx, "root", nil, path, "version", "--json")
	if err != nil {
		return err
	}
	if r.code != 0 {
		if r.stderr == "" {
			return notOp(fmt.Sprintf("version --json exited %d", r.code))
		}
		return notOp(fmt.Sprintf("version --json exited %d: %s", r.code, r.stderr))
	}
	var info struct{ OS, Arch string }
	if err := json.Unmarshal([]byte(r.stdout), &info); err != nil || info.OS == "" {
		return notOp("version --json did not answer with an op build")
	}
	if info.OS != want.OS || info.Arch != want.Arch {
		return notOp(fmt.Sprintf("it is built for %s/%s", info.OS, info.Arch))
	}
	return nil
}

// Dial goes through sh so a missing or unrunnable op is exit 127 or 126.
func (c containerExec) Dial(ctx context.Context) (io.ReadWriteCloser, error) {
	pipeCmd := "exec " + opPath + " node pipe"
	if c.attach {
		pipeCmd += " --attach"
	}
	ch, err := c.rt.Open(ctx, c.name, container.OpenSpec{Args: []string{"sh", "-c", pipeCmd}, User: opUser, Dir: opWorkDir})
	if err != nil {
		return nil, err
	}
	return channelConn{ch: ch, host: c.name}, nil
}

// channelConn is the node's side of a container channel: an ending of op reads as the reason it ended.
type channelConn struct {
	ch   container.Channel
	host string
}

func (c channelConn) Read(b []byte) (int, error) {
	n, err := c.ch.Read(b)
	if errors.Is(err, io.EOF) {
		if xe := c.exitError(); xe != nil {
			return n, xe
		}
	}
	return n, err
}

// Write reports why op ended when the write fails because it already has.
func (c channelConn) Write(b []byte) (int, error) {
	n, err := c.ch.Write(b)
	if err == nil {
		return n, nil
	}
	ended := make(chan error, 1)
	go func() { ended <- c.exitError() }()
	select {
	case xe := <-ended:
		if xe != nil {
			return n, xe
		}
	case <-time.After(writeWait):
	}
	return n, err
}

// Close ends stdin, which makes op node pipe finish, then waits and reports how it ended.
func (c channelConn) Close() error {
	_ = c.ch.Close()
	return c.exitError()
}

func (c channelConn) exitError() error {
	code, stderr, err := c.ch.Exit()
	return execExitError(code, stderr, err, c.host)
}

type keepWriter struct {
	mu  sync.Mutex
	buf []byte
}

func (k *keepWriter) Write(b []byte) (int, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if room := stderrKeep - len(k.buf); room > 0 {
		k.buf = append(k.buf, b[:min(room, len(b))]...)
	}
	return len(b), nil
}

func (k *keepWriter) String() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(k.buf), ""))
}

// execExitError is nil for a clean exit.
func execExitError(code int, stderr string, err error, host string) error {
	switch {
	case err != nil:
		return fmt.Errorf("run op node pipe in %s: %w", host, err)
	case code == exitNotFound || code == exitNotExecutable:
		return fmt.Errorf("%w: %s in %s (exit %d)", ErrNoOp, opPath, host, code)
	case code != 0:
		if stderr != "" {
			return fmt.Errorf("op node pipe in %s exited %d: %s", host, code, stderr)
		}
		return fmt.Errorf("op node pipe in %s exited %d", host, code)
	}
	return nil
}
