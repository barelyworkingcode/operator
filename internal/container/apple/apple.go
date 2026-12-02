// Package apple drives Apple's `container` CLI. Each container is its own micro VM, so it shares
// no kernel with the Mac. The adapter reads --format json and never starts Apple's services.
package apple

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/container/engine"
)

const (
	maxErrBytes  = 1024
	waitDelay    = 5 * time.Second
	startTimeout = 30 * time.Second
	startPoll    = 100 * time.Millisecond
	bin          = "container"
)

type Runtime struct{ bin string }

func New() *Runtime { return &Runtime{bin: bin} }

func (r *Runtime) Name() string { return container.Apple }

// Capabilities: Apple has no pids limit and no no-new-privileges, and a bind keeps no guest
// ownership (every host file shows as root, every guest user can write a :rw bind).
func (r *Runtime) Capabilities() container.Capabilities {
	return container.Capabilities{
		Isolation: container.IsolationVM, Exec: true, UserFromImage: true,
		MemoryCap: true, PidsLimit: false, NoNewPrivs: false, BindOwnership: false, Storage: container.StorageFolder,
	}
}

// Arch is op's own: Apple's runtime runs on the machine op runs on.
func (r *Runtime) Arch(context.Context) (string, error) { return runtime.GOARCH, nil }

func (r *Runtime) Advice(a container.Advice, arg string) string {
	switch a {
	case container.AdviceInstall:
		return "install Apple's container from https://github.com/apple/container/releases, then run the command again"
	case container.AdviceRemoveContainer:
		return "container delete --force " + arg
	case container.AdviceRemoveVolume:
		return "container volume rm " + arg
	case container.AdviceListImages:
		return "container image list"
	}
	return "run: container system start"
}

type Error struct {
	Op   string
	Msg  string
	kind error
}

func (e *Error) Error() string { return fmt.Sprintf("container %s: %s", e.Op, e.Msg) }
func (e *Error) Unwrap() error { return e.kind }

// unavailable is the error of Check: it matches ErrUnavailable and words itself for Apple.
type unavailable struct{ why string }

func (e unavailable) Error() string {
	if e.why == "" {
		return "Apple container is not running"
	}
	return "Apple container is not running: " + e.why
}
func (e unavailable) Is(target error) bool { return target == container.ErrUnavailable }

type notInstalled struct{}

func (notInstalled) Error() string {
	return "Apple container is not running: the " + bin + " binary is not on PATH"
}
func (notInstalled) Is(target error) bool {
	return target == container.ErrNotInstalled || target == container.ErrUnavailable
}

func lastLine(stderr string) string {
	lines := strings.FieldsFunc(stderr, func(r rune) bool { return r == '\n' || r == '\r' })
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			if len(l) > maxErrBytes {
				l = strings.ToValidUTF8(l[:maxErrBytes], "")
			}
			return l
		}
	}
	return ""
}

// classify reads all of stderr for "unavailable" (the XPC line and the start hint are on separate
// lines) and only the last line for "not found", so a build log cannot say it about anything.
func classify(stderr, msg string) error {
	low := strings.ToLower(stderr)
	if strings.Contains(low, "xpc connection error") || strings.Contains(low, "container system start") {
		return unavailable{}
	}
	m := strings.ToLower(msg)
	if strings.Contains(m, "not found") || strings.Contains(m, "notfound") || strings.Contains(m, "no such") {
		return container.ErrNotFound
	}
	return nil
}

func (r *Runtime) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	path, err := exec.LookPath(r.bin)
	if err != nil {
		return nil, notInstalled{}
	}
	cmd := exec.CommandContext(ctx, path, args...)
	// A grandchild holding a pipe open must not keep Wait blocked after ctx ends.
	cmd.WaitDelay = waitDelay
	return cmd, nil
}

func fail(op, stderr string, err error) error {
	msg := lastLine(stderr)
	if msg == "" {
		msg = err.Error()
	}
	kind := classify(stderr, msg)
	if errors.Is(kind, container.ErrUnavailable) {
		return kind
	}
	return &Error{Op: op, Msg: msg, kind: kind}
}

func (r *Runtime) run(ctx context.Context, op string, args ...string) ([]byte, error) {
	cmd, err := r.command(ctx, args...)
	if err != nil {
		return nil, err
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fail(op, errb.String(), err)
	}
	return out.Bytes(), nil
}

