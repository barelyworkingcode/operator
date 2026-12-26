// Package execdriver delegates container/VM lifecycle to an external executable
// driver script speaking the JSON/stdio contract (info, up, stop, destroy,
// status, list, pipe, and the optional volume, volume-create, volume-rm).
package execdriver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/driver"
	"barelyworkingcode/operator/internal/protocol"
)

const (
	apiVersion = 1

	timeoutFast   = 30 * time.Second
	timeoutStop   = 2 * time.Minute
	timeoutUp     = 10 * time.Minute
	timeoutBuild  = 20 * time.Minute
	exitNotFound  = 4
	stderrMaxKeep = 4096
)

// Runtime implements container.Runtime and container.Inventory via an external driver script.
type Runtime struct {
	driverName string
	stateDir   string

	mu    sync.Mutex
	iso   container.Isolation
	arch  string
	build bool
}

// New returns a container.Runtime backed by the external driver named name (with or without "driver:" prefix).
func New(name, stateDir string) container.Runtime {
	return &Runtime{
		driverName: strings.TrimPrefix(name, driver.Prefix),
		stateDir:   stateDir,
	}
}

func (r *Runtime) Name() string { return driver.Prefix + r.driverName }

func (r *Runtime) Capabilities() container.Capabilities {
	r.mu.Lock()
	iso := r.iso
	r.mu.Unlock()
	if iso == "" {
		iso = container.IsolationSharedKernel
	}
	return container.Capabilities{
		Isolation:          iso,
		Exec:               false,
		MemoryCap:          true,
		Storage:            container.StorageNone,
		DriverManagedImage: true,
	}
}

func (r *Runtime) Advice(a container.Advice, arg string) string {
	switch a {
	case container.AdviceInstall:
		return fmt.Sprintf("place an executable driver script at %s", filepath.Join(driver.Dir(r.stateDir), r.driverName))
	case container.AdviceStart:
		return fmt.Sprintf("check driver %s (%s info)", r.driverName, r.driverName)
	case container.AdviceRemoveContainer:
		return "op container rm " + arg + " --destroy --yes"
	default:
		return ""
	}
}

type infoReq struct {
	APIVersion int `json:"api_version"`
}

type infoResp struct {
	APIVersion int    `json:"api_version"`
	Isolation  string `json:"isolation"`
	Arch       string `json:"arch"`
	Build      bool   `json:"build,omitempty"`
}

func (r *Runtime) fetchInfo(ctx context.Context) (infoResp, error) {
	var resp infoResp
	err := r.invoke(ctx, timeoutFast, "info", infoReq{APIVersion: apiVersion}, &resp)
	if err != nil {
		if errors.Is(err, container.ErrUnavailable) {
			return infoResp{}, err
		}
		return infoResp{}, container.Unavailable(err.Error())
	}
	if resp.APIVersion != apiVersion {
		return infoResp{}, container.Unavailable(fmt.Sprintf("driver %s: unsupported api_version %d", r.driverName, resp.APIVersion))
	}
	iso := container.Isolation(resp.Isolation)
	if iso != container.IsolationVM && iso != container.IsolationSharedKernel {
		return infoResp{}, container.Unavailable(fmt.Sprintf("driver %s: unknown isolation %q", r.driverName, resp.Isolation))
	}
	arch := resp.Arch
	if arch == "" {
		arch = runtime.GOARCH
	}
	r.mu.Lock()
	r.iso = iso
	r.arch = arch
	r.build = resp.Build
	r.mu.Unlock()
	resp.Arch = arch
	return resp, nil
}

func (r *Runtime) Check(ctx context.Context) error {
	_, err := r.fetchInfo(ctx)
	return err
}

func (r *Runtime) Arch(ctx context.Context) (string, error) {
	r.mu.Lock()
	arch := r.arch
	r.mu.Unlock()
	if arch != "" {
		return arch, nil
	}
	resp, err := r.fetchInfo(ctx)
	if err != nil {
		return "", err
	}
	return resp.Arch, nil
}

