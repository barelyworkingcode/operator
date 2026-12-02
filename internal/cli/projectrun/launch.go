// Package projectrun starts a project's tool in a project container from the CLI of the machine that
// holds the project. Docker, the user's shell environment and the secret store are there, and a node
// started as a service may not see them.
package projectrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/hostjoin"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/vault"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/software"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/template"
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
	tmpl          template.Template
	rev           string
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
	if r.secrets, err = readBindings(deps, p); err != nil {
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
	if err := r.prepareTemplate(); err != nil {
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

// readBindings reads every bound secret from the store of this machine. A missing one names the
// secret and the project and stops the launch. Values stay in memory.
func readBindings(deps base.Deps, p project.Project) ([]session.Secret, error) {
	if len(p.Bindings) == 0 {
		return nil, nil
	}
	if deps.Secrets == nil {
		return nil, base.Failed("run: op secret ls", "this machine has no secret store")
	}
	out := make([]session.Secret, 0, len(p.Bindings))
	for _, b := range p.Bindings {
		v, err := deps.Secrets.Get(b.Secret)
		switch {
		case errors.Is(err, secret.ErrNotFound):
			return nil, &base.Error{
				Message: fmt.Sprintf("secret %q, bound to project %q, is not stored", b.Secret, p.Name),
				Hint:    "run: op secret add " + b.Secret, Code: base.CodeNotFound,
			}
		case err != nil:
			return nil, vault.SecretFailure(err)
		}
		out = append(out, session.Secret{Name: b.Secret, Deliver: session.DeliverEnv, Env: b.Env, Value: v})
	}
	return out, nil
}

func (r *launchRun) readConfiguration() error {
	p := r.plan.Project
	file, err := hostenv.HostLoad(r.deps)
	if err != nil {
		return err
	}
	rec := hosts.Tool{Name: p.Tool}
	if local, ok := file.Find(hosts.Local); ok {
		for _, tool := range local.Tools {
			if tool.Name == p.Tool {
				rec = tool
				break
			}
		}
	}
	rec = p.ToolWith(rec)
	r.config, err = rec.Config(p.Config)
	if err != nil {
		return &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("tool %s has no configuration %s on local", p.Tool, p.Config), Hint: "op tool ls local"}
	}
	r.configSecrets, err = session.ResolveConfigSecrets(r.deps.Secrets, p.Tool, r.config, hosts.Local)
	if err != nil {
		return link.NodeCallError(hosts.Local, err)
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

// prepareTemplate loads the project's template and builds its image when absent.
func (r *launchRun) prepareTemplate() error {
	p := r.plan.Project
	name := p.Template
	if name == "" {
		if h, ok := r.existingRow(); ok {
			name = h.Container.Template
		}
	}
	if name == "" {
		name = p.WorkerTemplate
	}
	if name == "" {
		setting, err := workers.ReadSetting(r.deps.StateDir)
		if err != nil {
			return base.Failed("fix or delete ~/.op/workers.json", "%v", err)
		}
		name = projecthost.WorkerTemplate(nil, r.plan.Dir, setting)
	}
	t, err := template.Load(r.deps.StateDir, name)
	if errors.Is(err, template.ErrNotFound) {
		return &base.Error{
			Message: fmt.Sprintf("template %q, named by project %q, does not exist", name, p.Name),
			Hint:    "run: op template create " + name, Code: base.CodeNotFound,
		}
	}
	if err != nil {
		return templateError(name, err)
	}
	arch, err := r.rt.Arch(r.ctx)
	if err != nil {
		return hostenv.HostRuntimeError(r.rt, err)
	}
	cf, err := template.Containerfile(r.deps.StateDir, t, arch)
	if err != nil {
		return templateError(name, err)
	}
	r.tmpl, r.rev = t, template.Revision(t, cf)
	r.image = template.Image(t.Name, r.rev)
	built, err := r.rt.ImageExists(r.ctx, r.image)
	if err != nil {
		return hostenv.HostRuntimeError(r.rt, err)
	}
	if built {
		return nil
	}
	return BuildImage(r.ctx, r.deps, r.rt, t, arch, r.image, "launch", func(err error) error { return templateError(t.Name, err) })
}

func templateError(name string, err error) *base.Error {
	var fe *software.FileError
	if errors.As(err, &fe) {
		return base.Failed("fix "+fe.Path+", then run the command again", "%v", err)
	}
	return base.Failed("run: op template show "+name, "%v", err)
}

// prepareHost reuses the project's own host or makes it. The host row is written under the launch
// lock, before the container is created.
func (r *launchRun) prepareHost() error {
	p := r.plan.Project
	nodeID, err := authz.NodeID(r.deps.StateDir)
	if err != nil {
		return base.Failed("check the node's authz folder", "%v", err)
	}
	r.host, r.spec = projecthost.Spec(p, r.plan.Dir, r.tmpl, r.image, r.rev, nodeID)
	r.host.Container.Runtime = r.rt.Name()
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
	if len(c.Mounts) != 1 || c.Mounts[0].Source != r.plan.Dir || c.TemplateRevision != r.rev {
		return &base.Error{
			Message: fmt.Sprintf("host %q was made for another folder or another revision of template %q", h.Name, c.Template),
			Hint:    "run: op container rm " + h.Name, Code: base.CodeExists,
		}
	}
	r.host = h
	if state == "missing" {
		return r.create(false)
	}
	return nil
}

// create writes the row when row is true, then creates the container.
func (r *launchRun) create(row bool) error {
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
	tn, err := hostjoin.HostJoinTailnet(r.ctx, r.deps, r.host, conn)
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