// Check never starts Apple's services: that changes the machine, so a person does it.
func (r *Runtime) Check(ctx context.Context) error {
	_, err := r.run(ctx, "list", "list", "--all", "--quiet")
	if err == nil || errors.Is(err, container.ErrUnavailable) {
		return err
	}
	return unavailable{why: err.Error()}
}

type rawMount struct {
	Destination string         `json:"destination"`
	Type        map[string]any `json:"type"`
}

type rawContainer struct {
	ID     string `json:"id"`
	Status struct {
		State string `json:"state"`
	} `json:"status"`
	Configuration struct {
		Labels map[string]string `json:"labels"`
		Image  struct {
			Reference string `json:"reference"`
		} `json:"image"`
		Resources struct {
			CPUs          int   `json:"cpus"`
			MemoryInBytes int64 `json:"memoryInBytes"`
		} `json:"resources"`
		Mounts []rawMount `json:"mounts"`
	} `json:"configuration"`
}

func (c rawContainer) toContainer() container.Container {
	// Only the real stopped state is stopped: a container that is stopping, starting or in a state
	// op does not know holds its processes, and the reaper destroys a stopped project container.
	state := "running"
	if c.Status.State == "stopped" {
		state = "stopped"
	}
	return container.Container{
		Name:             c.ID,
		Image:            c.Configuration.Image.Reference,
		State:            state,
		CPUs:             c.Configuration.Resources.CPUs,
		MemoryLimitBytes: c.Configuration.Resources.MemoryInBytes,
		Labels:           c.Configuration.Labels,
	}
}

func decodeContainers(op string, out []byte) ([]rawContainer, error) {
	var raw []rawContainer
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, &Error{Op: op, Msg: "cannot read the runtime's JSON: " + err.Error()}
	}
	return raw, nil
}

func (r *Runtime) List(ctx context.Context, names []string) ([]container.Container, error) {
	out, err := r.run(ctx, "list", "list", "--all", "--format", "json")
	if err != nil {
		return nil, err
	}
	raw, err := decodeContainers("list", out)
	if err != nil {
		return nil, err
	}
	want := set(names)
	var list []container.Container
	for _, c := range raw {
		if want[c.ID] {
			list = append(list, c.toContainer())
		}
	}
	return list, nil
}

func (r *Runtime) inspectRaw(ctx context.Context, name string) (rawContainer, error) {
	out, err := r.run(ctx, "inspect", "inspect", "--", name)
	if err != nil {
		return rawContainer{}, err
	}
	raw, err := decodeContainers("inspect", out)
	if err != nil {
		return rawContainer{}, err
	}
	for _, c := range raw {
		if c.ID == name {
			return c, nil
		}
	}
	return rawContainer{}, &Error{Op: "inspect", Msg: "no container " + name, kind: container.ErrNotFound}
}

func (r *Runtime) Inspect(ctx context.Context, name string) (container.Container, error) {
	c, err := r.inspectRaw(ctx, name)
	if err != nil {
		return container.Container{}, err
	}
	return c.toContainer(), nil
}