type nameReq struct {
	APIVersion int    `json:"api_version"`
	Name       string `json:"name"`
}

type resumeReq struct {
	APIVersion int    `json:"api_version"`
	Name       string `json:"name"`
	Resume     bool   `json:"resume"`
}

type mountReq struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"readonly"`
	Volume   bool   `json:"volume"`
}

type upReq struct {
	APIVersion    int               `json:"api_version"`
	Name          string            `json:"name"`
	Image         string            `json:"image,omitempty"`
	Template      string            `json:"template,omitempty"`
	CPUs          int               `json:"cpus,omitempty"`
	Memory        string            `json:"memory,omitempty"`
	Mounts        []mountReq        `json:"mounts,omitempty"`
	Labels        map[string]string `json:"labels,omitempty"`
	HostKeySHA256 string            `json:"host_key_sha256,omitempty"`
	TZ            string            `json:"tz,omitempty"`
	Net           string            `json:"net,omitempty"`
}

type upResp struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

type statusResp struct {
	Name        string            `json:"name"`
	State       string            `json:"state"`
	Image       string            `json:"image"`
	CPUs        int               `json:"cpus"`
	MemoryBytes int64             `json:"memory_bytes"`
	Labels      map[string]string `json:"labels"`
}

type listReq struct {
	APIVersion int    `json:"api_version"`
	Label      string `json:"label"`
}

type listItem struct {
	Name       string            `json:"name"`
	State      string            `json:"state"`
	Image      string            `json:"image"`
	Labels     map[string]string `json:"labels"`
	FinishedAt string            `json:"finished_at"`
}

func (r *Runtime) Create(ctx context.Context, spec container.CreateSpec) error {
	mounts := make([]mountReq, 0, len(spec.Mounts))
	for _, m := range spec.Mounts {
		mounts = append(mounts, mountReq{
			Source:   m.Source,
			Target:   m.Target,
			ReadOnly: m.ReadOnly,
			Volume:   m.Volume,
		})
	}
	req := upReq{
		APIVersion:    apiVersion,
		Name:          spec.Name,
		Image:         r.Name(),
		Template:      spec.Labels[container.TemplateLabel],
		CPUs:          spec.CPUs,
		Memory:        spec.Memory,
		Mounts:        mounts,
		Labels:        spec.Labels,
		HostKeySHA256: spec.HostKeySum,
		TZ:            spec.TZ,
		Net:           string(spec.Net),
	}
	var resp upResp
	return r.invoke(ctx, timeoutUp, "up", req, &resp)
}

func (r *Runtime) Start(ctx context.Context, name string) error {
	var resp upResp
	return r.invoke(ctx, timeoutUp, "up", resumeReq{APIVersion: apiVersion, Name: name, Resume: true}, &resp)
}

func (r *Runtime) Stop(ctx context.Context, name string) error {
	return r.invoke(ctx, timeoutStop, "stop", nameReq{APIVersion: apiVersion, Name: name}, nil)
}

func (r *Runtime) Destroy(ctx context.Context, name string) error {
	return r.invoke(ctx, timeoutStop, "destroy", nameReq{APIVersion: apiVersion, Name: name}, nil)
}

func (r *Runtime) Inspect(ctx context.Context, name string) (container.Container, error) {
	var resp statusResp
	if err := r.invoke(ctx, timeoutFast, "status", nameReq{APIVersion: apiVersion, Name: name}, &resp); err != nil {
		return container.Container{}, err
	}
	n := resp.Name
	if n == "" {
		n = name
	}
	state := "stopped"
	if resp.State == "running" {
		state = "running"
	}
	return container.Container{
		Name:             n,
		Image:            resp.Image,
		State:            state,
		CPUs:             resp.CPUs,
		MemoryLimitBytes: resp.MemoryBytes,
		Labels:           resp.Labels,
	}, nil
}

func (r *Runtime) List(ctx context.Context, names []string) ([]container.Container, error) {
	if len(names) == 0 {
		return nil, nil
	}
	var items []listItem
	if err := r.invoke(ctx, timeoutFast, "list", listReq{APIVersion: apiVersion, Label: ""}, &items); err != nil {
		return nil, err
	}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[n] = true
	}
	out := make([]container.Container, 0, len(names))
	for _, it := range items {
		if !want[it.Name] {
			continue
		}
		state := "stopped"
		if it.State == "running" {
			state = "running"
		}
		out = append(out, container.Container{
			Name:   it.Name,
			Image:  it.Image,
			State:  state,
			Labels: it.Labels,
		})
	}
	return out, nil
}

func (r *Runtime) Usage(context.Context, []string) ([]container.Usage, error) { return nil, nil }

func (r *Runtime) Exec(context.Context, string, container.ExecSpec) (int, error) {
	return 0, fmt.Errorf("driver %s does not support arbitrary exec", r.driverName)
}

// Open invokes "<script> pipe <name> [--attach]" as a raw bidirectional byte stream.
func (r *Runtime) Open(ctx context.Context, name string, spec container.OpenSpec) (container.Channel, error) {
	scriptPath, err := r.resolveScript()
	if err != nil {
		return nil, err
	}
	args := []string{"pipe", name}
	if slices.ContainsFunc(spec.Args, func(a string) bool { return strings.Contains(a, "--attach") }) {
		args = append(args, "--attach")
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("open %s stdin: %w", name, err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, fmt.Errorf("open %s stdout: %w", name, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	ch := &pipeChannel{stdin: inW, stdout: outR, cancel: cancel, done: make(chan struct{})}
	cmd := exec.CommandContext(ctx, scriptPath, args...)
	cmd.Stdin = inR
	cmd.Stdout = outW
	cmd.Stderr = &ch.stderr
	if err := cmd.Start(); err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		cancel()
		return nil, fmt.Errorf("driver %s pipe %s: %w", r.driverName, name, err)
	}
	// Close the child ends in the parent so EOF propagates cleanly.
	inR.Close()
	outW.Close()
	go func() {
		err := cmd.Wait()
		if xe, ok := errors.AsType[*exec.ExitError](err); ok {
			ch.code = xe.ExitCode()
		} else {
			ch.err = err
		}
		close(ch.done)
	}()
	return ch, nil
}

func (r *Runtime) SupportsBuild() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.build
}

type buildBaseReq struct {
	Linux string `json:"linux,omitempty"`
	MacOS string `json:"macos,omitempty"`
}

type buildSetupReq struct {
	Linux []string `json:"linux,omitempty"`
	MacOS []string `json:"macos,omitempty"`
}

type buildSpecReq struct {
	Name  string            `json:"name"`
	Base  buildBaseReq      `json:"base"`
	Tools map[string]string `json:"tools,omitempty"`
	Setup buildSetupReq     `json:"setup"`
}

type buildReq struct {
	APIVersion int          `json:"api_version"`
	Ref        string       `json:"ref"`
	Hash       string       `json:"hash"`
	OS         string       `json:"os"`
	Arch       string       `json:"arch"`
	OpBin      string       `json:"op_bin"`
	Spec       buildSpecReq `json:"spec"`
}

type buildResp struct {
	Image string `json:"image"`
}

// BuildEnv invokes "<driver> build" with a 20m timeout and returns the cached image ref.
func (r *Runtime) BuildEnv(ctx context.Context, spec container.EnvBuildSpec) (string, error) {
	req := buildReq{
		APIVersion: apiVersion,
		Ref:        spec.Ref,
		Hash:       spec.Hash,
		OS:         spec.OS,
		Arch:       spec.Arch,
		OpBin:      spec.OpBin,
		Spec: buildSpecReq{
			Name:  spec.Name,
			Base:  buildBaseReq{Linux: spec.BaseLinux, MacOS: spec.BaseMacOS},
			Tools: spec.Tools,
			Setup: buildSetupReq{Linux: spec.SetupLinux, MacOS: spec.SetupMacOS},
		},
	}
	var resp buildResp
	if err := r.invoke(ctx, timeoutBuild, "build", req, &resp); err != nil {
		return "", err
	}
	if resp.Image == "" {
		return "", fmt.Errorf("driver %s build: empty image ref in response", r.driverName)
	}
	return resp.Image, nil
}

func (r *Runtime) Build(context.Context, container.BuildSpec) error {
	return fmt.Errorf("driver %s manages its own images; build is not supported", r.driverName)
}

func (r *Runtime) ImageExists(context.Context, string) (bool, error) { return true, nil }

func (r *Runtime) ImageLabels(context.Context, string) (map[string]string, error) {
	return nil, container.ErrNotFound
}

func (r *Runtime) ImageRefs(context.Context) ([]string, error) { return nil, nil }

func (r *Runtime) RemoveImage(context.Context, string) error { return container.ErrNotFound }

type volumeReq struct {
	APIVersion int               `json:"api_version"`
	Name       string            `json:"name"`
	Labels     map[string]string `json:"labels,omitempty"`
}

func (r *Runtime) Volume(ctx context.Context, name string) (container.VolumeState, error) {
	var resp struct {
		State string `json:"state"`
	}
	if err := r.invoke(ctx, timeoutFast, "volume", volumeReq{APIVersion: apiVersion, Name: name}, &resp); err != nil {
		return container.VolumeAbsent, err
	}
	switch resp.State {
	case "absent":
		return container.VolumeAbsent, nil
	case "ours":
		return container.VolumeOurs, nil
	case "foreign":
		return container.VolumeForeign, nil
	}
	return container.VolumeAbsent, fmt.Errorf("driver %s volume: unknown state %q", r.driverName, resp.State)
}

func (r *Runtime) CreateVolume(ctx context.Context, name string, labels map[string]string) error {
	var resp struct {
		Created bool `json:"created"`
	}
	return r.invoke(ctx, timeoutFast, "volume-create", volumeReq{APIVersion: apiVersion, Name: name, Labels: labels}, &resp)
}

func (r *Runtime) RemoveVolume(ctx context.Context, name string) error {
	var resp struct {
		Removed bool `json:"removed"`
	}
	return r.invoke(ctx, timeoutFast, "volume-rm", volumeReq{APIVersion: apiVersion, Name: name}, &resp)
}

// Containers implements container.Inventory.
func (r *Runtime) Containers(ctx context.Context, label string) ([]container.Held, error) {
	var items []listItem
	if err := r.invoke(ctx, timeoutFast, "list", listReq{APIVersion: apiVersion, Label: label}, &items); err != nil {
		return nil, err
	}
	out := make([]container.Held, 0, len(items))
	for _, it := range items {
		if label != "" {
			if _, ok := it.Labels[label]; !ok {
				continue
			}
		}
		var fin time.Time
		if it.FinishedAt != "" {
			fin, _ = time.Parse(time.RFC3339, it.FinishedAt)
		}
		out = append(out, container.Held{
			Name:       it.Name,
			Image:      it.Image,
			State:      it.State,
			Labels:     it.Labels,
			FinishedAt: fin,
		})
	}
	return out, nil
}

func (r *Runtime) Volumes(context.Context) ([]container.HeldVolume, error) { return nil, nil }

func (r *Runtime) Images(context.Context) ([]container.HeldImage, error) { return nil, nil }

func (r *Runtime) RemoveImageID(context.Context, string) error { return container.ErrNotFound }

func isFollowerNode(stateDir string) (bool, error) {
	if chiefpin.IsContainerNode() {
		return false, nil
	}
	if _, ok, err := chiefpin.Pinned(stateDir); err != nil {
		return false, err
	} else if ok {
		return true, nil
	}
	if chiefpin.Waiting(stateDir) != nil {
		return true, nil
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "mesh.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var cfg struct {
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return false, fmt.Errorf("decode mesh.json: %w", err)
	}
	return len(cfg.Tags) > 0 && !slices.Contains(cfg.Tags, protocol.TagChief) && !slices.Contains(cfg.Tags, protocol.TagWorker), nil
}

func (r *Runtime) resolveScript() (string, error) {
	pinned, err := isFollowerNode(r.stateDir)
	if err != nil {
		return "", container.Unavailable(err.Error())
	}
	if pinned {
		b, err := chiefpin.Current(r.stateDir)
		if err != nil {
			return "", container.Unavailable(err.Error())
		}
		if b == nil {
			return "", container.Unavailable(fmt.Sprintf("driver %q: node is pinned to a chief but no synced bundle is available", r.driverName))
		}
		for _, d := range b.Drivers {
			if d.Name == r.driverName {
				p, err := driver.ResolveCached(r.stateDir, r.driverName, d.SHA256)
				if err != nil {
					return "", container.Unavailable(err.Error())
				}
				return p, nil
			}
		}
		return "", container.NotInstalledWith(fmt.Sprintf("driver %q is not in the chief's bundle for this node", r.driverName))
	}
	if _, _, err := driver.Open(r.stateDir).Read(r.driverName); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", container.NotInstalledWith(fmt.Sprintf("driver %q not found in %s", r.driverName, driver.Dir(r.stateDir)))
		}
		return "", container.Unavailable(err.Error())
	}
	return filepath.Join(driver.Dir(r.stateDir), r.driverName), nil
}

func (r *Runtime) invoke(ctx context.Context, timeout time.Duration, verb string, inObj, outObj any) error {
	scriptPath, err := r.resolveScript()
	if err != nil {
		return err
	}
	inBytes, err := json.Marshal(inObj)
	if err != nil {
		return fmt.Errorf("driver %s %s: encode request: %w", r.driverName, verb, err)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, scriptPath, verb)
	cmd.Stdin = bytes.NewReader(inBytes)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if xe, ok := errors.AsType[*exec.ExitError](err); ok {
			if verb == "status" && xe.ExitCode() == exitNotFound {
				return container.ErrNotFound
			}
			msg := lastLine(stderr.String())
			if msg != "" {
				return fmt.Errorf("driver %s %s failed (exit %d): %s", r.driverName, verb, xe.ExitCode(), msg)
			}
			return fmt.Errorf("driver %s %s failed (exit %d)", r.driverName, verb, xe.ExitCode())
		}
		return fmt.Errorf("driver %s %s: %w", r.driverName, verb, err)
	}
	if outObj != nil {
		trimmed := bytes.TrimSpace(stdout.Bytes())
		if len(trimmed) == 0 {
			return fmt.Errorf("driver %s %s: empty JSON response", r.driverName, verb)
		}
		if err := json.Unmarshal(trimmed, outObj); err != nil {
			return fmt.Errorf("driver %s %s: decode response: %w", r.driverName, verb, err)
		}
	}
	return nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

type pipeChannel struct {
	stdin  *os.File
	stdout *os.File
	cancel context.CancelFunc
	done   chan struct{}

	code   int
	err    error
	stderr stderrBuf

	closeOnce sync.Once
}

func (c *pipeChannel) Read(b []byte) (int, error)  { return c.stdout.Read(b) }
func (c *pipeChannel) Write(b []byte) (int, error) { return c.stdin.Write(b) }

func (c *pipeChannel) Close() error {
	c.closeOnce.Do(func() {
		_ = c.stdin.Close()
		<-c.done
		_ = c.stdout.Close()
		c.cancel()
	})
	return nil
}

func (c *pipeChannel) Exit() (int, string, error) {
	<-c.done
	return c.code, lastLine(c.stderr.String()), c.err
}

type stderrBuf struct {
	mu  sync.Mutex
	buf []byte
}

func (k *stderrBuf) Write(b []byte) (int, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(b) >= stderrMaxKeep {
		k.buf = append(k.buf[:0], b[len(b)-stderrMaxKeep:]...)
		return len(b), nil
	}
	k.buf = append(k.buf, b...)
	if len(k.buf) > stderrMaxKeep {
		copy(k.buf, k.buf[len(k.buf)-stderrMaxKeep:])
		k.buf = k.buf[:stderrMaxKeep]
	}
	return len(b), nil
}

func (k *stderrBuf) String() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return strings.TrimSpace(strings.ToValidUTF8(string(k.buf), ""))
}
