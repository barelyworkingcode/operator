package session

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/agent"
	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mcp"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/template"
	"barelyworkingcode/operator/internal/term"
	"barelyworkingcode/operator/internal/tools"
	"barelyworkingcode/operator/internal/topic"
	"barelyworkingcode/operator/internal/workers"
)

type ToolSpec struct {
	Files  []hosts.ConfigFile `json:"files,omitempty"`
	Name   string             `json:"name"`
	Config string             `json:"config,omitempty"`
	Env    []string           `json:"env,omitempty"`
	// Models is where the node checks the model; the node resolves it from its own record for a tailnet caller.
	Models  *hosts.ModelSource `json:"models,omitempty"`
	Path    string             `json:"path"`
	Adapter string             `json:"adapter"`
	// Args are the launch arguments of the tool record; optional, and an older node ignores them.
	Args []string `json:"args,omitempty"`
}

type StartGit struct {
	project.Git
	Project string `json:"project"`
}

type ProjectBindings struct {
	Project  string            `json:"project"`
	Bindings []project.Binding `json:"bindings"`
}

type StartParams struct {
	Name    string   `json:"name"`
	Dir     string   `json:"dir"`
	Message string   `json:"message"`
	Tool    ToolSpec `json:"tool"`

	Secrets       []Secret      `json:"secrets,omitempty"`
	ConfigSecrets *[]Secret     `json:"config_secrets,omitempty"`
	ConfigValues  []ConfigValue `json:"config_values,omitempty"`
	StallMS       int64         `json:"stall_ms,omitempty"`
	IdleMS        int64         `json:"idle_ms,omitempty"` // optional; an older node ignores it
	Role          string        `json:"role,omitempty"`
	Model         string        `json:"model,omitempty"`       // optional; an older node ignores it
	Effort        string        `json:"effort,omitempty"`      // optional; claude, codex and agy only; an older node ignores it
	Topic         string        `json:"topic,omitempty"`       // optional; move the new session into this topic; an older node ignores it
	TopicNode     string        `json:"topic_node,omitempty"`  // optional; the node that coordinates the worker's topic, named by the op that starts a container worker over the node's own pipe
	TopicRoute    string        `json:"topic_route,omitempty"` // optional; the topic whose container a container worker joins; a routing key only; an older node ignores it

	TrustDir bool `json:"trust_dir,omitempty"` // optional; an older node ignores it
	Terminal bool `json:"terminal,omitempty"`  // optional; an older node ignores it

	// BoundProject names the project whose bindings Secrets are: they are used as given and the held
	// set is neither read nor replaced. A container node, which holds no projects.json, gets its
	// session this way. Refused from a tailnet carrier.
	BoundProject string `json:"bound_project,omitempty"`
	// ProjectBindings names a project and its env bindings (names only, no values) for a host-mode
	// peer start from this node's chief; values come from the node's pulled copy.
	ProjectBindings *ProjectBindings `json:"project_bindings,omitempty"`
	// WorkerProject selects worker mode for a local start without binding project secrets.
	WorkerProject string `json:"worker_project,omitempty"`
	// MCPProject names the project whose MCP grants this node delivers to the session. Only a caller
	// project.start allows is honoured; others are ignored.
	MCPProject     string    `json:"mcp_project,omitempty"`
	Git            *StartGit `json:"git,omitempty"`
	Workers        string    `json:"workers,omitempty"`
	WorkerTemplate string    `json:"worker_template,omitempty"`
	// WorkerTemplateDef is the sender's document for WorkerTemplate; the node uses it in memory and stores nothing.
	WorkerTemplateDef *template.Template `json:"worker_template_def,omitempty"`
	TailnetKey        string             `json:"tailnet_key,omitempty"` // a single-use join key the initiating node minted for this container start

	// Agent is the snapshot the starting node resolved. The node verifies it and never reads its own
	// store for it.
	Agent *agent.Snapshot `json:"agent,omitempty"`

	managedCheckout bool
	project         string
	projectStart    bool
	mcpProject      string
	topicReplyNode  string
	topicLead       string
	leadOf          string   // set only by startLead; no JSON tag, so a start caller cannot make a chief a lead
	warnings        []string // set only by startWith: what the start answers in StartResult.Warnings
	boundTopic      string   // set only by startWith before launch, so the harness starts knowing it is bound; no JSON tag
	startedBy       string   // set only by startWith, from the verified caller of a terminal start; no JSON tag
}

type StartResult struct {
	Host      string `json:"host,omitempty"`
	Name      string `json:"name"`
	SessionID string `json:"session_id"`
	State     State  `json:"state"`
	Reason    string `json:"reason"`
	Dir       string `json:"dir"`
	Title     string `json:"title"`
	MessageID string `json:"message_id,omitempty"`
	// Warnings are what the start went on without, such as a model it could not check.
	Warnings []string `json:"warnings,omitempty"`

	Container *WorkerContainer `json:"container,omitempty"`
	MCP       *mcp.LaunchInfo  `json:"mcp,omitempty"`
}

type WorkerContainer struct {
	Name    string        `json:"name"`
	Image   string        `json:"image"`
	Runtime string        `json:"runtime"`
	Mounts  []WorkerMount `json:"mounts"`
}

