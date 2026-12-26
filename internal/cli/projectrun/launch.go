// Package projectrun starts a project's tool in a project container from the CLI of the machine that
// holds the project. Docker, the user's shell environment and the secret store are there, and a node
// started as a service may not see them.
package projectrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/hostjoin"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"
	"barelyworkingcode/operator/internal/cli/vault"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/install"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/transport"
	"barelyworkingcode/operator/internal/workers"
)

// ProjectPlan is the node's answer to project.plan: the record and the folder a container may mount.
type ProjectPlan = session.ProjectPlanResult

// Options are the per-launch choices of the caller.
type Options struct {
	Message     string
	SessionName string
	Model       string
	Effort      string

	// Isolation (standard or vm) comes from --isolation; empty means unset.
	Isolation string
}

// Started is a session the launch started in the project's container host.
type Started struct {
	session.ProjectStartResult
	Host string  `json:"host"`
	MCP  MCPInfo `json:"mcp"`
}

// Target is <host>/<session>.
func (s Started) Target() string { return link.SessionTarget{Host: s.Host, Name: s.Name}.String() }

// Reconcile removes what a dead launch left behind. It runs before the launch lock is taken, because
// it takes the lock itself and skips while a launch holds it. Docker being down is not its error: the
// runtime check that follows reports it. A row that cannot be reaped does not stop a launch either:
// it is logged at warn, with no values, and the launch goes on.
var Reconcile = func(ctx context.Context, deps base.Deps) error {
	if _, err := hostenv.ReapProjects(ctx, deps); err != nil && !errors.Is(err, container.ErrUnavailable) && deps.Logger != nil {
		_ = deps.Logger.Log(telemetry.Entry{Time: time.Now(), Level: "warn", Msg: "reconcile could not reap a project container row",
			Op: "project.reconcile", Status: "error", Trace: telemetry.NewTrace()})
	}
	return nil
}

// Plan asks this machine's node whether the project runs in a container and, if so, for its plan.
// A project with no container reports false and returns its record without a launch plan.
// A worker is refused here with exit 13, before any secret is read.
func Plan(deps base.Deps, trace, name string) (ProjectPlan, bool, error) {
	ctx := context.Background()
	conn, err := link.ConnectLocal(ctx, deps, trace)
	if err != nil {
		return ProjectPlan{}, false, err
	}
	defer conn.Close()
	var ls session.ProjectLsResult
	if err := conn.Call(ctx, "project.ls", session.ProjectLsParams{}, &ls); err != nil {
		return ProjectPlan{}, false, link.NodeCallError(hosts.Local, fmt.Errorf("project.ls: %w", err))
	}
	for _, p := range ls.Projects {
		if p.Name != name {
			continue
		}
		if p.Host == "" {
			return ProjectPlan{Project: p}, false, nil
		}
		var plan ProjectPlan
		if err := conn.Call(ctx, "project.plan", session.ProjectPlanParams{Name: name}, &plan); err != nil {
			return ProjectPlan{}, false, link.NodeCallError(hosts.Local, fmt.Errorf("project.plan: %w", err))
		}
		return plan, true, nil
	}
	return ProjectPlan{}, false, nil
}

