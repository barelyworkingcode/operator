// Package docker drives the docker CLI. It inherits op's environment, so DOCKER_HOST and
// DOCKER_CONTEXT choose the daemon; op sets neither.
package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"syscall"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/container/engine"
)

type Runtime struct {
	*engine.Engine
}

func New() *Runtime {
	return &Runtime{Engine: &engine.Engine{Bin: "docker", Prog: "docker", Classify: classify}}
}

func (r *Runtime) Name() string { return container.Docker }

func (r *Runtime) Capabilities() container.Capabilities {
	return container.Capabilities{
		Isolation: container.IsolationSharedKernel, Exec: true, UserFromImage: true,
		MemoryCap: true, PidsLimit: true, NoNewPrivs: true, BindOwnership: true, Storage: container.StorageVolume,
	}
}

type Error struct {
	Op   string
	Msg  string
	kind error
}

func (e *Error) Error() string { return fmt.Sprintf("docker %s: %s", e.Op, e.Msg) }
func (e *Error) Unwrap() error { return e.kind }

func (r *Runtime) Advice(a container.Advice, arg string) string {
	_, err := exec.LookPath("colima")
	return adviceFor(runtime.GOOS, err == nil, a, arg)
}

// adviceFor words a hint for goos. colima says whether the colima binary is on PATH (macOS start only).
func adviceFor(goos string, colima bool, a container.Advice, arg string) string {
	switch a {
	case container.AdviceInstall:
		switch goos {
		case "darwin":
			return "run: brew install --cask docker"
		case "windows":
			return "run: winget install Docker.DockerDesktop"
		}
		return "install Docker from https://docs.docker.com/engine/install/, then run the command again"
	case container.AdviceRemoveContainer:
		return "docker rm --force -v " + arg
	case container.AdviceRemoveVolume:
		return "docker volume rm " + arg
	case container.AdviceListImages:
		return "docker image ls"
	}
	switch goos {
	case "darwin":
		if colima {
			return "run: colima start"
		}
		return "run: open -a Docker"
	case "windows":
		return `run: & "C:\Program Files\Docker\Docker\Docker Desktop.exe"`
	}
	return "run: sudo systemctl start docker"
}

// classify checks "unavailable" first: a missing context also says "not found".
func classify(stderr string) error {
	low := strings.ToLower(stderr)
	switch {
	case strings.Contains(low, "cannot connect to the docker daemon"),
		strings.Contains(low, "error during connect"),
		strings.Contains(low, "is the docker daemon running"),
		strings.Contains(low, "context") && (strings.Contains(low, "not found") || strings.Contains(low, "does not exist")):
		return container.ErrUnavailable
	case strings.Contains(low, "no such"):
		return container.ErrNotFound
	}
	return nil
}

func (r *Runtime) Check(ctx context.Context) error {
	_, err := r.Run(ctx, "version", "version", "--format", "{{.Server.Version}}")
	var de *engine.Error
	if errors.As(err, &de) {
		return fmt.Errorf("%w: %s", container.ErrUnavailable, de.Msg)
	}
	return err
}

func (r *Runtime) Usage(ctx context.Context, names []string) ([]container.Usage, error) {
	if len(names) == 0 {
		return nil, nil
	}
	args := append([]string{"stats", "--no-stream", "--format", "{{json .}}", "--"}, names...)
	out, err := r.Run(ctx, "stats", args...)
	if err != nil {
		return nil, err
	}
	want := engine.Set(names)
	var list []container.Usage
	for _, line := range strings.Split(string(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var row struct {
			Name     string `json:"Name"`
			MemUsage string `json:"MemUsage"`
		}
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, &Error{Op: "stats", Msg: "cannot read the runtime's JSON: " + err.Error()}
		}
		if !want[row.Name] {
			continue
		}
		used, limit, err := engine.ParseMemUsage(row.MemUsage)
		if err != nil {
			continue // a container that has just stopped reports "-- / --"
		}
		u := container.Usage{Name: row.Name, MemoryUsedBytes: used, MemoryLimitBytes: limit}
		// A failed read leaves CPU seconds at 0: the container may not expose cgroup v2.
		if stat, err := r.Run(ctx, "exec", "exec", row.Name, "cat", "/sys/fs/cgroup/cpu.stat"); err == nil {
			u.CPUUsedSeconds = cpuSeconds(string(stat))
		}
		list = append(list, u)
	}
	return list, nil
}

