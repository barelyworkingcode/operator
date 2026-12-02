package host

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/hostjoin"
	tmplcli "barelyworkingcode/operator/internal/cli/template"

	"context"
	"errors"
	"fmt"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/template"
)

type applyDocument struct {
	Template     string `json:"template"`
	Host         string `json:"host"`
	FromRevision string `json:"from_revision"`
	ToRevision   string `json:"to_revision"`
	Changed      bool   `json:"changed"`
	State        string `json:"state"`
	// Tailnet is the handoff after the remake, for a host that ran.
	Tailnet *hostjoin.HostTailnet `json:"tailnet,omitempty"`
}

func TemplateApply(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		p := &applyPlan{deps: deps, ctx: context.Background(), tname: c.Args[0], name: c.Args[1], trace: c.Trace}
		if err := p.resolve(); err != nil {
			return base.Result{}, err
		}
		if err := p.findImage(); err != nil {
			return base.Result{}, err
		}
		if err := p.checkHost(); err != nil {
			return base.Result{}, err
		}
		if p.old.TemplateRevision == p.revision {
			return base.Result{
				Text: fmt.Sprintf("host %s is already at revision %s\n", p.name, p.revision),
				Data: applyDocument{p.t.Name, p.name, p.revision, p.revision, false, p.state, nil},
			}, nil
		}
		if err := p.planMounts(); err != nil {
			return base.Result{}, err
		}
		if err := p.remake(); err != nil {
			return base.Result{}, err
		}
		if p.wasRunning {
			return p.restart()
		}
		return p.report("stopped", nil, ""), nil
	}
}

// applyPlan holds one template apply: the host's container is remade from the
// template's current image, and the phase methods run in order.
type applyPlan struct {
	deps        base.Deps
	ctx         context.Context
	tname, name string
	trace       string

	t          template.Template
	hostKey    string // the new container's host key; the row takes it once Create succeeds
	h          hosts.Host
	old        *hosts.Container
	rt         container.Runtime
	revision   string
	image      string
	state      string
	mounts     []hosts.Mount
	spec       container.CreateSpec
	wasRunning bool
}

// resolve finds the host, its runtime and the template, and checks they match.
func (p *applyPlan) resolve() error {
	file, err := hostenv.HostSetupFor(p.deps, p.ctx, p.name)
	if err != nil {
		return err
	}
	if err := tmplcli.NeedState(p.deps); err != nil {
		return err
	}
	p.t, err = template.Load(p.deps.StateDir, p.tname)
	if err != nil {
		return tmplcli.Error(p.deps, "apply", err)
	}
	p.h, err = hostenv.HostFind(file, p.name, "template apply")
	if err != nil {
		return err
	}
	p.rt, err = hostenv.HostRuntime(p.deps, p.h)
	if err != nil {
		return err
	}
	p.old = p.h.Container
	if p.old.Template != p.t.Name {
		return base.Failed("run: op template apply "+p.old.Template+" "+p.name,
			"host %q was made from template %q, not %q", p.name, p.old.Template, p.t.Name)
	}
	if p.old.Lifetime == hosts.Ephemeral {
		return base.Failed("run: op container down "+p.name+", then op container add container "+p.name+" --template "+p.t.Name,
			"host %q is ephemeral: it has no /work volume to carry over", p.name)
	}
	return nil
}

// findImage computes the template's revision and checks its image is built.
func (p *applyPlan) findImage() error {
	revision, image, err := builtImage(p.ctx, p.deps, p.rt, p.t)
	if err != nil {
		return err
	}
	p.revision, p.image = revision, image
	return nil
}

// checkHost reads the container's state; the host has to own one.
func (p *applyPlan) checkHost() error {
	state, err := hostenv.HostOwnedState(p.ctx, p.rt, p.h)
	if err != nil {
		return err
	}
	if state == "missing" {
		return hostenv.MissingContainer(p.name)
	}
	p.state = state
	p.wasRunning = state == "running"
	return nil
}

// planMounts checks the work volume and diffs the mounts into the create spec.
func (p *applyPlan) planMounts() error {
	vs, err := p.rt.Volume(p.ctx, p.old.Volume)
	if err != nil {
		return hostenv.HostRuntimeError(p.rt, err)
	}
	if vs != container.VolumeOurs {
		return base.Failed("run: op container rm "+p.name+", then op container add container "+p.name+" --template "+p.t.Name,
			"volume %s is missing or op did not create it; nothing was changed", p.old.Volume)
	}
	mounts := p.old.Mounts
	if err := checkHostMounts(mounts); err != nil {
		return err
	}
	p.mounts = mounts
	spec, hostKey, err := newSpec(p.deps, p.name, p.image, p.t, mounts)
	if err != nil {
		return err
	}
	p.spec, p.hostKey = spec, hostKey
	p.spec.Mounts = append(p.spec.Mounts, container.Mount{Source: p.old.Volume, Target: hostenv.HostWork, Volume: true})
	if p.old.NodeVolume != "" {
		// The node volume keeps the tailnet device across the remake (hosts from before it have none).
		p.spec.Mounts = append(p.spec.Mounts, container.Mount{Source: p.old.NodeVolume, Target: hostenv.NodeStateTarget, Volume: true})
	}
	return nil
}