func (r *Runtime) Usage(ctx context.Context, names []string) ([]container.Usage, error) {
	if len(names) == 0 {
		return nil, nil
	}
	args := append([]string{"stats", "--no-stream", "--format", "json"}, names...)
	out, err := r.run(ctx, "stats", args...)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID               string `json:"id"`
		CPUUsageUsec     int64  `json:"cpuUsageUsec"`
		MemoryUsageBytes int64  `json:"memoryUsageBytes"`
		MemoryLimitBytes int64  `json:"memoryLimitBytes"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, &Error{Op: "stats", Msg: "cannot read the runtime's JSON: " + err.Error()}
	}
	want := set(names)
	var list []container.Usage
	for _, u := range raw {
		if want[u.ID] {
			list = append(list, container.Usage{
				Name:             u.ID,
				CPUUsedSeconds:   float64(u.CPUUsageUsec) / 1e6,
				MemoryUsedBytes:  u.MemoryUsageBytes,
				MemoryLimitBytes: u.MemoryLimitBytes,
			})
		}
	}
	return list, nil
}

func mountArg(m container.Mount) (string, error) {
	if strings.Contains(m.Source, ":") || strings.Contains(m.Target, ":") {
		return "", &Error{Op: "create", Msg: fmt.Sprintf("the mount %s:%s holds a colon, which op does not pass to container", m.Source, m.Target)}
	}
	arg := m.Source + ":" + m.Target
	if m.ReadOnly {
		arg += ":ro"
	}
	return arg, nil
}

// createArgs words the flags of the spec in a fixed order, only for what is set. PidsLimit and
// NoNewPrivs have no Apple flag: Capabilities says so and the host lists them as not applied.
func createArgs(spec container.CreateSpec) ([]string, error) {
	if spec.Net == container.NetLoopbackPort && (spec.NetPort < 1 || spec.NetPort > 65535) {
		return nil, &Error{Op: "create", Msg: fmt.Sprintf("net loopback-port needs a port from 1 to 65535, not %d", spec.NetPort)}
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
	keys := make([]string, 0, len(spec.Labels))
	for k := range spec.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--label", k+"="+spec.Labels[k])
	}
	if spec.AutoRemove {
		args = append(args, "--rm")
	}
	if spec.CapDropAll {
		args = append(args, "--cap-drop", "ALL")
	}
	if spec.TZ != "" {
		args = append(args, "--env", "TZ="+spec.TZ)
	}
	if spec.HostKeySum != "" {
		args = append(args, "--env", "OP_HOST_KEY_SHA256="+spec.HostKeySum)
	}
	switch spec.Net {
	case container.NetNone:
		args = append(args, "--network", "none")
	case container.NetLoopbackPort:
		args = append(args, "--publish", fmt.Sprintf("127.0.0.1:%d:%d", spec.NetPort, spec.NetPort))
	}
	for _, m := range spec.Mounts {
		v, err := mountArg(m)
		if err != nil {
			return nil, err
		}
		args = append(args, "--volume", v)
	}
	args = append(args, spec.Image)
	switch {
	case len(spec.Cmd) > 0:
		args = append(args, spec.Cmd...)
	case !spec.Init:
		args = append(args, "tail", "-f", "/dev/null")
	}
	return args, nil
}

// Create checks the image first: Apple has no --pull never, and a missing image would be fetched.
func (r *Runtime) Create(ctx context.Context, spec container.CreateSpec) error {
	args, err := createArgs(spec)
	if err != nil {
		return err
	}
	if ok, err := r.ImageExists(ctx, spec.Image); err != nil {
		return err
	} else if !ok {
		return container.ImageMissing(spec.Image)
	}
	_, err = r.run(ctx, "create", args...)
	return err
}

const (
	workDir  = "/work"
	workUser = "dev"
)

// Start returns once inspect reports the container running: `container start` may return earlier
// and the runtime has no event hook, so the wait polls. A volume mounted at /work has a root-owned
// top folder, so Start hands it to dev, as the Docker adapter does.
func (r *Runtime) Start(ctx context.Context, name string) error {
	if _, err := r.run(ctx, "start", "start", "--", name); err != nil {
		return err
	}
	pctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	for {
		c, err := r.inspectRaw(pctx, name)
		if err != nil {
			if pctx.Err() != nil && ctx.Err() == nil {
				break
			}
			return err
		}
		if c.Status.State == "running" {
			for _, m := range c.Configuration.Mounts {
				if _, isVol := m.Type["volume"]; isVol && m.Destination == workDir {
					return r.ownWork(ctx, name)
				}
			}
			return nil
		}
		select {
		case <-pctx.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return &Error{Op: "start", Msg: "container " + name + " is not running after start"}
		case <-time.After(startPoll):
		}
	}
	return &Error{Op: "start", Msg: "container " + name + " is not running after start"}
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
		return &Error{Op: "start", Msg: fmt.Sprintf("cannot give %s to %s in %s (exit %d): %s", workDir, workUser, name, code, lastLine(errb.String()))}
	}
	return nil
}

func (r *Runtime) Stop(ctx context.Context, name string) error {
	_, err := r.run(ctx, "stop", "stop", "--", name)
	return err
}

// Destroy deletes the container. A name that is already gone is ErrNotFound, as `delete` says.
func (r *Runtime) Destroy(ctx context.Context, name string) error {
	_, err := r.run(ctx, "delete", "delete", "--force", "--", name)
	return err
}

func (r *Runtime) Open(ctx context.Context, name string, spec container.OpenSpec) (container.Channel, error) {
	return container.OpenWithExec(ctx, r, name, spec)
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
		// A bare key makes the runtime inherit the value from this process's
		// environment; a NAME=value here would put the value in argv.
		if n == "" || strings.Contains(n, "=") {
			return 0, errors.New("exec: an environment entry must be a bare variable name")
		}
		args = append(args, "--env", n)
	}
	args = append(append(args, name), spec.Args...)
	cmd, err := r.command(ctx, args...)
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
	return 0, fail("exec", errb.String(), err)
}

func (r *Runtime) Build(ctx context.Context, spec container.BuildSpec) error {
	args := []string{"build", "--file", spec.File, "--tag", spec.Tag}
	if spec.NoCache {
		args = append(args, "--no-cache")
	}
	keys := make([]string, 0, len(spec.Labels))
	for key := range spec.Labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		args = append(args, "--label", key+"="+spec.Labels[key])
	}
	args = append(args, spec.ContextDir)
	cmd, err := r.command(ctx, args...)
	if err != nil {
		return err
	}
	var errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = spec.Output, &errb
	if spec.Output != nil {
		cmd.Stderr = tee{spec.Output, &errb}
	}
	if err := cmd.Run(); err != nil {
		return fail("build", errb.String(), err)
	}
	return nil
}

type tee struct {
	out interface{ Write([]byte) (int, error) }
	buf *bytes.Buffer
}

func (t tee) Write(p []byte) (int, error) {
	t.buf.Write(p)
	return t.out.Write(p)
}

func (r *Runtime) ImageExists(ctx context.Context, ref string) (bool, error) {
	_, err := r.run(ctx, "image inspect", "image", "inspect", "--", ref)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, container.ErrNotFound):
		return false, nil
	}
	return false, err
}

func (r *Runtime) ImageLabels(ctx context.Context, ref string) (map[string]string, error) {
	out, err := r.run(ctx, "image inspect", "image", "inspect", "--", ref)
	if err != nil {
		return nil, err
	}
	var images []struct {
		Variants []struct {
			Platform struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
			} `json:"platform"`
			Config struct {
				Config struct {
					Labels map[string]string `json:"Labels"`
				} `json:"config"`
			} `json:"config"`
		} `json:"variants"`
	}
	if err := json.Unmarshal(out, &images); err != nil {
		return nil, &Error{Op: "image inspect", Msg: "cannot read image JSON: " + err.Error()}
	}
	for _, image := range images {
		for _, variant := range image.Variants {
			if variant.Platform.OS == "linux" && variant.Platform.Architecture == runtime.GOARCH {
				return variant.Config.Config.Labels, nil
			}
		}
	}
	return nil, &Error{Op: "image inspect", Msg: "no image " + ref + " for linux/" + runtime.GOARCH, kind: container.ErrNotFound}
}

func (r *Runtime) ImageRefs(ctx context.Context) ([]string, error) {
	out, err := r.run(ctx, "image list", "image", "list", "--quiet")
	if err != nil {
		return nil, err
	}
	refs := []string{}
	for _, line := range strings.Split(string(out), "\n") {
		if ref := strings.TrimSpace(line); ref != "" {
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

func (r *Runtime) RemoveImage(ctx context.Context, ref string) error {
	_, err := r.run(ctx, "image delete", "image", "delete", "--", ref)
	return err
}

func (r *Runtime) Volume(ctx context.Context, name string) (container.VolumeState, error) {
	out, err := r.run(ctx, "volume ls", "volume", "ls", "--format", "json")
	if err != nil {
		return container.VolumeAbsent, err
	}
	var raw []struct {
		ID            string `json:"id"`
		Configuration struct {
			Labels map[string]string `json:"labels"`
		} `json:"configuration"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return container.VolumeAbsent, &Error{Op: "volume ls", Msg: "cannot read the runtime's JSON: " + err.Error()}
	}
	for _, v := range raw {
		if v.ID != name {
			continue
		}
		if v.Configuration.Labels[container.VolumeLabelKey] == container.VolumeLabelValue {
			return container.VolumeOurs, nil
		}
		return container.VolumeForeign, nil
	}
	return container.VolumeAbsent, nil
}

func (r *Runtime) CreateVolume(ctx context.Context, name string, labels map[string]string) error {
	_, err := r.run(ctx, "volume create", engine.VolumeCreateArgs(name, labels)...)
	return err
}

func (r *Runtime) RemoveVolume(ctx context.Context, name string) error {
	_, err := r.run(ctx, "volume rm", "volume", "rm", "--", name)
	return err
}

func set(names []string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}