func (r *Runtime) Create(ctx context.Context, spec container.CreateSpec) error {
	if spec.Net == container.NetLoopbackPort && (spec.NetPort < 1 || spec.NetPort > 65535) {
		return &Error{Op: "create", Msg: fmt.Sprintf("net loopback-port needs a port from 1 to 65535, not %d", spec.NetPort)}
	}
	if ok, err := r.ImageExists(ctx, spec.Image); err != nil {
		return err
	} else if !ok {
		return container.ImageMissing(spec.Image)
	}
	args := []string{"create", "--name", spec.Name}
	if spec.Init {
		args = append(args, "--init")
	}
	if spec.CPUs > 0 {
		args = append(args, "--cpus", fmt.Sprint(spec.CPUs))
	}
	if spec.Memory != "" {
		args = append(args, "--memory", spec.Memory)
	}
	args = append(args, "--pull", "never")
	args = append(args, engine.HardeningArgs(spec)...)
	for _, m := range spec.Mounts {
		opt, err := engine.MountArg(r.Prog, m)
		if err != nil {
			return err
		}
		args = append(args, "--mount", opt)
	}
	args = append(args, spec.Image)
	switch {
	case len(spec.Cmd) > 0:
		args = append(args, spec.Cmd...)
	case !spec.Init:
		args = append(args, "tail", "-f", "/dev/null")
	}
	_, err := r.Run(ctx, "create", args...)
	return err
}

const (
	workDir  = "/work"
	workUser = "dev"
)

// Start returns after one inspect: `docker start` returns once the process has started, so no poll.
// A fresh volume mounted at /work has a root-owned top folder, so Start hands it to dev; chown on an
// owned folder changes nothing, so it runs on every start. A bind keeps the host's ownership.
func (r *Runtime) Start(ctx context.Context, name string) error {
	if _, err := r.Run(ctx, "start", "start", "--", name); err != nil {
		return err
	}
	raw, err := r.InspectRaw(ctx, "inspect", []string{name})
	if err != nil {
		return err
	}
	if len(raw) == 0 || !raw[0].State.Running {
		return &Error{Op: "start", Msg: "container " + name + " is not running after start"}
	}
	for _, m := range raw[0].Mounts {
		if m.Destination == workDir && m.Type == "volume" {
			return r.ownWork(ctx, name)
		}
	}
	return nil
}

func (r *Runtime) ownWork(ctx context.Context, name string) error {
	var errb bytes.Buffer
	code, err := r.Exec(ctx, name, container.ExecSpec{
		Args: []string{"chown", workUser + ":" + workUser, workDir},
		User: "root", Stdout: &errb, Stderr: &errb,
	})
	if err != nil {
		return err
	}
	if code != 0 {
		return &Error{Op: "start", Msg: fmt.Sprintf("cannot give %s to %s in %s (exit %d): %s", workDir, workUser, name, code, engine.LastLine(errb.String()))}
	}
	return nil
}

func (r *Runtime) Open(ctx context.Context, name string, spec container.OpenSpec) (container.Channel, error) {
	return container.OpenWithExec(ctx, r, name, spec)
}

func (r *Runtime) Stop(ctx context.Context, name string) error {
	_, err := r.Run(ctx, "stop", "stop", "--", name)
	return err
}

func (r *Runtime) Destroy(ctx context.Context, name string) error {
	_, err := r.Run(ctx, "rm", "rm", "--force", "-v", "--", name)
	return err
}

func (r *Runtime) Exec(ctx context.Context, name string, spec container.ExecSpec) (int, error) {
	args := []string{"exec"}
	if spec.Interactive {
		args = append(args, "--interactive")
	}
	if spec.TTY {
		args = append(args, "--tty")
	}
	if spec.User != "" {
		args = append(args, "--user", spec.User)
	}
	if spec.Dir != "" {
		args = append(args, "--workdir", spec.Dir)
	}
	for _, n := range spec.EnvNames {
		// A bare key makes docker inherit the value from this process's environment;
		// a NAME=value here would put the value in argv.
		if n == "" || strings.Contains(n, "=") {
			return 0, errors.New("exec: an environment entry must be a bare variable name")
		}
		args = append(args, "--env", n)
	}
	args = append(append(args, name), spec.Args...)
	cmd, err := r.Command(ctx, args...)
	if err != nil {
		return 0, err
	}
	cmd.Stdin, cmd.Stdout = spec.Stdin, spec.Stdout
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if spec.Stderr != nil {
		cmd.Stderr = spec.Stderr
	}
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &exit):
		if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil // the shell convention for a killed command
		}
		return exit.ExitCode(), nil
	}
	msg := execFailure(errb.String(), err)
	return 0, &Error{Op: "exec", Msg: msg, kind: classify(msg)}
}

func execFailure(stderr string, err error) string {
	if msg := engine.LastLine(stderr); msg != "" {
		return msg
	}
	return err.Error()
}

var _ container.DiskUser = (*Runtime)(nil)

// DiskHeld is on Docker alone: podman, behind krun, does not take `system df -v --format json`.
func (r *Runtime) DiskHeld(ctx context.Context) (container.DiskHeld, error) {
	return r.Engine.SystemDiskHeld(ctx)
}
