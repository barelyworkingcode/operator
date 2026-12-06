// Package engine shares the Docker-family CLI arguments and inspect representation.
package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"barelyworkingcode/operator/internal/container"
)

const (
	maxErrBytes = 1024
	waitDelay   = 5 * time.Second
)

type Engine struct {
	Bin, Prog       string
	Classify        func(stderr, msg string) error
	PassUnavailable bool
	NotInstalled    func(bin string) error
}
type Error struct {
	Op, Msg string
	Kind    error
	Prog    string
}

func (e *Error) Error() string { return fmt.Sprintf("%s %s: %s", e.Prog, e.Op, e.Msg) }
func (e *Error) Unwrap() error { return e.Kind }

func (r *Engine) Err(op, msg string, kind error) *Error {
	return &Error{Prog: r.Prog, Op: op, Msg: msg, Kind: kind}
}

func (r *Engine) Decode(op string, out []byte, into any) error {
	if err := json.Unmarshal(out, into); err != nil {
		return r.Err(op, "cannot read "+r.jsonReporter()+" JSON: "+err.Error(), nil)
	}
	return nil
}
func (r *Engine) archFormat() string {
	if r.Prog == "podman" {
		return "{{.Host.Arch}}"
	}
	return "{{.Architecture}}"
}
func (r *Engine) archReporter() string {
	if r.Prog == "podman" {
		return "podman"
	}
	return "the daemon"
}
func (r *Engine) jsonReporter() string {
	if r.Prog == "podman" {
		return "podman's"
	}
	return "the runtime's"
}
func LastLine(stderr string) string {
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

func (r *Engine) Command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	path, err := exec.LookPath(r.Bin)
	if err != nil {
		if r.NotInstalled != nil {
			return nil, r.NotInstalled(r.Bin)
		}
		return nil, container.NotInstalled(r.Bin)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	// A grandchild holding a pipe open must not keep Wait blocked after ctx ends.
	cmd.WaitDelay = waitDelay
	return cmd, nil
}

func (r *Engine) Fail(op, stderr string, err error) error {
	msg := LastLine(stderr)
	if msg == "" {
		msg = err.Error()
	}
	// Only the last line says why docker stopped; a build log above it can say "not found" about anything.
	kind := r.Classify(stderr, msg)
	if r.PassUnavailable && errors.Is(kind, container.ErrUnavailable) {
		return kind
	}
	return r.Err(op, msg, kind)
}

func (r *Engine) Run(ctx context.Context, op string, args ...string) ([]byte, error) {
	return r.RunIn(ctx, nil, op, args...)
}

func (r *Engine) RunIn(ctx context.Context, stdin []byte, op string, args ...string) ([]byte, error) {
	cmd, err := r.Command(ctx, args...)
	if err != nil {
		return nil, err
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	if err := cmd.Run(); err != nil {
		return nil, r.Fail(op, errb.String(), err)
	}
	return out.Bytes(), nil
}

func (r *Engine) Arch(ctx context.Context) (string, error) {
	out, err := r.Run(ctx, "info", "info", "--format", r.archFormat())
	if err != nil {
		return "", err
	}
	switch arch := strings.TrimSpace(string(out)); arch {
	case "aarch64", "arm64":
		return "arm64", nil
	case "x86_64", "amd64":
		return "amd64", nil
	default:
		return "", r.Err("info", r.archReporter()+" reports the architecture "+arch+", which op does not build for", nil)
	}
}

type RawContainer struct {
	Name   string `json:"Name"`
	Config struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		Running bool `json:"Running"`
		Paused  bool `json:"Paused"`
	} `json:"State"`
	HostConfig struct {
		NanoCPUs int64 `json:"NanoCpus"`
		Memory   int64 `json:"Memory"`
	} `json:"HostConfig"`
	Mounts []struct {
		Type        string `json:"Type"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
}

func (c RawContainer) ToContainer() container.Container {
	// Docker counts a paused container as running: it holds its processes and must not be reaped.
	state := "stopped"
	if c.State.Running {
		state = "running"
	}
	return container.Container{
		Name:             strings.TrimPrefix(c.Name, "/"),
		Image:            c.Config.Image,
		State:            state,
		CPUs:             int(c.HostConfig.NanoCPUs / 1e9),
		MemoryLimitBytes: c.HostConfig.Memory,
		Labels:           c.Config.Labels,
	}
}

// Podman inspect previously ignored Docker-only fields, including their JSON types.
type rawPodmanContainer struct {
	Name   string `json:"Name"`
	Config struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	State struct {
		Running bool `json:"Running"`
	} `json:"State"`
	HostConfig struct {
		NanoCPUs int64 `json:"NanoCpus"`
		Memory   int64 `json:"Memory"`
	} `json:"HostConfig"`
}

func (r *Engine) InspectRaw(ctx context.Context, op string, names []string) ([]RawContainer, error) {
	args := append([]string{"inspect", "--type", "container", "--"}, names...)
	out, err := r.Run(ctx, op, args...)
	if err != nil {
		return nil, err
	}
	var raw []RawContainer
	var decodeErr error
	if r.Prog == "podman" {
		var podman []rawPodmanContainer
		decodeErr = json.Unmarshal(out, &podman)
		for _, c := range podman {
			var item RawContainer
			item.Name, item.Config, item.HostConfig = c.Name, c.Config, c.HostConfig
			item.State.Running = c.State.Running
			raw = append(raw, item)
		}
	} else {
		decodeErr = json.Unmarshal(out, &raw)
	}
	if decodeErr != nil {
		// Keep the original inspect type name in JSON field errors after the move.
		msg := strings.ReplaceAll(decodeErr.Error(), "engine.RawContainer", "docker.rawContainer")
		msg = strings.ReplaceAll(msg, "engine.rawPodmanContainer", "krun.rawContainer")
		msg = strings.ReplaceAll(msg, "RawContainer.", "rawContainer.")
		msg = strings.ReplaceAll(msg, "rawPodmanContainer.", "rawContainer.")
		return nil, r.Err(op, "cannot read "+r.jsonReporter()+" JSON: "+msg, nil)
	}
	return raw, nil
}

func (r *Engine) List(ctx context.Context, names []string) ([]container.Container, error) {
	out, err := r.Run(ctx, "container ls", "container", "ls", "--all", "--format", "{{.Names}}")
	if err != nil {
		return nil, err
	}
	want := Set(names)
	var present []string
	for _, n := range strings.Fields(string(out)) {
		if want[n] {
			present = append(present, n)
		}
	}
	if len(present) == 0 {
		return nil, nil
	}
	raw, err := r.InspectRaw(ctx, "inspect", present)
	if err != nil {
		return nil, err
	}
	var list []container.Container
	for _, c := range raw {
		list = append(list, c.ToContainer())
	}
	return list, nil
}

func (r *Engine) Inspect(ctx context.Context, name string) (container.Container, error) {
	raw, err := r.InspectRaw(ctx, "inspect", []string{name})
	if err != nil {
		return container.Container{}, err
	}
	for _, c := range raw {
		if got := c.ToContainer(); got.Name == name {
			return got, nil
		}
	}
	return container.Container{}, r.Err("inspect", "no container "+name, container.ErrNotFound)
}

func MountArg(prog string, m container.Mount) (string, error) {
	if strings.ContainsAny(m.Source, `,"`) || strings.ContainsAny(m.Target, `,"`) {
		return "", &Error{Prog: prog, Op: "create", Msg: fmt.Sprintf("the mount %s:%s holds a comma or a quote, which op does not pass to %s", m.Source, m.Target, prog)}
	}
	kind := "bind"
	if m.Volume {
		kind = "volume"
	}
	opt := "type=" + kind + ",source=" + m.Source + ",target=" + m.Target
	if m.ReadOnly {
		opt += ",readonly"
	}
	return opt, nil
}

func volumeMountArg(prog string, m container.Mount) (string, error) {
	if strings.Contains(m.Source, ":") || strings.Contains(m.Target, ":") {
		return "", &Error{Prog: prog, Op: "create", Msg: fmt.Sprintf("the mount %s:%s holds a colon, which op does not pass to %s", m.Source, m.Target, prog)}
	}
	arg := m.Source + ":" + m.Target
	if m.ReadOnly {
		arg += ":ro"
	}
	return arg, nil
}

// AppendLabels appends sorted --label key=value flags for labels to args.
func AppendLabels(args []string, labels map[string]string) []string {
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		args = append(args, "--label", k+"="+labels[k])
	}
	return args
}

// CreateOptions configures runtime-specific flags for CreateArgs.
type CreateOptions struct {
	Prefix        []string // leading runtime flags before "create"
	PullNever     bool     // --pull never (docker, krun)
	Extra         []string // after --pull never, before hardening flags
	SkipLimits    bool     // omit --security-opt no-new-privileges and --pids-limit
	PublishFlag   string   // "-p" or "--publish"
	PostHardening []string // after hardening flags, before mounts
	VolumeFlag    bool     // true: --volume src:dst[:ro]; false: --mount type=...
}

// CreateArgs builds the container creation argv in a fixed order.
func (r *Engine) CreateArgs(spec container.CreateSpec, opts CreateOptions) ([]string, error) {
	if spec.Net == container.NetLoopbackPort && (spec.NetPort < 1 || spec.NetPort > 65535) {
		return nil, r.Err("create", fmt.Sprintf("net loopback-port needs a port from 1 to 65535, not %d", spec.NetPort), nil)
	}
	args := append([]string(nil), opts.Prefix...)
	args = append(args, "create", "--name", spec.Name)
	if spec.Init {
		args = append(args, "--init")
	}
	if spec.CPUs > 0 {
		args = append(args, "--cpus", fmt.Sprint(spec.CPUs))
	}
	if spec.Memory != "" {
		args = append(args, "--memory", spec.Memory)
	}
	if opts.PullNever {
		args = append(args, "--pull", "never")
	}
	args = append(args, opts.Extra...)
	args = AppendLabels(args, spec.Labels)
	if spec.AutoRemove {
		args = append(args, "--rm")
	}
	if spec.CapDropAll {
		args = append(args, "--cap-drop", "ALL")
	}
	if !opts.SkipLimits && spec.NoNewPrivs {
		args = append(args, "--security-opt", "no-new-privileges")
	}
	if !opts.SkipLimits && spec.PidsLimit > 0 {
		args = append(args, "--pids-limit", fmt.Sprint(spec.PidsLimit))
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
		args = append(args, opts.PublishFlag, fmt.Sprintf("127.0.0.1:%d:%d", spec.NetPort, spec.NetPort))
	}
	args = append(args, opts.PostHardening...)
	for _, m := range spec.Mounts {
		if opts.VolumeFlag {
			v, err := volumeMountArg(r.Prog, m)
			if err != nil {
				return nil, err
			}
			args = append(args, "--volume", v)
		} else {
			opt, err := MountArg(r.Prog, m)
			if err != nil {
				return nil, err
			}
			args = append(args, "--mount", opt)
		}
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

const (
	WorkDir  = "/work"
	workUser = "dev"
)

func (r *Engine) Stop(ctx context.Context, name string) error {
	_, err := r.Run(ctx, "stop", "stop", "--", name)
	return err
}

// OwnWork hands /work to dev when a volume is mounted there.
func (r *Engine) OwnWork(ctx context.Context, name string) error {
	var errb bytes.Buffer
	code, err := r.Exec(ctx, name, container.ExecSpec{
		Args: []string{"chown", workUser + ":" + workUser, WorkDir},
		User: "root", Stdout: &errb, Stderr: &errb,
	})
	if err != nil {
		return err
	}
	if code != 0 {
		return r.Err("start", fmt.Sprintf("cannot give %s to %s in %s (exit %d): %s", WorkDir, workUser, name, code, LastLine(errb.String())), nil)
	}
	return nil
}

func (r *Engine) Exec(ctx context.Context, name string, spec container.ExecSpec) (int, error) {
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
	return 0, r.Fail("exec", errb.String(), err)
}

// Build leaves --progress at its default: with output that is not a terminal, BuildKit prints plain
// text, and a docker CLI without buildx does not know the flag.
func (r *Engine) Build(ctx context.Context, spec container.BuildSpec) error {
	args := []string{"build", "--file", spec.File, "--tag", spec.Tag}
	if spec.NoCache {
		args = append(args, "--no-cache")
	}
	args = append(AppendLabels(args, spec.Labels), spec.ContextDir)
	cmd, err := r.Command(ctx, args...)
	if err != nil {
		return err
	}
	var errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = spec.Output, &errb
	if spec.Output != nil {
		cmd.Stderr = tee{spec.Output, &errb}
	}
	if err := cmd.Run(); err != nil {
		return r.Fail("build", errb.String(), err)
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

func (r *Engine) ImageExists(ctx context.Context, ref string) (bool, error) {
	_, err := r.Run(ctx, "image inspect", "image", "inspect", "--", ref)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, container.ErrNotFound):
		return false, nil
	}
	return false, err
}

func (r *Engine) ImageLabels(ctx context.Context, ref string) (map[string]string, error) {
	out, err := r.Run(ctx, "image inspect", "image", "inspect", "--format", "{{json .Config.Labels}}", "--", ref)
	if err != nil {
		return nil, err
	}
	var labels map[string]string
	if err := r.Decode("image inspect", out, &labels); err != nil {
		return nil, err
	}
	return labels, nil
}

func (r *Engine) ImageRefs(ctx context.Context) ([]string, error) {
	out, err := r.Run(ctx, "image ls", "image", "ls", "--format", "{{.Repository}}:{{.Tag}}")
	if err != nil {
		return nil, err
	}
	refs := []string{}
	for _, line := range strings.Split(string(out), "\n") {
		if ref := strings.TrimSpace(line); ref != "" && !strings.Contains(ref, "<none>") {
			if r.Prog == "podman" {
				ref = strings.TrimPrefix(ref, "localhost/")
			}
			refs = append(refs, ref)
		}
	}
	return refs, nil
}

func (r *Engine) RemoveImage(ctx context.Context, ref string) error {
	_, err := r.Run(ctx, "image rm", "image", "rm", "--", ref)
	return err
}

func (r *Engine) Volume(ctx context.Context, name string) (container.VolumeState, error) {
	out, err := r.Run(ctx, "volume inspect", "volume", "inspect", "--format", "{{json .Labels}}", "--", name)
	if errors.Is(err, container.ErrNotFound) {
		return container.VolumeAbsent, nil
	}
	if err != nil {
		return container.VolumeAbsent, err
	}
	var labels map[string]string
	if err := r.Decode("volume inspect", bytes.TrimSpace(out), &labels); err != nil {
		return container.VolumeAbsent, err
	}
	if labels[container.VolumeLabelKey] == container.VolumeLabelValue {
		return container.VolumeOurs, nil
	}
	return container.VolumeForeign, nil
}

func (r *Engine) CreateVolume(ctx context.Context, name string, labels map[string]string) error {
	_, err := r.Run(ctx, "volume create", VolumeCreateArgs(name, labels)...)
	return err
}

func (r *Engine) RemoveVolume(ctx context.Context, name string) error {
	_, err := r.Run(ctx, "volume rm", "volume", "rm", "--", name)
	return err
}

func Set(names []string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// VolumeCreateArgs words volume create for name with the op marker and labels.
func VolumeCreateArgs(name string, labels map[string]string) []string {
	args := AppendLabels([]string{"volume", "create", "--label", container.VolumeLabelKey + "=" + container.VolumeLabelValue}, labels)
	return append(args, "--", name)
}