// remake stops and destroys the old container, creates the new one and
// records the new revision.
func (p *applyPlan) remake() error {
	if err := p.stopOld(); err != nil {
		return err
	}
	if err := p.destroyOld(); err != nil {
		return err
	}
	left := fmt.Sprintf("the entry for host %q still records revision %s and the container is gone; volume %s is untouched",
		p.name, p.old.TemplateRevision, p.old.Volume)
	if err := p.rt.Create(p.ctx, p.spec); err != nil {
		return base.Failed("run: op container rm "+p.name+", then op container add container "+p.name+" --template "+p.t.Name,
			"cannot create the new container: %v; %s", err, left)
	}
	err := hosts.Update(p.deps.StateDir, p.name, func(c *hosts.Container) {
		c.TemplateRevision, c.Image, c.CPUs, c.Memory, c.Mounts, c.NodeMain = p.revision, p.image, p.t.CPUs, p.t.Memory, p.mounts, true
		c.HostKey = p.hostKey
	})
	if err != nil {
		return p.recordFailed(err)
	}
	return nil
}

func (p *applyPlan) stopOld() error {
	if !p.wasRunning {
		return nil
	}
	if p.old.NodeMain {
		hostenv.HostNodeDown(p.ctx, p.deps, p.h, "template apply", p.trace)
		// node.down ends the main process, so the container may be stopped already.
		now, err := hostenv.HostState(p.ctx, p.rt, p.name)
		if err != nil {
			return err
		}
		if now != "running" {
			return nil
		}
	}
	if err := p.rt.Stop(p.ctx, p.name); err != nil {
		return hostenv.HostRuntimeError(p.rt, err)
	}
	return nil
}

func (p *applyPlan) destroyOld() error {
	err := p.rt.Destroy(p.ctx, p.name)
	if err == nil || errors.Is(err, container.ErrNotFound) {
		return nil
	}
	if _, ierr := p.rt.Inspect(p.ctx, p.name); ierr != nil {
		return nil
	}
	state := "stopped"
	hint := "run: op template apply " + p.t.Name + " " + p.name + " again"
	if p.wasRunning {
		if serr := p.rt.Start(p.ctx, p.name); serr != nil {
			hint += ", or start it: op container up " + p.name
		} else {
			state = "running"
		}
	}
	return base.Failed(hint,
		"cannot destroy the old container of host %q: %v; the entry still records revision %s and the old container still exists, %s",
		p.name, err, p.old.TemplateRevision, state)
}

func (p *applyPlan) recordFailed(err error) error {
	state := "stopped"
	hint := "check that " + hosts.Path(p.deps.StateDir) + " is writable, then run: op template apply " + p.t.Name + " " + p.name
	if p.wasRunning {
		if serr := p.rt.Start(p.ctx, p.name); serr != nil {
			hint += ", or start it: op container up " + p.name
		} else {
			state = "running"
		}
	}
	return base.Failed(hint,
		"cannot record revision %s for host %q: %v; the new container exists, %s, and the entry still records revision %s",
		p.revision, p.name, err, state, p.old.TemplateRevision)
}

// restart starts the remade container of a host that was running and hands
// the node its tailnet and secrets again.
func (p *applyPlan) restart() (base.Result, error) {
	ctx, name := p.ctx, p.name
	if err := p.rt.Start(ctx, name); err != nil {
		return base.Result{}, base.Failed("run: op container up "+name,
			"cannot start the new container of host %q: %v; the entry records revision %s and the container is stopped", name, err, p.revision)
	}
	if p.old.NodeVolume != "" {
		if err := hostenv.HostOwnNode(ctx, p.rt, name); err != nil {
			return base.Result{}, err
		}
	}
	p.h.Container.NodeMain = true
	// The remade container lost mesh.json, so the handoff mints a new key; the node volume keeps the node state.
	conn, release, err := hostenv.HostConnect(ctx, p.deps, p.h, p.trace)
	if err != nil {
		return base.Result{}, err
	}
	defer release()
	defer conn.Close()
	tn, err := hostjoin.HostJoinTailnet(ctx, p.deps, p.h, conn)
	if err != nil {
		return base.Result{}, err
	}
	return p.report("running", &tn, tn.Text()), nil
}

func (p *applyPlan) report(final string, tn *hostjoin.HostTailnet, extra string) base.Result {
	return base.Result{
		Text: fmt.Sprintf("applied %s to host %s: %s -> %s (%s)\n", p.t.Name, p.name, p.old.TemplateRevision, p.revision, final) + extra,
		Data: applyDocument{p.t.Name, p.name, p.old.TemplateRevision, p.revision, true, final, tn},
	}
}
