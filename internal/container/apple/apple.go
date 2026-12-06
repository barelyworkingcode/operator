// Package apple drives Apple's `container` CLI. Each container is its own micro VM, so it shares
// no kernel with the Mac. The adapter reads --format json and never starts Apple's services.
package apple

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/container/engine"
)

const (
	startTimeout = 30 * time.Second
	startPoll    = 100 * time.Millisecond
	bin          = "container"
)

type Runtime struct {
	*engine.Engine
}

func New() *Runtime {
	return &Runtime{Engine: &engine.Engine{
		Bin:             bin,
		Prog:            bin,
		Classify:        classify,
		PassUnavailable: true,
		NotInstalled: func(b string) error {
			return container.NotInstalledWith("Apple container is not running: the " + b + " binary is not on PATH")
		},
	}}
}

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

// classify reads all of stderr for "unavailable" (the XPC line and the start hint are on separate
// lines) and only the last line for "not found", so a build log cannot say it about anything.
func classify(stderr, msg string) error {
	low := strings.ToLower(stderr)
	if strings.Contains(low, "xpc connection error") || strings.Contains(low, "container system start") {
		return container.Unavailable("Apple container is not running")
	}
	m := strings.ToLower(msg)
	if strings.Contains(m, "not found") || strings.Contains(m, "notfound") || strings.Contains(m, "no such") {
		return container.ErrNotFound
	}
	return nil
}

// Check never starts Apple's services: that changes the machine, so a person does it.
func (r *Runtime) Check(ctx context.Context) error {
	_, err := r.Run(ctx, "list", "list", "--all", "--quiet")
	if err == nil || errors.Is(err, container.ErrUnavailable) {
		return err
	}
	return container.Unavailable("Apple container is not running: " + err.Error())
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

func (r *Runtime) List(ctx context.Context, names []string) ([]container.Container, error) {
	out, err := r.Run(ctx, "list", "list", "--all", "--format", "json")
	if err != nil {
		return nil, err
	}
	var raw []rawContainer
	if err := r.Decode("list", out, &raw); err != nil {
		return nil, err
	}
	want := engine.Set(names)
	var list []container.Container
	for _, c := range raw {
		if want[c.ID] {
			list = append(list, c.toContainer())
		}
	}
	return list, nil
}

func (r *Runtime) inspectRaw(ctx context.Context, name string) (rawContainer, error) {
	out, err := r.Run(ctx, "inspect", "inspect", "--", name)
	if err != nil {
		return rawContainer{}, err
	}
	var raw []rawContainer
	if err := r.Decode("inspect", out, &raw); err != nil {
		return rawContainer{}, err
	}
	for _, c := range raw {
		if c.ID == name {
			return c, nil
		}
	}
	return rawContainer{}, r.Err("inspect", "no container "+name, container.ErrNotFound)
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
	out, err := r.Run(ctx, "stats", args...)
	if err != nil {
		return nil, err
	}
	var raw []struct {
		ID               string `json:"id"`
		CPUUsageUsec     int64  `json:"cpuUsageUsec"`
		MemoryUsageBytes int64  `json:"memoryUsageBytes"`
		MemoryLimitBytes int64  `json:"memoryLimitBytes"`
	}
	if err := r.Decode("stats", out, &raw); err != nil {
		return nil, err
	}
	want := engine.Set(names)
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

// Create checks the image first: Apple has no --pull never, and a missing image would be fetched.
// PidsLimit and NoNewPrivs have no Apple flag: Capabilities says so and the host lists them as not applied.
func (r *Runtime) Create(ctx context.Context, spec container.CreateSpec) error {
	args, err := r.CreateArgs(spec, engine.CreateOptions{SkipLimits: true, PublishFlag: "--publish", VolumeFlag: true})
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

// Start returns once inspect reports the container running: `container start` may return earlier
// and the runtime has no event hook, so the wait polls. A volume mounted at /work has a root-owned
// top folder, so Start hands it to dev, as the Docker adapter does.
func (r *Runtime) Start(ctx context.Context, name string) error {
	if _, err := r.Run(ctx, "start", "start", "--", name); err != nil {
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
				if _, isVol := m.Type["volume"]; isVol && m.Destination == engine.WorkDir {
					return r.OwnWork(ctx, name)
				}
			}
			return nil
		}
		select {
		case <-pctx.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return r.Err("start", "container "+name+" is not running after start", nil)
		case <-time.After(startPoll):
		}
	}
	return r.Err("start", "container "+name+" is not running after start", nil)
}

// Destroy deletes the container. A name that is already gone is ErrNotFound, as `delete` says.
func (r *Runtime) Destroy(ctx context.Context, name string) error {
	_, err := r.Run(ctx, "delete", "delete", "--force", "--", name)
	return err
}

func (r *Runtime) Open(ctx context.Context, name string, spec container.OpenSpec) (container.Channel, error) {
	return container.OpenWithExec(ctx, r, name, spec)
}

func (r *Runtime) ImageLabels(ctx context.Context, ref string) (map[string]string, error) {
	out, err := r.Run(ctx, "image inspect", "image", "inspect", "--", ref)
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
	if err := r.Decode("image inspect", out, &images); err != nil {
		return nil, err
	}
	for _, image := range images {
		for _, variant := range image.Variants {
			if variant.Platform.OS == "linux" && variant.Platform.Architecture == runtime.GOARCH {
				return variant.Config.Config.Labels, nil
			}
		}
	}
	return nil, r.Err("image inspect", "no image "+ref+" for linux/"+runtime.GOARCH, container.ErrNotFound)
}

func (r *Runtime) ImageRefs(ctx context.Context) ([]string, error) {
	out, err := r.Run(ctx, "image list", "image", "list", "--quiet")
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
	_, err := r.Run(ctx, "image delete", "image", "delete", "--", ref)
	return err
}

func (r *Runtime) Volume(ctx context.Context, name string) (container.VolumeState, error) {
	out, err := r.Run(ctx, "volume ls", "volume", "ls", "--format", "json")
	if err != nil {
		return container.VolumeAbsent, err
	}
	var raw []struct {
		ID            string `json:"id"`
		Configuration struct {
			Labels map[string]string `json:"labels"`
		} `json:"configuration"`
	}
	if err := r.Decode("volume ls", out, &raw); err != nil {
		return container.VolumeAbsent, err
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
