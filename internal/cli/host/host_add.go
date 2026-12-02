package host

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"

	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"strings"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mount"
	"barelyworkingcode/operator/internal/software"
	"barelyworkingcode/operator/internal/template"
	"barelyworkingcode/operator/internal/workers"
)

func hostAdd(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (res base.Result, err error) {
		kind, name := c.Args[0], c.Args[1]
		if kind == hosts.KindNode {
			return hostAddNode(deps, c)
		}
		p := &hostAddPlan{deps: deps, ctx: context.Background(), name: name}
		defer func() {
			if err != nil {
				err = p.undo(err)
			}
		}()
		for _, phase := range []func(base.Call) error{
			p.parse, p.checkFree, p.resolveImage, p.resolveMounts, p.makeVolumes, p.create, p.record,
		} {
			if err := phase(c); err != nil {
				return base.Result{}, err
			}
		}
		shown := p.entry
		copied := *shown.Container
		copied.HostKey = "" // the key stays in hosts.json; no output carries it
		shown.Container = &copied
		return base.Result{Text: hostAddText(shown, p.reused), Data: hostAdded{Host: shown, VolumeReused: p.reused}}, nil
	}
}

// hostAddPlan holds one container-host add. Each phase method runs in order;
// undo, deferred once by hostAdd, removes whatever the phases made.
type hostAddPlan struct {
	deps      base.Deps
	ctx       context.Context
	rt        container.Runtime
	name      string
	tname     string
	user      []hosts.Mount
	ephemeral bool

	tmpl     template.Template
	revision string
	image    string
	entry    hosts.Host
	spec     container.CreateSpec

	made      []string // volumes this call created; a failed add removes them
	reused    bool
	created   bool  // rt.Create succeeded
	createErr error // the raw rt.Create error, kept so undo can add what was left behind
}

func (p *hostAddPlan) parse(c base.Call) error {
	if kind := c.Args[0]; kind != hosts.KindContainer {
		return base.Usage("use the kind node or container: op container add node "+p.name+", or op container add container "+p.name+" --template <t>",
			"host kind %q is not supported", kind)
	}
	if err := hosts.ValidName(p.name); err != nil {
		return base.Usage("run: op help container add", "%v", err)
	}
	p.tname = c.Flags["--template"]
	if _, ok := c.Flags["--template"]; !ok || p.tname == "" {
		return base.Usage("run: op help container add", "missing flag --template <t>")
	}
	for _, s := range c.Lists["--mount"] {
		m, err := mount.Parse(s)
		if err != nil {
			return base.Usage("use the full form "+hostenv.MountForm+", for example ~/src:/src:rw", "%v", err)
		}
		p.user = append(p.user, hosts.Mount{Mount: m, Origin: hosts.OriginHost})
	}

	rt, err := hostenv.NodeRuntime(p.deps, workers.Container)
	if err != nil {
		return err
	}
	p.rt = rt
	_, p.ephemeral = c.Flags["--ephemeral"]
	return nil
}

// checkFree refuses a name the registry or the runtime already holds.
func (p *hostAddPlan) checkFree(base.Call) error {
	file, err := hostenv.HostSetup(p.deps, p.ctx, p.rt)
	if err != nil {
		return err
	}
	if _, taken := file.Find(p.name); taken || p.name == hosts.Local {
		return &base.Error{
			Message: fmt.Sprintf("host %q: %v", p.name, hosts.ErrExists),
			Hint:    "pick another name, or run: op container show " + p.name, Code: base.CodeExists,
		}
	}
	if _, err := p.rt.Inspect(p.ctx, p.name); err == nil {
		return &base.Error{
			Message: fmt.Sprintf("a container named %q already exists in the runtime", p.name),
			Hint:    "pick another name; op does not touch containers it did not make", Code: base.CodeExists,
		}
	} else if !errors.Is(err, container.ErrNotFound) {
		return hostenv.HostRuntimeError(p.rt, err)
	}
	return nil
}

// resolveImage loads the template and finds its built image.
func (p *hostAddPlan) resolveImage(base.Call) error {
	t, err := template.Load(p.deps.StateDir, p.tname)
	if err != nil {
		return hostTemplateError(p.tname, err)
	}
	revision, image, err := builtImage(p.ctx, p.deps, p.rt, t)
	if err != nil {
		return err
	}
	p.tmpl, p.revision, p.image = t, revision, image
	return nil
}