// Exists reports whether the node holds a project of that name, container or not.
func Exists(deps base.Deps, trace, name string) (bool, error) {
	ctx := context.Background()
	conn, err := link.ConnectLocal(ctx, deps, trace)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	var ls session.ProjectLsResult
	if err := conn.Call(ctx, "project.ls", session.ProjectLsParams{}, &ls); err != nil {
		return false, link.NodeCallError(hosts.Local, fmt.Errorf("project.ls: %w", err))
	}
	for _, p := range ls.Projects {
		if p.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// launchRun holds one launch.
type launchRun struct {
	deps  base.Deps
	trace string
	plan  ProjectPlan
	o     Options
	ctx   context.Context

	adapter       string
	secrets       []session.Secret
	config        hosts.ToolConfig
	configSecrets []session.Secret
	rt            container.Runtime
	cpus          int
	memory        string
	image         string
	host          hosts.Host
	spec          container.CreateSpec
	made          Made
}

// Launch starts the project's tool in its container and returns the session. The order is fixed so a
// refusal costs nothing: every secret is read before anything is created, and a failure after a
// create removes what this call created.
func Launch(deps base.Deps, trace string, plan ProjectPlan, o Options) (started Started, err error) {
	r := &launchRun{deps: deps, trace: trace, plan: plan, o: o, ctx: context.Background()}
	p := plan.Project
	if p.Host == "" {
		return Started{}, base.Failed("run: op project show "+p.Name, "project %q does not run in a container", p.Name)
	}
	if r.adapter, err = adapterOf(p); err != nil {
		return Started{}, err
	}
	if err := refuseTerminalSecrets(p, r.adapter); err != nil {
		return Started{}, err
	}
	if r.secrets, err = vault.ProjectSecrets(deps, p, false); err != nil {
		return Started{}, err
	}
	if err := r.readConfiguration(); err != nil {
		return Started{}, err
	}
	if r.rt, err = r.chooseRuntime(); err != nil {
		return Started{}, err
	}
	if err := Reconcile(r.ctx, deps); err != nil {
		return Started{}, base.Failed("run: op node ls", "%v", err)
	}
	unlock, err := projecthost.Lock(r.ctx, deps.StateDir)
	if err != nil {
		return Started{}, base.Failed("check that "+deps.StateDir+" is writable, then run the command again", "cannot take the launch lock: %v", err)
	}
	defer unlock()
	defer func() {
		if err != nil {
			err = r.made.Undo(r.deps, r.rt, r.host.Name, false, err)
		}
	}()
	if err := hostenv.RuntimeCheck(r.ctx, r.rt); err != nil {
		return Started{}, err
	}
	if err := r.prepareHost(); err != nil {
		return Started{}, err
	}
	return r.start()
}

// ValidateChoice checks the value of --isolation before anything else runs: exit 2.
func ValidateChoice(isolation string) error {
	if isolation != "" && isolation != project.IsolationStandard && isolation != project.IsolationVM {
		return base.Usage("use --isolation "+project.IsolationStandard+" or --isolation "+project.IsolationVM,
			"--isolation %q is not %s or %s", isolation, project.IsolationStandard, project.IsolationVM)
	}
	return nil
}

func removeHostFirst(host string) string { return "remove the host first: op container rm " + host }

// chooseRuntime is the runtime a launch uses throughout. The level is the stronger of what the project
// asks and this node's minimum; a level the node does not offer is refused, and no shared-kernel
// container ever runs in place of a VM. Nothing is checked, built or created before it returns.
func (r *launchRun) chooseRuntime() (container.Runtime, error) {
	if err := ValidateChoice(r.o.Isolation); err != nil {
		return nil, err
	}
	iso := r.plan.Project.EffectiveIsolation()
	if r.o.Isolation != "" {
		iso = r.o.Isolation
	}
	asked := workers.Container
	if iso == project.IsolationVM {
		asked = workers.VM
	}
	rt, err := hostenv.NodeRuntime(r.deps, asked)
	if err != nil {
		return nil, err
	}
	if row, ok := r.existingRow(); ok {
		rowRT, err := hostenv.HostRuntime(r.deps, row)
		if err != nil {
			return nil, err
		}
		if rowRT.Name() != rt.Name() {
			return nil, base.Failed(removeHostFirst(row.Name),
				"host %q runs on engine %s, which is not what this launch asks for", row.Name, rowRT.Name())
		}
	}
	return rt, nil
}

// existingRow is the host row of the project's own container host, if one is recorded.
func (r *launchRun) existingRow() (hosts.Host, bool) {
	if f, err := hostenv.HostLoad(r.deps); err == nil {
		if h, ok := f.Find(r.plan.Project.Host); ok && h.Kind == hosts.KindContainer && h.Container != nil {
			return h, true
		}
	}
	return hosts.Host{}, false
}

func (r *launchRun) readConfiguration() error {
	p := r.plan.Project
	rec, err := sessions.HostToolOrBlank(r.deps, hosts.Local, p.Tool)
	if err != nil {
		return err
	}
	r.config, r.configSecrets, err = sessions.ResolveToolConfigSecrets(r.deps, hosts.Local, p.Tool, p.ToolWith(rec), "", p.Config)
	if err != nil {
		return err
	}
	for _, c := range r.configSecrets {
		for _, b := range r.secrets {
			if b.Env == c.Env {
				return base.Usage("bind each environment variable once", "configuration secret %s and project secret %s are both bound to variable %s", c.Name, b.Name, c.Env)
			}
		}
	}
	return nil
}

// prepareImage picks the image of the project's container. A driver that builds gets the project's
// env (or the default env) built into an image; any other driver supplies its own image.
func (r *launchRun) prepareImage() error {
	env := project.DefaultEnv()
	if r.plan.Project.Env != nil {
		env = *r.plan.Project.Env
	}
	eff := env.WithDefaults()
	r.cpus, r.memory, r.image = eff.CPUs, eff.Memory, r.rt.Name()
	if eb, ok := r.rt.(container.EnvBuilder); ok && eb.SupportsBuild() {
		img, err := PrepareEnvImage(r.ctx, r.deps, r.rt, eb, r.plan.Project.Name, env)
		if err != nil {
			return err
		}
		r.image = img.Image
	}
	return nil
}

// EnvImage is a built project environment.
type EnvImage struct {
	CPUs   int
	Memory string
	Image  string
}

// PrepareEnvImage builds env into an image through the driver's build verb, under a per-hash build lock.
// The hash folds in the op binary being baked in, so a host upgrade rebuilds instead of reusing a stale image.
func PrepareEnvImage(ctx context.Context, deps base.Deps, rt container.Runtime, eb container.EnvBuilder, key string, env project.Env) (EnvImage, error) {
	arch, err := rt.Arch(ctx)
	if err != nil {
		return EnvImage{}, hostenv.HostRuntimeError(rt, err)
	}
	targetOS := "linux"
	if rt.Name() == "driver:tart" {
		targetOS = "darwin"
	}
	self, err := hostenv.RunningOp(deps)
	if err != nil {
		return EnvImage{}, err
	}
	opBin, err := install.FindForImage(self, transport.Platform{OS: targetOS, Arch: arch})
	if err != nil {
		return EnvImage{}, base.Failed("run: scripts/build.sh", "the worker image needs an op binary for %s/%s: %v", targetOS, arch, err)
	}
	f, opSHA256, err := install.Open(opBin)
	if err != nil {
		return EnvImage{}, base.Failed("run: scripts/build.sh", "the worker image needs an op binary for %s/%s: %v", targetOS, arch, err)
	}
	f.Close()
	eff := env.WithDefaults()
	hash := eff.ImageHash(opSHA256)
	unlock, err := projecthost.Lock(ctx, filepath.Join(deps.StateDir, "env-builds", hash+".build"))
	if err != nil {
		return EnvImage{}, base.Failed("check that "+deps.StateDir+" is writable, then run the command again", "cannot take the build lock for env %s: %v", hash, err)
	}
	defer unlock()
	built, err := eb.BuildEnv(ctx, container.EnvBuildSpec{
		Name:       key,
		Ref:        "op-env-" + key + ":" + hash,
		Hash:       hash,
		OS:         targetOS,
		Arch:       arch,
		OpBin:      opBin,
		BaseLinux:  eff.Base.Linux,
		BaseMacOS:  eff.Base.MacOS,
		Tools:      eff.Tools,
		SetupLinux: eff.Setup.Linux,
		SetupMacOS: eff.Setup.MacOS,
	})
	if err != nil {
		return EnvImage{}, hostenv.HostRuntimeError(rt, err)
	}
	return EnvImage{CPUs: eff.CPUs, Memory: eff.Memory, Image: built}, nil
}

// makeSpec picks the image, building it when the engine builds, and sets the host row and create spec.
// It runs only on a path that creates a container, so a reused host never waits for a build.
func (r *launchRun) makeSpec() error {
	if err := r.prepareImage(); err != nil {
		return err
	}
	nodeID, err := authz.NodeID(r.deps.StateDir)
	if err != nil {
		return base.Failed("check the node's authz folder", "%v", err)
	}
	r.host, r.spec = projecthost.Spec(r.plan.Project, r.plan.Dir, r.cpus, r.memory, r.image, nodeID)
	if r.image != r.rt.Name() {
		r.spec.Labels[container.TemplateLabel] = r.image // up.template carries the built ref to the driver
	}
	r.host.Container.Runtime = r.rt.Name()
	return nil
}

// prepareHost reuses the project's own host or makes it. The host row is written under the launch
// lock, before the container is created.
func (r *launchRun) prepareHost() error {
	p := r.plan.Project
	file, err := hostenv.HostLoad(r.deps)
	if err != nil {
		return err
	}
	existing, ok := file.Find(p.Host)
	if ok {
		return r.reuseHost(existing)
	}
	if _, err := r.rt.Inspect(r.ctx, p.Host); err == nil {
		return heldName(p, fmt.Sprintf("a container named %q already exists in the runtime", p.Host))
	} else if !errors.Is(err, container.ErrNotFound) {
		return hostenv.HostRuntimeError(r.rt, err)
	}
	return r.create(true)
}

// heldName is the exit 4 for a host name something else holds.
func heldName(p project.Project, what string) *base.Error {
	return &base.Error{Message: what, Hint: fmt.Sprintf("pick another name: op project set %s --host <host>", p.Name), Code: base.CodeExists}
}

// reuseHost checks that an existing host is this project's own and still matches, then readies it.
// A leftover ephemeral host with no live container is replaced.
func (r *launchRun) reuseHost(h hosts.Host) error {
	p := r.plan.Project
	if h.Kind != hosts.KindContainer || h.Container == nil || h.Container.Project != p.Name {
		return heldName(p, fmt.Sprintf("host %q is not the container host of project %q", p.Host, p.Name))
	}
	if r.rt.Name() != h.Container.RuntimeName() {
		return base.Failed("run: op container rm "+h.Name, "host %q runs on engine %s, not %s", h.Name, h.Container.RuntimeName(), r.rt.Name())
	}
	state, err := hostenv.HostOwnedState(r.ctx, r.rt, h)
	if err != nil {
		return err
	}
	c := h.Container
	if c.Lifetime == hosts.Ephemeral && state != "running" {
		if state != "missing" {
			if err := r.rt.Destroy(r.ctx, h.Name); err != nil && !errors.Is(err, container.ErrNotFound) {
				return hostenv.HostRuntimeError(r.rt, err)
			}
		}
		if err := hosts.Remove(r.deps.StateDir, h.Name); err != nil {
			return base.Failed("run: op container rm "+h.Name, "cannot drop the leftover host row %q: %v", h.Name, err)
		}
		return r.create(true)
	}
	if len(c.Mounts) != 1 || c.Mounts[0].Source != r.plan.Dir {
		return &base.Error{
			Message: fmt.Sprintf("host %q was made for another folder", h.Name),
			Hint:    "run: op container rm " + h.Name, Code: base.CodeExists,
		}
	}
	r.host = h
	if state == "missing" {
		return r.create(false)
	}
	return nil
}

// create builds the image and spec, writes the row when row is true, then creates the container.
func (r *launchRun) create(row bool) error {
	kept := r.host
	if err := r.makeSpec(); err != nil {
		return err
	}
	if !row {
		r.host = kept // a reused host keeps its recorded row
	}
	if row {
		if err := hosts.Add(r.deps.StateDir, r.host); err != nil {
			if errors.Is(err, hosts.ErrExists) {
				return heldName(r.plan.Project, fmt.Sprintf("host %q: %v", r.host.Name, err))
			}
			return base.Failed("check that "+r.deps.StateDir+" is writable, then run the command again", "cannot record host %q: %v", r.host.Name, err)
		}
		r.made.Row = true
	}
	// Set before the call: a Create that fails halfway may still have left a container.
	r.made.Ctr = true
	if err := r.rt.Create(r.ctx, r.spec); err != nil {
		return hostenv.HostRuntimeError(r.rt, err)
	}
	return nil
}

// start starts the container, waits for its node, resolves the tool and sends the start frame.
func (r *launchRun) start() (Started, error) {
	p := r.plan.Project
	state, err := hostenv.HostState(r.ctx, r.rt, r.host.Name)
	if err != nil {
		return Started{}, err
	}
	if state != "running" {
		if err := r.rt.Start(r.ctx, r.host.Name); err != nil {
			return Started{}, hostenv.HostRuntimeError(r.rt, err)
		}
	}
	conn, release, err := hostenv.HostConnect(r.ctx, r.deps, r.host, r.trace)
	if err != nil {
		return Started{}, err
	}
	defer release()
	defer conn.Close()
	// The handoff of op container up (design section 11). The key carries tag:op-worker for a project (tag:op for a node host),
	// and is ephemeral for an ephemeral project. A node already on the tailnet is
	// confirmed with no key. A machine with no op setup leaves the node off the tailnet; the failure
	// of a mint or a join fails the launch and the undo removes what it created.
	tn, err := hostjoin.HostJoinTailnet(r.ctx, r.deps, r.host, state != "running", r.trace, conn)
	if tn.Fresh && r.made.Row {
		r.made.Device = tn.DeviceID
	}
	if err != nil {
		return Started{}, err
	}
	fmt.Fprint(os.Stderr, tn.Text())
	var peer *client.Conn
	if r.o.Message != "" {
		if peer, err = r.briefRoute(tn); err != nil {
			return Started{}, err
		}
		defer peer.Close()
	}
	rec, err := resolveTool(r.ctx, conn, r.deps.StateDir, r.host, p, r.adapter)
	if err != nil {
		return Started{}, err
	}
	// After the join, before the start frame. It adds arguments to this start only; the record stays.
	mcpInfo, mcpArgs := deliverMCP(r.ctx, r.deps, r.trace, p.Name, rec.Adapter, conn)
	announceMCP(mcpInfo)
	params := session.StartParams{
		Name: r.o.SessionName, Dir: projecthost.Work,
		Tool: session.ToolSpec{Name: rec.Name, Path: rec.Path, Adapter: rec.Adapter,
			Config: r.config.Name, Env: r.config.Env, Models: r.config.Models, Files: r.config.Files,
			Args: append(append(slices.Clone(rec.Args), r.config.Args...), mcpArgs...)},
		ConfigSecrets: &r.configSecrets,
		Secrets:       r.secrets, Model: r.o.Model, Effort: r.o.Effort, TrustDir: true, BoundProject: p.Name,
	}
	if params.Model == "" {
		params.Model = r.config.Model
	}
	var res session.StartResult
	if err := conn.Call(r.ctx, "start", params, &res); err != nil {
		return Started{}, startError(r.host.Name, p, err)
	}
	if peer != nil {
		var sent session.SendResult
		if err := peer.Call(r.ctx, "send", session.SendParams{Name: res.Name, Text: r.o.Message}, &sent); err != nil {
			return Started{}, link.NodeCallError(r.host.Name, fmt.Errorf("send: %w", err))
		}
		res.MessageID, res.State = sent.MessageID, sent.StateAfter
	}
	return Started{ProjectStartResult: session.ProjectStartResult{StartResult: res, Project: p.Name}, Host: r.host.Name, MCP: mcpInfo}, nil
}

// briefRoute reaches the container's node over the tailnet, where this machine's node stamps the
// caller's verified role, and checks that role may give a session its first message. The text then
// travels as a send, never in the start frame on the pipe.
func (r *launchRun) briefRoute(tn hostjoin.HostTailnet) (*client.Conn, error) {
	if !tn.Joined {
		return nil, base.Failed("run: op setup",
			"host %q is not on the tailnet, so a verified caller cannot reach it to brief a session; nothing was started", r.host.Name)
	}
	peer, err := link.ConnectPeerWait(r.ctx, r.deps, r.host.Name, r.trace)
	if err != nil {
		return nil, err
	}
	if err := admitText(peer, r.host.Name); err != nil {
		peer.Close()
		return nil, err
	}
	return peer, nil
}

// startError words a refused start. The node's answer carries no secret value.
func startError(host string, p project.Project, err error) error {
	var perr *protocol.Error
	if errors.As(err, &perr) && perr.Code == protocol.CodeUnknownModel {
		return base.Failed("pass a model the tool accepts: op project launch "+p.Name+" --model <name>", "%s", perr.Message)
	}
	return link.NodeCallError(host, fmt.Errorf("start: %w", err))
}