type WorkerMount struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"read_only"`
}

// TerminalStartResult is the answer of a start of a terminal tool: it has no title and no first message.
type TerminalStartResult struct {
	Name      string `json:"name"`
	SessionID string `json:"session_id"`
	State     State  `json:"state"`
	Reason    string `json:"reason"`
	Dir       string `json:"dir"`
}

type StopParams struct {
	Name string `json:"name"`
	// OwnerStop is set by the page relay for the passkey-signed owner; the node honours it only from the page channel.
	OwnerStop bool `json:"owner_stop,omitempty"`
}

type StopResult struct {
	Name    string `json:"name"`
	State   State  `json:"state"`
	Reason  string `json:"reason"`
	Changed bool   `json:"changed"`
}

func (m *Manager) Register(srv *serve.Server) {
	srv.SetRoles(m.callerRole)
	srv.SetTokens(m.SessionOfToken)
	srv.AddNodeRoles(m.nodeRoles)
	srv.Handle("start", m.gated(m.audited("start", m.start)))
	srv.Handle("tools", m.tools)
	srv.Handle("tool.config.put", m.toolConfigPut)
	srv.Handle("tool.config.rm", m.toolConfigRm)
	srv.Handle("tool.config.default", m.toolConfigDefault)
	srv.Handle("project.ls", m.projectLs)
	srv.Handle("project.put", m.projectPut)
	srv.Handle("project.rm", m.projectRm)
	srv.Handle("project.start", m.gated(m.projectStart))
	srv.Handle("project.plan", m.gated(m.projectPlan))
	srv.Handle("stop", m.audited("stop", m.stop))
	srv.Handle("cancel", m.cancel)
	srv.Handle("resume", m.gated(m.audited("resume", m.resume)))
	srv.Handle("kill", m.audited("kill", m.kill))
	srv.Handle("clear", m.clear)
	srv.Handle("ps", m.ps)
	srv.Handle("peek", m.peek)
	srv.Handle("transcript", m.transcript)
	srv.Handle("image", m.image)
	srv.Handle("asset", m.asset)
	srv.Handle("assets", m.assets)
	srv.Handle("send", m.sendMarking)
	srv.Handle("waiting.set", m.setWaiting)
	srv.Handle("slash", m.audited("slash", m.slash))
	srv.Handle("stats", m.stats)
	srv.Handle("trace", m.trace)
	srv.Handle("note", m.note)
	srv.Handle("rename", m.rename)
	srv.Handle("ask", m.ask)
	srv.Handle("questions", m.questions)
	srv.Handle("answer", m.answer)
	srv.Handle("goal.add", m.goalAdd)
	srv.Handle("goal.ls", m.goalLs)
	srv.Handle("goal.done", m.goalDone)
	srv.Handle("goal.rm", m.goalRm)
	m.registerTopic(srv)
	srv.HandleStream("watch", m.watch)
	srv.HandleStream("wait", m.wait)
	srv.HandleStream("events", m.events)
	srv.HandleStream("changes", m.changes)
	srv.HandleStream("logs", m.logs)
	srv.HandleBytes("attach", m.attach)
	srv.HandleBytes("terminal", m.terminal)
	m.registerPairs(srv)
}

func badParams(format string, a ...any) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf(format, a...), Hint: "see docs/PROTOCOL.md"}
}

func (m *Manager) start(ctx context.Context, req serve.Request) (any, error) {
	if err := checkConfigSecretPresence(req.Caller, req.Params); err != nil {
		return nil, err
	}
	var p StartParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, badParams(`start params are {"name", "dir", "message", "tool": {"name", "path", "adapter"}}`)
	}
	if authz.Allows(req.Caller, "project.start") {
		p.mcpProject = p.MCPProject
	}
	if p.WorkerProject != "" {
		if req.Caller.Carrier != "pipe" {
			return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "worker_project is only available to a local start"}
		}
		if _, err := m.loadProject(p.WorkerProject); err != nil {
			return nil, err
		}
	}
	if p.BoundProject != "" {
		if err := checkBoundProject(req.Caller, p); err != nil {
			return nil, err
		}
		p.project = p.BoundProject
		return m.startWith(ctx, req.Caller, req.Trace, p, true)
	}
	if p.ProjectBindings != nil {
		if err := m.applyProjectBindings(req.Caller, &p); err != nil {
			return nil, err
		}
		return m.startWith(ctx, req.Caller, req.Trace, p, true)
	}
	return m.startWith(ctx, req.Caller, req.Trace, p, false)
}

func (m *Manager) applyProjectBindings(caller protocol.Caller, p *StartParams) error {
	if p.ConfigValues != nil {
		return badParams("config_values cannot accompany project_bindings")
	}
	pb := p.ProjectBindings
	chief, pinned, err := chiefpin.Pinned(filepath.Dir(m.root))
	if err != nil {
		return &protocol.Error{Code: protocol.CodeFailed, Message: "cannot check chief pin: " + err.Error()}
	}
	if !caller.Remote() || !pinned || chief == "" || caller.Device != "op-"+chief {
		return &protocol.Error{
			Code:    protocol.CodeForbidden,
			Message: fmt.Sprintf("project %q bindings are accepted only from this node's chief", pb.Project),
			Hint:    "start from this node's chief, or join this node to that chief's tailnet",
		}
	}
	proj, err := m.loadProject(pb.Project)
	if err != nil {
		return err
	}
	for _, b := range pb.Bindings {
		if !slices.Contains(proj.Bindings, b) {
			return &protocol.Error{
				Code:    protocol.CodeBadParams,
				Message: fmt.Sprintf("binding %q -> %s is not in this node's copy of project %q", b.Secret, b.Env, proj.Name),
				Hint:    "run on the chief: op node sync " + m.nodeName(),
			}
		}
	}
	secrets, err := m.projectSecrets(project.Project{Name: proj.Name, Bindings: pb.Bindings})
	if err != nil {
		return err
	}
	if err := checkSecrets(secrets); err != nil {
		return err
	}
	p.Secrets = secrets
	p.project = proj.Name
	return nil
}

// checkBoundProject clears a start that carries a project's bindings. A tailnet peer never names
// a project: its secrets would reach a session without the node's own check of the project.
func checkBoundProject(caller protocol.Caller, p StartParams) error {
	if caller.Carrier == protocol.CarrierTailnet {
		return &protocol.Error{Code: protocol.CodeForbidden, Message: "a start for a project is not served over the tailnet", Hint: "run on that machine: op project launch " + p.BoundProject}
	}
	if err := project.ValidName(p.BoundProject); err != nil {
		return badParams("bound_project: %v", err)
	}
	for _, sec := range p.Secrets {
		if sec.Deliver != DeliverEnv {
			return badParams("a secret of a project start must be delivered by environment variable; %q is not", sec.Name)
		}
	}
	return nil
}

// startWith is a start after its params are read. With bound true, p.Secrets are the project's own
// bindings: they are used as given, and the node's held set is neither read nor replaced.
func (m *Manager) startWith(ctx context.Context, caller protocol.Caller, trace string, p StartParams, bound bool) (any, error) {
	switch p.Workers {
	case "":
	case string(workers.Container), string(workers.VM):
		if p.Git == nil {
			return nil, badParams("workers needs a git source")
		}
		p.Dir = ""
	default:
		return nil, badParams("workers %q is not container or vm", p.Workers)
	}
	if p.WorkerTemplate != "" {
		if p.Workers == "" {
			return nil, badParams("worker_template needs workers set to container or vm")
		}
		if err := template.ValidName(p.WorkerTemplate); err != nil {
			return nil, badParams("worker_template: %v", err)
		}
	}
	if def := p.WorkerTemplateDef; def != nil {
		if p.WorkerTemplate == "" {
			return nil, badParams("worker_template_def needs worker_template")
		}
		if def.Name != p.WorkerTemplate {
			return nil, badParams("worker_template_def is %q, not worker_template %q", def.Name, p.WorkerTemplate)
		}
		if err := def.Validate(); err != nil {
			return nil, badParams("worker_template_def: %v", err)
		}
	}
	if err := checkConfigSecrets(p.ConfigSecrets); err != nil {
		return nil, err
	}
	if p.Terminal && p.Message != "" {
		return nil, badParams("terminal start takes no first message")
	}
	p.Role = NormalizeRole(p.Role)
	if p.TopicRoute != "" && !topic.ValidID(p.TopicRoute) {
		return nil, badParams("topic_route %q is not a topic id", p.TopicRoute)
	}
	if err := m.checkLeadStart(caller, p); err != nil {
		return nil, err
	}
	if p.Role == SessionRoleChief && p.leadOf == "" {
		if perr := m.chiefNodeRefusal(ctx); perr != nil {
			return nil, perr
		}
	}
	if p.Tool.Config != "" {
		if err := ValidName(p.Tool.Config); err != nil {
			return nil, badParams("invalid configuration name: %v", err)
		}
	}

	if strings.HasPrefix(p.Dir, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "cannot find the node's home folder: " + err.Error(), Hint: "pass an absolute --dir"}
		}
		dir, err := project.ExpandDir(home, p.Dir)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("dir %q: %v", p.Dir, err), Hint: "only ~ and ~/ are expanded"}
		}
		p.Dir = dir
	}
	if p.ConfigValues != nil || p.Tool.Name == "shell" || p.Tool.Path == "" || caller.Remote() {
		rec, err := m.resolveStartTool(p.Tool.Name, p.Tool.Config, p.Dir, cmp.Or(p.project, p.WorkerProject), p.Workers, p.Role)
		if err != nil {
			return nil, err
		}
		spec, model, err := configuredTool(rec, p.Tool.Config, m.nodeName())
		if err != nil {
			return nil, err
		}
		p.Tool = spec
		if p.Model == "" {
			p.Model = model
		}
	}
	if p.ConfigValues != nil || (p.ConfigSecrets == nil && p.Tool.Config != "") {
		secrets, err := m.resolveConfigSecrets(caller, p.Tool.Name, p.Tool.Config, cmp.Or(p.project, p.WorkerProject, p.BoundProject), p.ConfigValues, p.ConfigSecrets)
		if err != nil {
			return nil, err
		}
		p.ConfigSecrets = &secrets
	}
	if err := (hosts.ToolConfig{Name: p.Tool.Name, Env: p.Tool.Env, Files: p.Tool.Files}).Validate(); err != nil {
		return nil, badParams("invalid tool environment: %v", err)
	}
	if len(p.Tool.Files) > 0 && p.Tool.Adapter != "pi-rpc" {
		return nil, badParams("--file needs a pi tool")
	}
	if err := p.checkModel(ctx); err != nil {
		return nil, err
	}
	if p.Git != nil {
		if err := checkSecrets(p.Secrets); err != nil {
			return nil, err
		}
		if err := p.Git.Validate(); err != nil {
			return nil, projectErr(err)
		}
		if err := m.admitBrief(caller, p, trace); err != nil {
			return nil, err
		}
		name := p.Git.Project
		if err := project.ValidName(name); err != nil {
			return nil, badParams("%v", err)
		}
		contained := false
		if p.Role != SessionRoleChief || p.Workers != "" {
			mode, _, err := m.startWorkerMode(p.Dir, cmp.Or(p.project, p.WorkerProject), p.Workers)
			if err != nil {
				return nil, err
			}
			contained = mode.Contained()
		}
		nodeMode, _ := workers.Read(filepath.Dir(m.root))
		if !contained && nodeMode.Contained() {
			return nil, &protocol.Error{
				Code:    protocol.CodeFailed,
				Message: "this node runs workers in containers/VMs; a git project start clones inside a worker",
				Hint:    "start it as a worker",
			}
		}
		if !contained {
			dir, managed, cloned, err := projectCheckout(ctx, filepath.Dir(m.root), name, p.Dir, p.Git.Git, p.Secrets)
			if err != nil {
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("Git checkout %q: %v", name, err),
					Hint: "check the Git URL, branch and GH_TOKEN binding"}
			}
			if cloned && os.Getenv("OP_CONTAINER") == "1" {
				if err := configureGuestClone(ctx, dir); err != nil {
					return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("Git checkout %q: %v", name, err)}
				}
			}
			p.Dir, p.managedCheckout = dir, managed
		}
	}
	var (
		mode            workers.Mode
		decidingProject string
	)
	if p.Role != SessionRoleChief || p.Workers != "" {
		var err error
		mode, decidingProject, err = m.startWorkerMode(p.Dir, cmp.Or(p.project, p.WorkerProject), p.Workers)
		if err != nil {
			return nil, err
		}
	}
	if !mode.Contained() {
		p.TailnetKey = ""
	}
	a, err := checkStart(p, mode.Contained())
	if err != nil {
		return nil, err
	}
	var launchMCP *mcp.LaunchInfo
	grantProject := p.mcpProject
	if p.projectStart {
		grantProject = p.project
	}
	if grantProject != "" && !mode.Contained() && os.Getenv("OP_CONTAINER") != "1" {
		servers, err := mcp.GrantedMCPs(filepath.Dir(m.root), grantProject)
		if err != nil {
			launchMCP = &mcp.LaunchInfo{State: mcp.LaunchSkipped, Note: "cannot read this node's MCP grants"}
		} else if len(servers) > 0 {
			slices.Sort(servers)
			servers = slices.Compact(servers)
			launchMCP = &mcp.LaunchInfo{State: mcp.LaunchSkipped, Servers: servers}
			if op, err := os.Executable(); err != nil {
				launchMCP.Note = "cannot find this node's op executable"
			} else if args, ok := adapter.MCPArgs(p.Tool.Adapter, op, servers); !ok {
				launchMCP.Note = "the " + strings.TrimSuffix(p.Tool.Adapter, "-rpc") + " adapter cannot take MCP servers"
			} else {
				p.Tool.Args = append(p.Tool.Args, args...)
				launchMCP.State = mcp.LaunchDelivered
			}
		}
	}
	if err := m.claimName(ctx, &p); err != nil {
		return nil, err
	}
	if p.Role != SessionRoleChief || p.Workers != "" {
		// A chief shell runs only on a host node, with no container request.
		if adapter.IsTerminal(a) && mode == workers.Host {
			p.startedBy = m.chiefStarter(caller)
		}
		if mode.Contained() {
			if p.Role != SessionRoleChief && m.workerStarter != nil {
				return m.startContainerWorker(ctx, caller, trace, p, a, bound, mode)
			}
			if decidingProject != "" {
				return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "project " + decidingProject + " runs workers in containers",
					Hint: "start the worker on that node, or run on the chief: op node set <name|local> --isolation host"}
			}
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node runs workers in containers", Hint: "start the worker on that node, or run on the chief: op node set <name|local> --isolation host"}
		}
	}
	if err := m.admitBrief(caller, p, trace); err != nil {
		return nil, err
	}
	if err := checkAgentStart(p, a); err != nil {
		return nil, err
	}
	startTopic, err := m.startTopic(caller, p)
	if err != nil {
		return nil, err
	}
	if startTopic == "" {
		startTopic = m.openStartTopic(caller, p.Role)
	}
	if _, closing := closingTopics.Load(closingKey(m, startTopic)); startTopic != "" && closing {
		return nil, topicClosingError(startTopic)
	}
	p.boundTopic = startTopic
	if p.Effort != "" {
		// Appended last so it wins over an --effort in the record, as the local flag does.
		effortArgs := adapter.EffortArgs(a, p.Effort)
		if effortArgs == nil || !slices.Contains(a.Caps().EffortLevels, p.Effort) {
			return nil, badParams("effort %q is not a level of tool %q", p.Effort, p.Tool.Name)
		}
		p.Tool.Args = append(slices.Clone(p.Tool.Args), effortArgs...)
	}
	if adapter.IsTerminal(a) && len(configSecretValues(p.ConfigSecrets)) > 0 {
		return nil, badParams("a terminal tool takes no secret")
	}
	if bound && len(p.Secrets) > 0 && adapter.IsTerminal(a) {
		return nil, badParams("tool %q is a terminal tool and takes no project bindings", p.Tool.Name)
	}
	if adapter.IsTerminal(a) {
		if err := checkTerminalStart(p); err != nil {
			return nil, err
		}
	}
	if err := checkSecrets(p.Secrets); err != nil {
		return nil, err
	}
	switch {
	case bound:
	case adapter.IsTerminal(a):
		p.Secrets = nil // a terminal tool gets no bound secrets, and its start leaves the held set alone
	default:
		p.Secrets = m.launchSecrets(caller, p.Secrets)
	}
	p.Secrets, err = mergeConfigSecrets(p.Secrets, configSecretValues(p.ConfigSecrets))
	if err != nil {
		return nil, err
	}
	if p.TrustDir {
		m.trustStartDir(&p, a, trace)
	}
	if caller.Remote() && caller.Privileged() {
		p.topicReplyNode = caller.Node
		p.topicLead = caller.Session
	} else if caller.Carrier == "pipe" && caller.Role != protocol.RoleWorker && protocol.ValidSessionName(p.TopicNode) {
		// The start of a container worker reaches its node over the pipe, where the node proves no role: the caller
		// is the terminal caller there. The coordinator that asked is named in the frame. It is a claim, and only that node,
		// proved over the tailnet, may bind the worker, as topic.bind reads the coordinator from the proved caller.
		// A worker's own start never names one.
		p.topicReplyNode = p.TopicNode
	}
	release := func() {}
	if m.slotGate != nil && p.Role != SessionRoleChief {
		release, err = m.slotGate.Admit(ctx)
		if err != nil {
			return nil, err
		}
	}
	rec, run, err := m.launch(ctx, p, a)
	release()
	if err != nil {
		return nil, err
	}
	startLog := fmt.Sprintf("session %s started", rec.Name())
	m.log(rec.Name(), "session.start", "info", startLog, trace, nil)
	m.logSecrets(rec.Name(), p.Secrets, trace)
	if startTopic != "" {
		if err := m.bind(rec, startTopic); err != nil {
			// A close can begin after the early check: the worker is already launched, so it must not keep the topic.
			if uerr := rec.updateMeta(func(mt *Meta) { mt.Topic = "" }); uerr != nil {
				m.log(rec.Name(), "topic.unbind", "error", "cannot unbind "+rec.Name()+" from "+startTopic, "", uerr)
			}
			return nil, &protocol.Error{
				Code:    protocol.CodeFailed,
				Message: fmt.Sprintf("session %s started but did not join topic %s: %v", rec.Name(), startTopic, err),
				Hint:    "run: op send local/" + rec.Name() + " --topic " + startTopic + " \"…\"",
			}
		}
	}

	res := StartResult{Name: rec.Name(), SessionID: rec.Meta().SessionID, Dir: p.Dir, Warnings: p.warnings, MCP: launchMCP}
	if adapter.IsTerminal(a) {
		st := rec.Status()
		if launchMCP != nil {
			res.State, res.Reason = st.State, st.Reason
			return res, nil
		}
		return TerminalStartResult{Name: rec.Name(), SessionID: rec.Meta().SessionID, State: st.State, Reason: st.Reason, Dir: p.Dir}, nil
	}
	if p.Terminal {
		st := rec.Status()
		res.State, res.Reason, res.Title = st.State, st.Reason, st.Title
		return res, nil
	}
	if p.Message == "" {
		_, err := rec.UpdateIf(func(s Status) bool { return s.State == Starting },
			Event{Kind: EventState, State: Idle, Reason: "ready", Trace: trace},
			func(s *Status) { s.State, s.Reason = Idle, "ready" })
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "run: op stop " + rec.Name()}
		}
		rested(run)
		st := rec.Status()
		res.State, res.Reason, res.Title = st.State, st.Reason, st.Title
		return res, nil
	}
	var probe <-chan string
	if pr, ok := run.(modelProber); ok && p.Model != "" {
		probe = pr.FirstOutput()
	}
	msg, err := rec.enqueueAs(p.Message, nil, caller, m.authorityOf(caller), trace, "", startTopic)
	if err == nil {
		_, err = run.Deliver(ctx, msg)
	}
	if err != nil {
		return nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: fmt.Sprintf("session %s started but its first message was not delivered: %v", rec.Name(), err),
			Hint:    "run: op stop " + rec.Name(),
		}
	}
	m.logSend(rec.Name(), msg.ID, trace)
	m.afterDeliver(rec, msg, caller, rec.Name())
	if startTopic != "" {
		if s, on := m.topics(); on {
			m.touchTopic(s, startTopic, rec)
		}
	}
	if probe != nil {
		if err := m.checkModelAccepted(ctx, rec, run, probe, trace); err != nil {
			return nil, err
		}
	}
	st := rec.Status()
	res.State, res.Reason, res.Title, res.MessageID = Busy, "message", st.Title, msg.ID
	if st.State != Busy && st.State != Starting {
		res.State, res.Reason = st.State, st.Reason
	}
	return res, nil
}

// trustStartDir marks the folder a caller named with --dir trusted. A failure only warns.
func (m *Manager) trustStartDir(p *StartParams, a adapter.Adapter, trace string) {
	if t, ok := a.(adapter.Truster); ok {
		if err := t.TrustDir(p.Dir); err != nil {
			m.log(p.Name, "session.start", "warn", "cannot mark "+p.Dir+" trusted", trace, err)
		}
	}
}

func (m *Manager) startWorkerMode(dir, projectName, requested string) (workers.Mode, string, error) {
	home, _ := os.UserHomeDir()
	mode, decidingProject, err := workers.ResolveProject(filepath.Dir(m.root), home, dir, projectName)
	if err != nil {
		return "", "", &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "on the chief: op node set <name> --isolation host|container|vm --offers container=<engine>"}
	}
	if requested != "" {
		if reqMode := workers.Mode(requested); reqMode.Stronger(mode) {
			mode = reqMode
		}
	}
	return mode, decidingProject, nil
}

// resolveStartTool returns this node's record of tool, or a built-in tool's adapter with no path
// when the start runs contained without a named configuration: the worker image holds the tool.
func (m *Manager) resolveStartTool(tool, config, dir, projectName, requestedWorkers, role string) (hosts.Tool, error) {
	rec, err := m.recordedToolFor(tool, config, projectName)
	if err == nil {
		return rec, nil
	}
	var perr *protocol.Error
	if config != "" || !errors.As(err, &perr) || perr.Code != protocol.CodeNotFound {
		return hosts.Tool{}, err
	}
	known, ok := tools.Lookup(tool)
	if !ok || (role == SessionRoleChief && requestedWorkers == "") {
		return hosts.Tool{}, err
	}
	if mode, _, modeErr := m.startWorkerMode(dir, projectName, requestedWorkers); modeErr == nil && mode.Contained() {
		return hosts.Tool{Name: tool, Adapter: known.Adapter}, nil
	}
	return hosts.Tool{}, err
}

var shellCommand = serve.ShellCommand

// recordedTool is this node's own host record of a tool, for a caller that names no path: a peer
// starts a session without knowing where the tool lives here, or what adapter and arguments it has.
func (m *Manager) recordedTool(tool, config string) (hosts.Tool, error) {
	return m.recordedToolFor(tool, config, "")
}

func (m *Manager) recordedToolFor(tool, config, projectName string) (hosts.Tool, error) {
	if tool == "shell" {
		shell, args := shellCommand()
		if shell == "" {
			return hosts.Tool{}, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("shell is not available on %s", m.nodeName())}
		}
		return hosts.Tool{Name: "shell", Adapter: "terminal", Path: shell, Args: args}, nil
	}
	stateDir := filepath.Dir(m.root)
	file, err := hosts.Load(stateDir)
	if err != nil {
		return hosts.Tool{}, failed(err)
	}
	if h, ok := file.Find(hosts.Local); ok {
		for _, t := range h.Tools {
			if t.Name == tool {
				if projectName != "" {
					if pf, perr := project.Load(stateDir); perr == nil {
						if proj, ok := pf.Find(projectName); ok {
							t = proj.ToolWith(t)
						}
					}
				}
				if _, err := t.Config(config); err != nil {
					return hosts.Tool{}, configNotFound(tool, config, m.nodeName())
				}
				return t, nil
			}
		}
	}
	if err := chiefpin.Waiting(filepath.Dir(m.root)); err != nil {
		return hosts.Tool{}, err
	}
	return hosts.Tool{}, &protocol.Error{
		Code: protocol.CodeNotFound, Message: fmt.Sprintf("tool %s is not installed on %s", tool, m.nodeName()),
		Hint: "op tool add local " + tool + adapterHint(tool),
	}
}

func configuredTool(rec hosts.Tool, name, node string) (ToolSpec, string, error) {
	config, err := rec.Config(name)
	if err != nil {
		return ToolSpec{}, "", configNotFound(rec.Name, name, node)
	}
	return ToolSpec{Name: rec.Name, Path: rec.Path, Adapter: rec.Adapter, Args: append(slices.Clone(rec.Args), config.Args...), Config: config.Name, Env: config.Env, Files: config.Files, Models: config.Models}, config.Model, nil
}

// checkTerminalStart refuses what a terminal tool has no use for: it takes no first message, model, stall limit or operator role.
func checkTerminalStart(p StartParams) error {
	switch {
	case p.Message != "":
		return badTerminalStart("a terminal tool takes no first message", "start it without one, then attach: op attach local/<name>")
	case p.Model != "":
		return badTerminalStart("a terminal tool takes no --model", "put the model in the tool's arguments: op tool add <host> <tool> --adapter terminal --arg <arg>")
	case p.StallMS != 0:
		return badTerminalStart("a terminal tool takes no --stall", "a terminal session never stalls: leave out --stall")
	case p.IdleMS != 0:
		return badTerminalStart("a terminal tool takes no --idle", "a terminal session gets no idle notice: leave out --idle")
	case p.Role == SessionRoleChief:
		return badTerminalStart("a terminal tool cannot run with --role chief", "leave out --role: a terminal session is a worker")
	}
	return nil
}

func badTerminalStart(msg, hint string) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeBadParams, Message: msg, Hint: hint}
}

func checkStart(p StartParams, contained bool) (adapter.Adapter, error) {
	if err := ValidName(p.Tool.Name); err != nil {
		return nil, badParams("tool name %q is not a command name", p.Tool.Name)
	}
	if p.Name != "" {
		if perr := reservedName(p.Name, p.Role); perr != nil {
			return nil, perr
		}
		if err := ValidName(p.Name); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("session name %q is not valid", p.Name), Hint: err.Error()}
		}
		if err := checkNewNameLen(p.Name); err != nil {
			return nil, err
		}
	}
	if p.Role != "" && p.Role != SessionRoleChief && p.Role != SessionRoleWorker {
		return nil, badParams("role is chief or worker")
	}
	if err := ValidModel(p.Model); err != nil {
		return nil, badParams("%v", err)
	}
	if p.StallMS != 0 && p.StallMS < MinStall.Milliseconds() {
		return nil, badParams("stall_ms is below %d", MinStall.Milliseconds())
	}
	if p.IdleMS != 0 && p.IdleMS < minWatchTime.Milliseconds() {
		return nil, badParams("idle_ms is below %d", minWatchTime.Milliseconds())
	}
	if p.StallMS > math.MaxInt64/int64(time.Millisecond) {
		return nil, badParams("stall_ms is above %d", int64(math.MaxInt64/int64(time.Millisecond)))
	}
	remoteGit := contained && p.Git != nil
	if (!remoteGit && !filepath.IsAbs(p.Dir)) || ((!contained || p.Tool.Path != "") && !filepath.IsAbs(p.Tool.Path)) {
		return nil, badParams("dir and tool.path are absolute paths")
	}
	a, ok := adapter.Lookup(p.Tool.Adapter)
	if !ok {
		return nil, badParams("no adapter %q", p.Tool.Adapter)
	}
	if !remoteGit {
		if fi, err := os.Stat(p.Dir); err != nil || !fi.IsDir() {
			return nil, &protocol.Error{
				Code: protocol.CodeNotFound, Message: fmt.Sprintf("%s is not a folder", p.Dir),
				Hint: "pass --dir with a folder that exists",
			}
		}
	}
	return a, nil
}

// launch makes the folder and starts the harness under one lock, so the name stays taken and a
// node that is shutting down never gains a session it will not end.
func (m *Manager) launch(ctx context.Context, p StartParams, a adapter.Adapter) (*Record, Running, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return nil, nil, &protocol.Error{Code: protocol.CodeFailed, Message: "the node is shutting down", Hint: "run the command again"}
	}
	if p.Role == SessionRoleChief && p.leadOf == "" {
		if holder := m.liveChiefLocked(); holder != nil {
			return nil, nil, chiefHeld(holder, nil)
		}
	}
	if err := m.loadSeq(); err != nil {
		return nil, nil, failed(err)
	}
	id, err := newSessionID()
	if err != nil {
		return nil, nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
	}
	rec, err := m.create(p, a, id)
	if err != nil {
		return nil, nil, err
	}
	if p.Agent != nil {
		if err := writeAgent(rec.Dir(), *p.Agent); err != nil {
			_ = os.RemoveAll(rec.Dir())
			return nil, nil, failed(err)
		}
	}
	var run Running
	if adapter.IsTerminal(a) || p.Terminal {
		run, err = m.runner.StartTerminal(ctx, rec, a, TerminalSpec{Size: term.Size{Cols: defaultCols, Rows: defaultRows}, Ring: terminalRing}, p.Secrets)
	} else {
		run, err = m.runner.Start(ctx, rec, a, false, p.Secrets)
	}
	if err != nil {
		_ = os.RemoveAll(rec.Dir())
		m.log(rec.Name(), "session.start", "error", "session "+rec.Name()+" did not start", "", err)
		var perr *protocol.Error
		if errors.As(err, &perr) {
			return nil, nil, perr
		}
		return nil, nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: fmt.Sprintf("cannot start %s: %v", p.Tool.Path, err),
			Hint:    fmt.Sprintf("run: op tool add local %s --path <path>", p.Tool.Name),
		}
	}
	if e := m.add(rec, run); len(p.Secrets) > 0 {
		e.secrets = p.Secrets[:len(p.Secrets)-len(configSecretValues(p.ConfigSecrets))]
		e.configSecrets = configSecretValues(p.ConfigSecrets)
	}
	if tp, ok := run.(Terminal); ok {
		if err := m.runTerminal(ctx, rec, tp, !adapter.IsTerminal(a)); err != nil {
			return nil, nil, err
		}
	}
	return rec, run, nil
}

// runTerminal moves a started terminal session to running (or attached for a dual-view tool), then watches for the tool's exit.
// The state is written first, so a tool that exits at once is not overwritten.
func (m *Manager) runTerminal(ctx context.Context, rec *Record, tp Terminal, dualView bool) error {
	state := StateRunning
	if dualView {
		state = Attached
	}
	_, err := rec.UpdateIf(func(s Status) bool { return s.State == Starting },
		Event{Kind: EventState, State: state, Reason: "ready"},
		func(s *Status) {
			s.State, s.Reason = state, "ready"
			if dualView {
				s.TerminalRan = true
			}
		})
	if err != nil {
		_ = tp.Stop(context.WithoutCancel(ctx), "stopped")
		return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "run: op stop " + rec.Name()}
	}
	if dualView {
		if err := rec.markConversationUsed(); err != nil {
			m.log(rec.Name(), "session.start", "error", "cannot record the conversation of "+rec.Name(), "", err)
		}
	}
	go m.exitWatch(rec, tp, "")
	return nil
}

// create writes the folder; without a name it takes the next free "<tool>-<n>".
func (m *Manager) create(p StartParams, a adapter.Adapter, sessionID string) (*Record, error) {
	guid, err := authz.NewGUID()
	if err != nil {
		return nil, failed(err)
	}
	meta := Meta{
		GUID: guid, TopicReplyNode: p.topicReplyNode, Lead: p.topicLead,
		Name: p.Name, Tool: p.Tool.Name, Adapter: a.Name(), Path: p.Tool.Path, Dir: p.Dir,
		SessionID: sessionID, CreatedAt: time.Now().UTC(), OpVersion: buildinfo.Version,
		Config: p.Tool.Config, Env: p.Tool.Env, ConfigFiles: p.Tool.Files, Role: roleOrWorker(p.Role), Args: p.Tool.Args, Model: p.Model, Project: p.project, LeadOf: p.leadOf, Topic: p.boundTopic, StartedBy: p.startedBy,
		ProjectStart: p.projectStart, MCPProject: p.mcpProject,
	}
	if p.StallMS != 0 {
		meta.Stall = &StallLimits{ToolRunningMS: p.StallMS, NoOutputMS: p.StallMS}
	}
	if p.IdleMS != 0 {
		d := time.Duration(p.IdleMS) * time.Millisecond
		meta.IdleNotice = &d
	}
	meta.Argv, _ = a.Command(adapter.Launch{Path: p.Tool.Path, Dir: p.Dir, SessionID: sessionID, Args: p.Tool.Args, Model: p.Model, Terminal: p.Terminal})

	if p.Name != "" {
		rec, err := createRecord(m.root, meta, meta.CreatedAt, m.seq)
		if errors.Is(err, ErrExists) {
			return nil, &protocol.Error{
				Code: protocol.CodeExists, Message: fmt.Sprintf("session %q already exists", p.Name), Hint: "run: op ps",
			}
		}
		return rec, failed(err)
	}
	used, err := m.folderNames()
	if err != nil {
		return nil, failed(err)
	}
	counted, err := readCounters(m.root)
	if err != nil {
		return nil, failed(err)
	}
	for range 100 {
		meta.Name = autoName(p.Tool.Name, used, counted.Names[p.Tool.Name])
		// The counter moves before the folder exists, so a crash between the two skips a number
		// and never reuses one.
		n, _ := strconv.Atoi(strings.TrimPrefix(meta.Name, p.Tool.Name+"-"))
		if err := counted.issue(m.root, p.Tool.Name, n); err != nil {
			return nil, failed(err)
		}
		rec, err := createRecord(m.root, meta, meta.CreatedAt, m.seq)
		if errors.Is(err, ErrExists) {
			used = append(used, meta.Name)
			continue
		}
		return rec, failed(err)
	}
	return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "no free session name", Hint: "pass --name"}
}

func failed(err error) error {
	if err == nil {
		return nil
	}
	var managed *chiefpin.ManagedError
	if errors.As(err, &managed) {
		return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "run it on " + managed.Chief}
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "check the disk and the permissions of ~/.op/sessions"}
}

func newSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("make a session id: %w", err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func (m *Manager) stop(ctx context.Context, req serve.Request) (any, error) {
	var p StopParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`stop params are {"name"}`)
	}
	return m.stopSession(ctx, p.Name, req.Trace)
}

// stopSession is the body of stop, which /stop shares. An ended session is not an error.
func (m *Manager) stopSession(ctx context.Context, name, trace string) (StopResult, error) {
	rec, run, err := m.Lookup(name)
	if err != nil {
		return StopResult{}, err
	}
	changed := run != nil
	if run != nil {
		if err := run.Stop(ctx, "stopped"); err != nil {
			return StopResult{}, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("stop %s: %v", name, err), Hint: "run: op stop " + name}
		}
		m.log(name, "session.stop", "info", fmt.Sprintf("session %s stopped", name), trace, nil)
	}
	st := rec.Status()
	return StopResult{Name: name, State: st.State, Reason: st.Reason, Changed: changed}, nil
}

// logSend logs a delivery. A message with images adds their count and total bytes, read from
// its receipt in sent/; the line never holds bytes, base64 or a path.
func (m *Manager) logSend(session, id, trace string) {
	msg := fmt.Sprintf("message %s delivered to %s", id, session)
	// The path is built from the root, not Lookup: a drain calls this with the manager's lock held.
	if ValidName(session) == nil {
		var sent Message
		if readJSON(filepath.Join(m.root, session, sentDir, id+".json"), &sent) == nil {
			if len(sent.Images) > 0 {
				total := 0
				for _, ref := range sent.Images {
					total += ref.Bytes
				}
				noun := "images"
				if len(sent.Images) == 1 {
					noun = "image"
				}
				msg += fmt.Sprintf(" (%d %s, %d bytes)", len(sent.Images), noun, total)
			}
		}
	}
	m.log(session, "session.send", "info", msg, trace, nil)
}

func (m *Manager) log(session, op, level, msg, trace string, err error) {
	if trace == "" {
		trace = telemetry.NewTrace()
	}
	e := telemetry.Entry{Time: time.Now(), Level: level, Msg: msg, Op: op, Status: "ok", Trace: trace, Session: session}
	if err != nil {
		e.Status, e.Error = "error", err.Error()
	}
	_ = m.logger.Log(e)
}

// modelProbeWait bounds how long a start with a model waits for the harness's first output.
const modelProbeWait = 2 * time.Minute

// modelProber is a Running that reports what its harness first answers, so a start can tell a
// model the tool refuses from one it accepts.
type modelProber interface {
	// FirstOutput yields one value: the unknown model's name, or "" when the harness answered.
	FirstOutput() <-chan string
}

// ValidModel is nil for no model, or a name of 1 to 128 characters from A-Z a-z 0-9 . _ : / @ [ ] -
// that does not start with a dash, so it cannot pass for a flag of the harness.
func ValidModel(model string) error {
	if model == "" {
		return nil
	}
	bad := fmt.Errorf("model %q must be 1 to 128 characters of letters, digits and . _ : / @ [ ] -, with no leading dash", model)
	if len(model) > 128 || model[0] == '-' {
		return bad
	}
	for _, r := range model {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._:/@[]-", r)
		if !ok {
			return bad
		}
	}
	return nil
}

// checkModelAccepted waits for the first answer of a start that named a model. An unknown model
// ends the session and fails the start; any other answer, an early exit or the wait running out
// lets the start succeed.
func (m *Manager) checkModelAccepted(ctx context.Context, rec *Record, run Running, probe <-chan string, trace string) error {
	var unknown string
	wait := time.NewTimer(modelProbeWait)
	defer wait.Stop()
	select {
	case unknown = <-probe:
	case <-run.Done():
	case <-wait.C:
	case <-ctx.Done():
	}
	if unknown == "" {
		select {
		case unknown = <-probe:
		default:
		}
	}
	if unknown == "" {
		return nil
	}
	if err := run.Stop(ctx, "stopped"); err != nil {
		m.log(rec.Name(), "session.stop", "error", "session "+rec.Name()+" did not stop after an unknown model", trace, err)
	}
	m.log(rec.Name(), "session.start", "warn", fmt.Sprintf("session %s stopped: unknown model %q", rec.Name(), unknown), trace, nil)
	return &protocol.Error{
		Code:    protocol.CodeUnknownModel,
		Message: fmt.Sprintf("unknown model %q: the tool does not know it", unknown),
		Hint:    "pass a model the tool accepts, such as claude-haiku-5-5",
	}
}

// adapterHint is the flag a free tool name needs when it is recorded; claude, codex, pi and agy need none.
func adapterHint(tool string) string {
	switch tool {
	case "claude", "codex", "pi", "agy":
		return ""
	case "terminal":
		return " --adapter terminal"
	}
	return " --adapter claude|codex|pi|agy|terminal"
}

// admitBrief runs the shared message decision on a first message before the session exists: a new
// session has no pairs, so only an operator or a proven chief may brief a worker.
func (m *Manager) admitBrief(caller protocol.Caller, p StartParams, trace string) error {
	if p.Message == "" || m.pairs == nil || caller.Carrier == protocol.CarrierTailnet {
		return nil
	}
	d := m.pairs.MessageDecision(m.pairs.AuthorityOf(caller), authz.Party{Name: p.Name}, roleOrWorker(p.Role))
	if d.Outcome == authz.Allow {
		return nil
	}
	m.pairs.Record(d, caller, "start", p.Name, trace)
	return &protocol.Error{Code: d.Code, Message: d.Message, Hint: d.Hint}
}

// checkModel refuses a model the configuration's provider does not list, before anything is built. A list it
// cannot read is a warning: the start goes on and the tool's own failure shows as before. The key is read from
// the configuration's own secrets and goes only in the list request's header.
func (p *StartParams) checkModel(ctx context.Context) error {
	src := p.Tool.Models
	if src == nil || p.Model == "" {
		return nil
	}
	key := ""
	for _, s := range configSecretValues(p.ConfigSecrets) {
		if s.Env == tools.AnthropicKeyEnv {
			key = s.Value
		}
	}
	base := tools.ModelListURL(src.Kind, src.URL)
	listed, err := tools.ModelListed(ctx, src.Kind, src.URL, key, p.Model)
	switch {
	case errors.Is(err, tools.ErrInsecureModelsURL):
		return badParams("%v", err)
	case err != nil:
		p.warnings = append(p.warnings, fmt.Sprintf("cannot check model %s at %s: %v", p.Model, base, err))
	case !listed:
		return &protocol.Error{
			Code:    protocol.CodeNotFound,
			Message: fmt.Sprintf("model %s is not in the models list of %s at %s", p.Model, src.Kind, base),
			Hint:    "pass a listed model with --model, or fix the configuration: op tool config add",
		}
	}
	return nil
}