// builtImage computes the template's revision and checks its image is built.
func builtImage(ctx context.Context, deps base.Deps, rt container.Runtime, t template.Template) (revision, image string, err error) {
	arch, err := rt.Arch(ctx)
	if err != nil {
		return "", "", hostenv.HostRuntimeError(rt, err)
	}
	cf, err := template.Containerfile(deps.StateDir, t, arch)
	if err != nil {
		return "", "", hostTemplateError(t.Name, err)
	}
	revision = template.Revision(t, cf)
	image = template.Image(t.Name, revision)
	built, err := rt.ImageExists(ctx, image)
	if err != nil {
		return "", "", hostenv.HostRuntimeError(rt, err)
	}
	if !built {
		return "", "", base.Failed("run: op template build "+t.Name,
			"image %s for template %q is not built", image, t.Name)
	}
	return revision, image, nil
}

// resolveMounts checks the user's mounts, then builds the registry entry and the create spec.
func (p *hostAddPlan) resolveMounts(base.Call) error {
	t := p.tmpl
	mounts := p.user
	if err := checkHostMounts(mounts); err != nil {
		return err
	}
	p.entry = hosts.Host{Name: p.name, Kind: hosts.KindContainer, Container: &hosts.Container{
		Template: t.Name, TemplateRevision: p.revision, Image: p.image,
		Lifetime: hosts.Persistent, CPUs: t.CPUs, Memory: t.Memory, Mounts: mounts, NodeMain: true,
		Runtime: p.rt.Name(),
	}}
	spec, hostKey, err := newSpec(p.deps, p.name, p.image, t, mounts)
	if err != nil {
		return err
	}
	p.spec = spec
	p.entry.Container.HostKey = hostKey
	return nil
}

// newSpec builds the create spec of a host: node labels, a new host key and the user's mounts. The caller adds its volumes.
func newSpec(deps base.Deps, name, image string, t template.Template, mounts []hosts.Mount) (spec container.CreateSpec, hostKey string, err error) {
	labels, err := hostenv.NodeLabels(deps)
	if err != nil {
		return spec, "", err
	}
	spec = container.CreateSpec{Name: name, Image: image, CPUs: t.CPUs, Memory: t.Memory, Init: true, Labels: labels}
	hostKey, spec.HostKeySum = hosts.NewHostKey()
	for _, m := range mounts {
		spec.Mounts = append(spec.Mounts, container.Mount{Source: m.Source, Target: m.Target, ReadOnly: m.Mode == "ro"})
	}
	return spec, hostKey, nil
}

// makeVolumes creates the work and node volumes of a persistent host.
func (p *hostAddPlan) makeVolumes(base.Call) error {
	if p.ephemeral {
		p.entry.Container.Lifetime = hosts.Ephemeral
		return nil
	}
	c := p.entry.Container
	c.Volume, c.NodeVolume = p.name+"-work", p.name+"-node"
	for _, v := range []struct{ name, target string }{{c.Volume, hostenv.HostWork}, {c.NodeVolume, hostenv.NodeStateTarget}} {
		vs, err := p.ensureVolume(v.name)
		if err != nil {
			return err
		}
		if v.target == hostenv.HostWork {
			p.reused = vs == container.VolumeOurs
		}
		p.spec.Mounts = append(p.spec.Mounts, container.Mount{Source: v.name, Target: v.target, Volume: true})
	}
	return nil
}

func (p *hostAddPlan) ensureVolume(name string) (container.VolumeState, error) {
	vs, err := p.rt.Volume(p.ctx, name)
	if err != nil {
		return vs, hostenv.HostRuntimeError(p.rt, err)
	}
	switch vs {
	case container.VolumeForeign:
		return vs, &base.Error{
			Message: fmt.Sprintf("volume %s exists and op did not create it", name),
			Hint:    fmt.Sprintf("pick another host name, or remove the volume with: %s", p.rt.Advice(container.AdviceRemoveVolume, name)),
			Code:    base.CodeExists,
		}
	case container.VolumeAbsent:
		labels, err := hostenv.NodeLabels(p.deps)
		if err != nil {
			return vs, err
		}
		if err := p.rt.CreateVolume(p.ctx, name, labels); err != nil {
			return vs, hostenv.HostRuntimeError(p.rt, err)
		}
		p.made = append(p.made, name)
	}
	return vs, nil
}

