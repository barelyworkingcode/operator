// Package docker drives the docker CLI. It inherits op's environment, so DOCKER_HOST and
// DOCKER_CONTEXT choose the daemon; op sets neither.
package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/container/engine"
)

type Runtime struct {
	*engine.Inventory
}

func New() *Runtime {
	return &Runtime{Inventory: &engine.Inventory{Engine: &engine.Engine{Bin: "docker", Prog: "docker", Classify: classify}}}
}

func (r *Runtime) Name() string { return container.Docker }

func (r *Runtime) Capabilities() container.Capabilities {
	return container.Capabilities{
		Isolation: container.IsolationSharedKernel, Exec: true, UserFromImage: true,
		MemoryCap: true, PidsLimit: true, NoNewPrivs: true, BindOwnership: true, Storage: container.StorageVolume,
	}
}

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
func classify(_, stderr string) error {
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
			return nil, r.Err("stats", "cannot read the runtime's JSON: "+err.Error(), nil)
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
	args, err := r.CreateArgs(spec, engine.CreateOptions{PullNever: true, PublishFlag: "-p"})
	if err != nil {
		return err
	}
	if ok, err := r.ImageExists(ctx, spec.Image); err != nil {
		return err
	} else if !ok {
		return container.ImageMissing(spec.Image)
	}
	_, err = r.Run(ctx, "create", args...)
	return err
}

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
		return r.Err("start", "container "+name+" is not running after start", nil)
	}
	for _, m := range raw[0].Mounts {
		if m.Destination == engine.WorkDir && m.Type == "volume" {
			return r.OwnWork(ctx, name)
		}
	}
	return nil
}

func (r *Runtime) Open(ctx context.Context, name string, spec container.OpenSpec) (container.Channel, error) {
	return container.OpenWithExec(ctx, r, name, spec)
}

func (r *Runtime) Destroy(ctx context.Context, name string) error {
	_, err := r.Run(ctx, "rm", "rm", "--force", "-v", "--", name)
	return err
}

var _ container.DiskUser = (*Runtime)(nil)

// DiskHeld is on Docker alone: podman, behind krun, does not take `system df -v --format json`.
func (r *Runtime) DiskHeld(ctx context.Context) (container.DiskHeld, error) {
	return r.SystemDiskHeld(ctx)
}
