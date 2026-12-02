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
	"sort"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/container"
)

const (
	maxErrBytes = 1024
	waitDelay   = 5 * time.Second
)

type Engine struct {
	Bin, Prog string
	Classify  func(string) error
}
type Error struct {
	Op, Msg string
	kind    error
	prog    string
}

func (e *Error) Error() string { return fmt.Sprintf("%s %s: %s", e.prog, e.Op, e.Msg) }
func (e *Error) Unwrap() error { return e.kind }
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
		return nil, container.NotInstalled(r.Bin)
	}
	cmd := exec.CommandContext(ctx, path, args...)
	// A grandchild holding a pipe open must not keep Wait blocked after ctx ends.
	cmd.WaitDelay = waitDelay
	return cmd, nil
}

func (r *Engine) fail(op, stderr string, err error) error {
	msg := LastLine(stderr)
	if msg == "" {
		msg = err.Error()
	}
	// Only the last line says why docker stopped; a build log above it can say "not found" about anything.
	return &Error{prog: r.Prog, Op: op, Msg: msg, kind: r.Classify(msg)}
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
		return nil, r.fail(op, errb.String(), err)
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
		return "", &Error{prog: r.Prog, Op: "info", Msg: r.archReporter() + " reports the architecture " + arch + ", which op does not build for"}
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
		return nil, &Error{prog: r.Prog, Op: op, Msg: "cannot read " + r.jsonReporter() + " JSON: " + msg}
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
	return container.Container{}, &Error{prog: r.Prog, Op: "inspect", Msg: "no container " + name, kind: container.ErrNotFound}
}

func MountArg(prog string, m container.Mount) (string, error) {
	if strings.ContainsAny(m.Source, `,"`) || strings.ContainsAny(m.Target, `,"`) {
		return "", &Error{prog: prog, Op: "create", Msg: fmt.Sprintf("the mount %s:%s holds a comma or a quote, which op does not pass to %s", m.Source, m.Target, prog)}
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

// HardeningArgs words the flags of the spec's labels and limits, in a fixed order, only for what is set.
// A label value is a name the caller chose, never a secret.
func HardeningArgs(spec container.CreateSpec) []string {
	var args []string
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
	if spec.NoNewPrivs {
		args = append(args, "--security-opt", "no-new-privileges")
	}
	if spec.PidsLimit > 0 {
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
		args = append(args, "-p", fmt.Sprintf("127.0.0.1:%d:%d", spec.NetPort, spec.NetPort))
	}
	return args
}

// Build leaves --progress at its default: with output that is not a terminal, BuildKit prints plain
// text, and a docker CLI without buildx does not know the flag.
func (r *Engine) Build(ctx context.Context, spec container.BuildSpec) error {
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
		return r.fail("build", errb.String(), err)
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
	if err := json.Unmarshal(out, &labels); err != nil {
		return nil, &Error{prog: r.Prog, Op: "image inspect", Msg: "cannot read " + r.jsonReporter() + " JSON: " + err.Error()}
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
	if err := json.Unmarshal(bytes.TrimSpace(out), &labels); err != nil {
		return container.VolumeAbsent, &Error{prog: r.Prog, Op: "volume inspect", Msg: "cannot read " + r.jsonReporter() + " JSON: " + err.Error()}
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
	args := []string{"volume", "create", "--label", container.VolumeLabelKey + "=" + container.VolumeLabelValue}
	for _, k := range slices.Sorted(maps.Keys(labels)) {
		args = append(args, "--label", k+"="+labels[k])
	}
	return append(args, "--", name)
}