func (p *hostAddPlan) create(base.Call) error {
	if err := p.rt.Create(p.ctx, p.spec); err != nil {
		p.createErr = err
		return hostenv.HostRuntimeError(p.rt, err)
	}
	p.created = true
	return nil
}

func (p *hostAddPlan) record(base.Call) error {
	if err := hosts.Add(p.deps.StateDir, p.entry); err != nil {
		return base.Failed("check that "+p.deps.StateDir+" is writable, then run the command again",
			"cannot record host %q: %v", p.name, err)
	}
	return nil
}

// undo removes the container and the volumes this add made and returns the
// error to report: cause, or cause with what could not be removed.
func (p *hostAddPlan) undo(cause error) error {
	var left []string
	if p.created {
		if err := p.rt.Destroy(p.ctx, p.name); err != nil && !errors.Is(err, container.ErrNotFound) {
			left = append(left, fmt.Sprintf("container %s: %v", p.name, err))
		}
	}
	for _, vol := range p.made {
		if _, err := removeOurVolume(p.ctx, p.rt, vol); err != nil {
			left = append(left, fmt.Sprintf("volume %s: %v", vol, err))
		}
	}
	if len(left) == 0 {
		return cause
	}
	if p.createErr != nil {
		return hostenv.HostRuntimeError(p.rt, fmt.Errorf("%w; left behind: %s", p.createErr, strings.Join(left, "; ")))
	}
	return base.Failed("remove what is left by hand with the container tool", "%v; left behind: %s", cause, strings.Join(left, "; "))
}

// removeOurVolume removes a volume only when it carries op's label. It reports
// the state it found, so a caller can say that a foreign volume was left alone.
func removeOurVolume(ctx context.Context, rt container.Runtime, vol string) (container.VolumeState, error) {
	vs, err := rt.Volume(ctx, vol)
	if err != nil || vs != container.VolumeOurs {
		return vs, err
	}
	if err := rt.RemoveVolume(ctx, vol); err != nil && !errors.Is(err, container.ErrNotFound) {
		return vs, err
	}
	return vs, nil
}

func hostTemplateError(name string, err error) *base.Error {
	var fe *software.FileError
	switch {
	case errors.As(err, &fe):
		return base.Failed("fix "+fe.Path+", then run the command again", "%v", err)
	case errors.Is(err, template.ErrNotFound):
		return &base.Error{Message: err.Error(), Hint: "run: op template ls", Code: base.CodeNotFound}
	case errors.Is(err, template.ErrInvalidName):
		return base.Usage("run: op help container add", "%v", err)
	}
	return base.Failed("run: op template show "+name, "%v", err)
}

// checkHostMounts refuses what the runtime would refuse later, and names the path.
func checkHostMounts(mounts []hosts.Mount) error {
	targets := map[string]bool{path.Clean(hostenv.HostWork): true}
	for _, m := range mounts {
		if _, err := os.Stat(m.Source); err != nil {
			return base.Failed("create the folder, or drop the mount", "mount source %s: %v", m.Source, errors.Unwrap(err))
		}
		if strings.Contains(m.Source, ",") {
			return base.Failed("rename the folder or mount another path", "mount source %s: a comma in the path is not supported", m.Source)
		}
		target := path.Clean(m.Target)
		if targets[target] {
			return base.Usage("give each mount its own container path; "+hostenv.HostWork+" is the work volume",
				"mount target %s is used twice", target)
		}
		targets[target] = true
	}
	return nil
}

func hostAddText(h hosts.Host, reused bool) string {
	c := h.Container
	var b strings.Builder
	fmt.Fprintf(&b, "added host %s (stopped)\ntemplate: %s\nrevision: %s\nimage: %s\nlifetime: %s\n",
		h.Name, c.Template, c.TemplateRevision, c.Image, c.Lifetime)
	if c.Volume != "" {
		note := "created"
		if reused {
			note = "reused"
		}
		fmt.Fprintf(&b, "volume: %s (%s)\n", c.Volume, note)
	}
	for _, m := range c.Mounts {
		fmt.Fprintf(&b, "mount: %s:%s:%s\n", m.Source, m.Target, m.Mode)
	}
	fmt.Fprintf(&b, "next: op container up %s\n", h.Name)
	return b.String()
}
