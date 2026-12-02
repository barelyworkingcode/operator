package start

import (
	"cmp"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/cli/attach"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	projectcli "barelyworkingcode/operator/internal/cli/project"
	"barelyworkingcode/operator/internal/cli/sessions"
	"barelyworkingcode/operator/internal/cli/vault"
	"barelyworkingcode/operator/internal/client"

	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/agent"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/peerworkers"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/tools"
	"barelyworkingcode/operator/internal/topic"
	"barelyworkingcode/operator/internal/workers"
)

type SessionStarted struct {
	session.StartResult
	Target  string `json:"target"`
	Warning string `json:"warning,omitempty"`
	Topic   string `json:"topic,omitempty"`
}

type sessionStopped struct {
	session.StopResult
	Target string `json:"target"`
}

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "start",
		Summary: "start a session on a host",
		Usage:   `op start chief [--json] | op start <host> <tool> (--dir <dir> | --project <name>) [--name <name>] [--stall <duration>] [--idle <duration>] [--role <role>] [--agent <name>] [--config <name>] [--model <name>] [--effort <level>] [--topic <id>] [--attach [--timeout <duration>]] [<message>] [--json]`,
		Args: []base.Arg{
			{Name: "host", Summary: "a host name from op node ls", Required: true},
			{Name: "tool", Summary: "claude, codex, pi, agy or a tool recorded with op tool add; required with a host"},
			{Name: "message", Summary: "the first message; put it after -- if it starts with a dash"},
		},
		Flags: []base.Flag{
			{Name: "--config", Value: "name", Summary: "a named tool configuration; uses the default if omitted"},
			{Name: "--dir", Value: "dir", Summary: "the folder the tool works in"},
			{Name: "--project", Value: "name", Summary: "start in this project's folder on the host and use its worker setting; --dir may then be left out"},
			{Name: "--name", Value: "name", Summary: "the session name, at most 24 characters; default <tool>-<n>, or <role>-<word>-<word> on a node that joined a mesh"},
			{Name: "--stall", Value: "duration", Summary: "report the session as stalled after this long without output, such as 40m or 2400 (seconds); default 15m with a tool call running, 5m without"},
			{Name: "--idle", Value: "duration", Summary: "tell the chief the session sits idle after this long, such as 20m or 1200 (seconds); default the idle_notice setting, 30m"},
			{Name: "--model", Value: "name", Summary: "run the session on this model, such as claude-haiku-5-5; default the tool's own"},
			{Name: "--effort", Value: "level", Summary: "run the session at this effort, such as high (claude, codex and agy); default the tool's own"},
			{Name: "--topic", Value: "id", Summary: "move the new session to that topic; only the operator or a chief may"},
			{Name: "--agent", Value: "name", Summary: "give the session the instructions of this named agent with the brief; see op agent ls"},
			{Name: "--role", Value: "role", Summary: "chief for a session that may control other sessions, or worker; default worker"},
			{Name: "--attach", Summary: "show the session's terminal UI here once it starts; ctrl-] detaches and leaves it running; no --json form"},
			{Name: "--timeout", Value: "duration", Summary: "with --attach, wait this long for a busy session, such as 90s, 5m or 300 (seconds); default 60s"},
		},
		Handler: startHandler(deps),
	}
}

// StartPlan is one start. Its shapes: a plain local worker; a container worker (workerMode set by
// prepareWorker); a peer worker (startPeerWorker); a coordinated start (coordinated, briefDial set, record
// from the adapter); a managed checkout (managedCheckout). prepareWorker's three-way branch picks the shape.
type StartPlan struct {
	managedCheckout bool
	git             *session.StartGit
	host            string
	effort          string
	record          hosts.Tool
	params          session.StartParams
	delivered       []session.Secret
	tailnetKey      string
	workerMode      workers.Mode
	workersProject  string
	projectName     string
	projectSetsMode bool
	topicNode       string // node that coordinates the topic of a container worker; "" is this node
	topic           string // --topic as given; routes a container start to the topic's container
	coordinated     bool   // a coordinating node sent the start and binds the worker itself
	// briefDial, when set, dials the worker's node for the deferred brief with the start caller's authority
	// (the node's own start path); unset, the brief is sent as the process that runs the start.
	briefDial func(ctx context.Context, host, trace string) (*client.Conn, error)
}

func startHandler(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		if len(c.Args) < 2 {
			return base.Result{}, base.Usage("run: op help start", "missing argument <tool>")
		}
		_, attached := c.Flags["--attach"]
		var timeout time.Duration
		if attached {
			if c.JSON {
				return base.Result{}, base.Usage("read the state with: op ps --json", "op start --attach shows a terminal; it has no JSON form")
			}
			var err error
			if timeout, err = attach.Timeout(c, "op start "+c.Args[0]+" "+c.Args[1]+" --attach"); err != nil {
				return base.Result{}, err
			}
			if err := attach.RequireTerminal("op start --attach"); err != nil {
				return base.Result{}, err
			}
		} else if _, ok := c.Flags["--timeout"]; ok {
			return base.Result{}, base.Usage("add --attach, or drop --timeout", "--timeout is valid only with --attach")
		}
		plan, err := prepareWorker(deps, c)
		if err != nil {
			return base.Result{}, err
		}
		plan.params.TrustDir = true
		var started SessionStarted
		if plan.host == hosts.Local {
			started, err = startWorker(deps, c, plan)
		} else {
			started, err = startPeerWorker(deps, c, plan)
		}
		if err != nil {
			return base.Result{}, err
		}
		if attached {
			t, err := link.ParseSessionTarget(started.Target)
			if err != nil {
				return base.Result{}, err
			}
			fmt.Fprintf(os.Stderr, "started %s\n", t)
			return base.Result{}, nameRunning(t, attach.Session(deps, t, timeout, c.Trace))
		}
		text := started.Target + "\n"
		return base.Result{Text: text, Data: started}, nil
	}
}

func hostProcessWarningText(host string) string {
	return fmt.Sprintf("%s runs workers as a process on the host, with the host's bound secrets, not in a container", host)
}

// nameRunning adds the running session to a failed attach, which the start already made.
func nameRunning(t link.SessionTarget, err error) error {
	e, ok := err.(*base.Error)
	if !ok || (e.Code != base.CodeFailed && e.Code != base.CodeTimedOut) || e.Message == attach.StaysAttached(t).Message {
		return err
	}
	e.Message = fmt.Sprintf("%s is running; the attach failed: %s", t, e.Message)
	e.Hint = fmt.Sprintf("run: op attach %s", t)
	return e
}

func startPeerWorker(deps base.Deps, c base.Call, plan StartPlan) (SessionStarted, error) {
	if plan.params.Role == session.SessionRoleChief || plan.record.Adapter == "terminal" {
		return SendStart(deps, c.Trace, plan)
	}
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return SessionStarted{}, err
	}
	if h, ok := file.Find(plan.host); ok && h.Kind == hosts.KindContainer {
		return SendStart(deps, c.Trace, plan)
	}
	if plan.projectName != "" && plan.record.Adapter == "" {
		var out session.ToolsResult
		if err := link.CallNode(deps, plan.host, c.Trace, "tools", struct{}{}, &out); err != nil {
			return SessionStarted{}, err
		}
		for _, tool := range out.Tools {
			if tool.Name == plan.params.Tool.Name && tool.Terminal {
				return SessionStarted{}, projectTerminalError(tool.Name)
			}
		}
	}
	peerMode, err := peerWorkerMode(deps, plan.host, c.Trace)
	if err != nil {
		return SessionStarted{}, err
	}
	projects, err := project.Load(deps.StateDir)
	if err != nil {
		return SessionStarted{}, base.Failed("check projects.json", "%v", err)
	}
	var (
		p       project.Project
		matched bool
	)
	if plan.projectName != "" {
		p, matched = projects.Find(plan.projectName)
	} else if plan.params.Dir != "" {
		home, _ := os.UserHomeDir()
		p, matched = projects.ForDir(home, plan.params.Dir)
	}
	mode := session.EffectiveWorkerMode(p.Workers, peerMode)
	if !mode.Contained() {
		var warning string
		if plan.projectName == "" {
			localMode, _, err := containerMode(deps, c.Trace, plan.params.Dir, plan.projectName)
			if err != nil {
				return SessionStarted{}, err
			}
			if localMode.Contained() {
				warning = hostProcessWarningText(plan.host)
				fmt.Fprintln(os.Stderr, "warning: "+warning)
			}
		} else if matched && len(p.Bindings) > 0 {
			plan.params.ProjectBindings = &session.ProjectBindings{
				Project:  p.Name,
				Bindings: p.Bindings,
			}
		}
		started, err := SendStart(deps, c.Trace, plan)
		started.Warning = warning
		return started, err
	}
	if !matched {
		// Contained peer with no matched project: plain start with no host-bound secrets and no warning.
		key, ok, err := vault.WorkerJoinKey(context.Background(), deps)
		if err != nil {
			return SessionStarted{}, base.Failed("run: op setup to check the OAuth client", "cannot mint a tailnet key for the worker on %s: %v", plan.host, err)
		}
		if ok {
			plan.params.TailnetKey = key
		}
		return sendStart(deps, c.Trace, plan, nil)
	}
	params := plan.params
	params.Effort = plan.effort
	if err := checkRemoteTopic(deps, c.Trace, plan); err != nil {
		return SessionStarted{}, err
	}
	var topicID string
	node := plan.host
	res, err := projectcli.StartPeerWorker(deps, node, c.Trace, p, projects.Projects, params, func(res session.StartResult) error {
		plan.host = res.Host
		var err error
		// The topic lists the worker under the node that holds its container, which topic.reap and topic.stop dial.
		topicID, err = bindRemoteTopic(deps, c.Trace, plan, res.Host, res.Name, link.SessionTarget{Host: node, Name: res.Name}.String(), params.Message, true)
		return err
	})
	if err != nil {
		return SessionStarted{}, err
	}
	return SessionStarted{StartResult: res, Target: link.SessionTarget{Host: res.Host, Name: res.Name}.String(), Topic: topicID}, nil
}

// startWorker starts the session on the host, or in the worker's own container when this node runs
// workers in containers. The chief always starts on the host, and so does a terminal session it starts.
func startWorker(deps base.Deps, c base.Call, plan StartPlan) (SessionStarted, error) {
	if plan.host == hosts.Local && plan.params.Role != session.SessionRoleChief && !chiefTerminal(deps, c, plan) {
		mode, decidingProject := plan.workerMode, plan.workersProject
		if !mode.Contained() {
			var err error
			if mode, decidingProject, err = localWorkerMode(deps, c.Trace, plan.params.Dir, plan.projectName); err != nil {
				return SessionStarted{}, err
			}
		}
		if mode.Contained() {
			project := ""
			if plan.projectSetsMode {
				project = plan.projectName
			}
			return startInContainer(context.Background(), deps, c, plan, mode, decidingProject, project)
		}
		plan.params.WorkerProject = plan.projectName
	}
	return SendStart(deps, c.Trace, plan)
}

// chiefTerminal is true for a terminal start the local node rates as a chief's: it runs on the host, as the
// chief does, and the node records the starter. A failed hello is false; the start then fails as it would.
func chiefTerminal(deps base.Deps, c base.Call, plan StartPlan) bool {
	if plan.record.Adapter != "terminal" && plan.params.Tool.Adapter != "terminal" {
		return false
	}
	conn, err := link.ConnectLocal(context.Background(), deps, c.Trace)
	if err != nil {
		return false
	}
	defer conn.Close()
	return conn.Hello.Caller.Role == protocol.RoleChief
}

// prepareWorker is PrepareStart, except that a built-in tool the host has not recorded passes when
// this node runs workers in containers: the worker's tool comes from its image, not from this machine.
func prepareWorker(deps base.Deps, c base.Call) (StartPlan, error) {
	given := c.Flags["--dir"] != ""
	c, peerGit, err := defaultDir(deps, c)
	if err != nil {
		return StartPlan{}, err
	}
	dirFromPeer := !given && c.Args[0] != hosts.Local && (c.Flags["--dir"] != "" || peerGit != nil)
	plan, err := prepareStart(deps, c, false, dirFromPeer, peerGit)
	var be *base.Error
	if err == nil || !errors.As(err, &be) || be.Code != base.CodeNotFound ||
		c.Args[0] != hosts.Local || c.Flags["--role"] == session.SessionRoleChief {
		return plan, err
	}
	if _, known := tools.Lookup(c.Args[1]); !known {
		return plan, err
	}
	dir, dirErr := sessionDir(hosts.Local, c.Flags["--dir"])
	if dirErr != nil {
		return plan, err
	}
	mode, decidingProject, modeErr := localWorkerMode(deps, c.Trace, dir, c.Flags["--project"])
	var refused *base.Error
	if errors.As(modeErr, &refused) && refused.Code == base.CodeRuntimeUnavailable {
		return plan, modeErr
	}
	if modeErr != nil || !mode.Contained() {
		return plan, err
	}
	plan, err = prepareStart(deps, c, true, dirFromPeer, peerGit)
	plan.workerMode = mode
	plan.workersProject = decidingProject
	return plan, err
}

// PrepareStart runs every check of a start that needs no node.
func PrepareStart(deps base.Deps, c base.Call) (StartPlan, error) {
	return prepareStart(deps, c, false, false, nil)
}

// leadTopic is the topic the calling PM leads and its project. Any other caller or a failed ask gives no topic id.
// A topic without a project, or with one this node does not hold, gives no project (ok false): the start goes
// ahead as it would without one.
func leadTopic(deps base.Deps, c base.Call) (projectName, topicID string, ok bool) {
	if os.Getenv(session.SessionEnv) == "" {
		return "", "", false
	}
	var rec topic.Record
	if err := link.CallNode(deps, hosts.Local, c.Trace, "topic.show", session.TopicParams{}, &rec); err != nil {
		return "", "", false
	}
	if rec.Project == "" {
		return "", rec.ID, false
	}
	if file, err := project.Load(deps.StateDir); err != nil {
		return "", rec.ID, false
	} else if _, found := file.Find(rec.Project); !found {
		return "", rec.ID, false
	}
	return rec.Project, rec.ID, true
}

func prepareStart(deps base.Deps, c base.Call, imageTool, dirFromPeer bool, peerGit *session.StartGit) (StartPlan, error) {
	host, toolName := c.Args[0], c.Args[1]
	message := ""
	if len(c.Args) > 2 {
		message = c.Args[2]
	}
	if err := session.ValidName(toolName); err != nil {
		return StartPlan{}, base.Usage("claude, codex, pi, agy or a name recorded with op tool add --adapter; "+err.Error(), "unknown tool %q", toolName)
	}
	configName, configSet := c.Flags["--config"]
	if configSet {
		if err := session.ValidName(configName); err != nil {
			return StartPlan{}, base.Usage(err.Error(), "invalid configuration name %q", configName)
		}
	}
	name, named := c.Flags["--name"]
	if named {
		if err := session.ValidName(name); err != nil {
			return StartPlan{}, base.Usage(err.Error(), "session name %q cannot be a folder name", name)
		}
	}
	stallMS, err := stallFlag(c, host, toolName)
	if err != nil {
		return StartPlan{}, err
	}
	idleMS, err := idleFlag(c, host, toolName)
	if err != nil {
		return StartPlan{}, err
	}
	role, err := roleFlag(c, host, toolName)
	if err != nil {
		return StartPlan{}, err
	}
	projectName, namedProject := c.Flags["--project"]
	topicID, hasTopic := c.Flags["--topic"]
	if role != session.SessionRoleChief {
		leadProject, leadID, ok := leadTopic(deps, c)
		if host != hosts.Local && !hasTopic {
			topicID = leadID
		}
		if !namedProject && ok {
			if rec, _, err := resolveStartTool(deps, host, toolName, true); err == nil && rec.Adapter != "terminal" {
				projectName, namedProject = leadProject, true
			}
		}
	}
	var projects project.File
	var projectSetsMode bool
	place, placeProject, err := peerworkers.Place(deps.StateDir, host)
	if err != nil {
		return StartPlan{}, base.Failed("check hosts.json and the worker records", "%v", err)
	}
	if namedProject && role == session.SessionRoleChief {
		return StartPlan{}, base.Usage("leave out --project or --role chief", "the chief takes no --project")
	}
	if namedProject {
		projects, err = project.Load(deps.StateDir)
		if err != nil {
			return StartPlan{}, base.Failed("check projects.json", "%v", err)
		}
		p, found := projects.Find(projectName)
		if !found && dirFromPeer {
			// the folder came from that host's registry; this node's record only decides the worker setting
		} else if !found {
			return StartPlan{}, projectNotFound(projectName)
		} else if r := projects.CheckHost(place, projectName, ""); r != nil {
			return StartPlan{}, base.Usage(r.Hint(), "%s", r.Error())
		}
		projectSetsMode = p.Workers != ""
	}
	model, err := modelFlag(c, host, toolName)
	if err != nil {
		return StartPlan{}, err
	}
	effort, effortSet := c.Flags["--effort"]
	if hasTopic && !topic.ValidID(topicID) {
		return StartPlan{}, base.Usage("a topic id looks like 1a2b3c4d-5e6f70; see: op topic ls", "%q is not a topic id", topicID)
	}
	dir, ok := c.Flags["--dir"]
	if (!ok || dir == "") && peerGit == nil {
		return StartPlan{}, base.Usage("pass the folder the tool works in: op start "+host+" "+toolName+" --dir <dir>", "missing flag --dir")
	}
	rec, peer, err := resolveStartTool(deps, host, toolName, imageTool)
	if err != nil {
		return StartPlan{}, err
	}
	if namedProject && rec.Adapter == "terminal" {
		return StartPlan{}, projectTerminalError(toolName)
	}
	if _, ok := adapter.Lookup(rec.Adapter); !ok && (rec.Adapter != "" || !peer) {
		return StartPlan{}, base.Failed("record the tool again: op tool add "+host+" "+toolName+" --adapter <adapter>", "the recorded adapter %q of %s is unknown", rec.Adapter, toolName)
	}
	if effortSet {
		if err := checkEffort(rec.Adapter, toolName, effort); err != nil {
			return StartPlan{}, err
		}
	}
	var abs string
	if dir != "" {
		abs, err = sessionDir(host, dir)
		if err != nil {
			return StartPlan{}, err
		}
	}
	if !namedProject && role != session.SessionRoleChief && rec.Adapter != "terminal" {
		if err := checkUnnamedProjectHost(deps, c, place, placeProject, abs); err != nil {
			return StartPlan{}, err
		}
	}
	snap, err := agentFlag(deps, c, host, toolName, rec.Adapter, role)
	if err != nil {
		return StartPlan{}, err
	}
	var secrets []session.Secret
	if host == hosts.Local && rec.Path != "" && rec.Adapter != "terminal" {
		if secrets, err = vault.BoundSecrets(deps, host); err != nil {
			return StartPlan{}, err
		}
	}
	return StartPlan{
		host: host, effort: effort, record: rec, projectName: projectName, projectSetsMode: projectSetsMode,
		params: session.StartParams{
			Name: name, Dir: abs, Git: peerGit, Message: message, Secrets: secrets, StallMS: stallMS, IdleMS: idleMS, Role: role, Model: model, Agent: snap, Topic: topicID,
			Tool: session.ToolSpec{Name: rec.Name, Path: rec.Path, Adapter: rec.Adapter, Args: rec.Args, Config: configName},
		},
		topic: topicID,
	}, nil
}

// checkUnnamedProjectHost applies the allowed-hosts list to a start that names no project: the project of the
// container host at place, else the --topic topic's project when this node holds it, else the project whose
// folder is dir.
func checkUnnamedProjectHost(deps base.Deps, c base.Call, place, placeProject, dir string) error {
	name := placeProject
	if id, ok := c.Flags["--topic"]; ok && name == "" {
		var rec topic.Record
		if err := link.CallNode(deps, hosts.Local, c.Trace, "topic.show", session.TopicParams{ID: id}, &rec); err == nil {
			name = rec.Project
		}
	}
	projects, err := project.Load(deps.StateDir)
	if err != nil {
		return base.Failed("check projects.json", "%v", err)
	}
	if _, held := projects.Find(name); !held {
		name = ""
	}
	if r := projects.CheckHost(place, name, dir); r != nil {
		return base.Usage(r.Hint(), "%s", r.Error())
	}
	return nil
}

func projectTerminalError(tool string) error {
	return base.Usage("leave out --project or choose a worker tool", "terminal tool %s takes no --project", tool)
}

func projectNotFound(name string) error {
	return &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("project %q: %s", name, project.ErrNotFound), Hint: "run: op project ls"}
}

// gitForDir also matches a recorded path when the checkout is absent on this machine.
func gitForDir(state, dir string) (*session.StartGit, error) {
	records, err := project.Load(state)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	expanded, err := project.ExpandDir(home, dir)
	if err != nil {
		return nil, err
	}
	p, found := records.ForDir(home, expanded)
	if !found {
		for _, row := range records.Projects {
			folder, err := project.ExpandDir(home, row.Dir)
			if row.Dir != "" && err == nil && filepath.Clean(folder) == filepath.Clean(expanded) {
				p = row
				break
			}
		}
	}
	if p.Git == nil {
		return nil, nil
	}
	return &session.StartGit{Git: *p.Git, Project: p.Name}, nil
}

// agentFlag resolves --agent on this node, before any connection to the host: the snapshot it returns is
// the one text the destination receives. No flag, no snapshot.
func agentFlag(deps base.Deps, c base.Call, host, tool, adapterName, role string) (*agent.Snapshot, error) {
	name, ok := c.Flags["--agent"]
	if !ok {
		return nil, nil
	}
	if err := agent.ValidName(name); err != nil {
		return nil, base.Usage("pass a name from op agent ls: op start "+host+" "+tool+" --dir <dir> --agent <name>", "%q is not an agent name: %v", name, err)
	}
	if role == session.SessionRoleChief {
		return nil, base.Usage("leave out --agent, or leave out --role chief", "the chief takes no agent")
	}
	if known, ok := tools.Lookup(tool); ok && adapterName == "" {
		adapterName = known.Adapter
	}
	if adapterName != "" && !session.AgentSupported(adapterName, adapterName == "terminal") {
		return nil, base.Usage("use claude, codex, pi or agy with --agent", "tool %s cannot take an agent: it has no way to receive instructions", tool)
	}
	var res agent.ShowResult
	if err := link.CallNode(deps, hosts.Local, c.Trace, "agent.show", agent.ShowParams{Name: name}, &res); err != nil {
		return nil, err
	}
	return &res.Snapshot, nil
}

func modelFlag(c base.Call, host, tool string) (string, error) {
	v, ok := c.Flags["--model"]
	if !ok {
		return "", nil
	}
	if v == "" || session.ValidModel(v) != nil {
		return "", base.Usage(fmt.Sprintf("pass one model name of letters, digits and . _ : / @ [ ] -, not starting with a dash: op start %s %s --dir <dir> --model <name>", host, tool),
			"%q is not a model name", v)
	}
	return v, nil
}

func effortAdapter(adapterName, tool string) string {
	if known, ok := tools.Lookup(tool); ok && adapterName == "" {
		return known.Adapter
	}
	return adapterName
}

// checkEffort holds --effort to the claude, codex and agy adapters; pi and a terminal tool take effort by their own --arg.
func checkEffort(adapterName, tool, level string) error {
	a, ok := adapter.Lookup(effortAdapter(adapterName, tool))
	if !ok || a.Caps().EffortLevels == nil || adapter.EffortArgs(a, level) == nil {
		return base.Usage("put its own flag in the tool record with --arg", "%s takes no --effort", tool)
	}
	levels := a.Caps().EffortLevels
	if !slices.Contains(levels, level) {
		return base.Usage(fmt.Sprintf("pass one of %s: op start <host> %s --dir <dir> --effort <level>", strings.Join(levels, " "), tool),
			"%q is not an effort level", level)
	}
	return nil
}

func roleFlag(c base.Call, host, tool string) (string, error) {
	v, ok := c.Flags["--role"]
	if !ok {
		return "", nil
	}
	if v != session.SessionRoleChief && v != session.SessionRoleWorker {
		return "", base.Usage(fmt.Sprintf("pass --role chief for a chief, or leave it out for a worker: op start %s %s --dir <dir> --role chief", host, tool),
			"%q is not a role", v)
	}
	return v, nil
}

func stallFlag(c base.Call, host, tool string) (int64, error) {
	v, ok := c.Flags["--stall"]
	if !ok {
		return 0, nil
	}
	d, err := base.ParseDuration(v)
	if err != nil || d < session.MinStall {
		return 0, base.Usage(fmt.Sprintf("pass a duration of 1s or more, such as 40m or a number of seconds: op start %s %s --dir <dir> --stall 40m", host, tool),
			"%q is not a stall limit", v)
	}
	return d.Milliseconds(), nil
}

func idleFlag(c base.Call, host, tool string) (int64, error) {
	v, ok := c.Flags["--idle"]
	if !ok {
		return 0, nil
	}
	d, err := base.ParseDuration(v)
	if err != nil || d < time.Second {
		return 0, base.Usage(fmt.Sprintf("pass a duration of 1s or more, such as 20m or a number of seconds: op start %s %s --dir <dir> --idle 20m", host, tool),
			"%q is not an idle notice time", v)
	}
	return d.Milliseconds(), nil
}

func SendStart(deps base.Deps, trace string, plan StartPlan) (SessionStarted, error) {
	if plan.host != hosts.Local {
		if plan.params.Git == nil {
			git, err := gitForDir(deps.StateDir, plan.params.Dir)
			if err != nil {
				return SessionStarted{}, base.Failed("check projects.json", "%v", err)
			}
			plan.params.Git = git
		}
		if plan.params.ProjectBindings == nil && plan.record.Path != "" && plan.record.Adapter != "terminal" {
			secrets, err := vault.BoundSecrets(deps, plan.host)
			if err != nil {
				return SessionStarted{}, err
			}
			plan.params.Secrets = secrets
		}
	}
	return sendStart(deps, trace, plan, nil)
}

// sendStart is SendStart; onStarted, when set, runs once the host's node has accepted the start.
func sendStart(deps base.Deps, trace string, plan StartPlan, onStarted func()) (SessionStarted, error) {
	ctx := context.Background()
	remoteWorker := plan.host != hosts.Local && plan.params.Role != session.SessionRoleChief
	remoteTopic := remoteWorker && plan.params.Topic != ""
	if err := checkRemoteTopic(deps, trace, plan); err != nil {
		return SessionStarted{}, err
	}
	hasSecrets, err := vault.HostHoldsSecrets(deps, plan.host)
	if err != nil {
		return SessionStarted{}, err
	}
	peerFirst := !hasSecrets && !plan.workerMode.Contained()
	conn, err := link.ConnectHostVia(ctx, deps, plan.host, trace, peerFirst)
	if err != nil {
		return SessionStarted{}, err
	}
	defer conn.Close()
	params := plan.params
	if remoteTopic {
		params.Topic, params.TopicRoute = "", plan.params.Topic
	}
	if plan.workerMode.Contained() && (remoteTopic || plan.topic != "") {
		params.TopicNode = plan.topicNode
	}
	if conn.Hello.Caller.Remote() {
		config, values, err := sessions.ConfigValues(ctx, conn, deps.Secrets, plan.host, params.Tool.Name, params.Tool.Config)
		if err != nil {
			return SessionStarted{}, err
		}
		if len(values) > 0 {
			params.Tool.Config, params.ConfigValues = config, values
		}
		params.Tool.Path = ""
		params.Tool.Args = nil
		params.Tool.Env = nil
		params.Tool.Files = nil
		params.Effort = plan.effort // the node merges its own record over Tool, so the level travels on its own
	} else {
		rec := plan.record
		pname := plan.projectName
		if pname == "" {
			pname = plan.params.WorkerProject
		}
		if pname != "" {
			if pf, perr := project.Load(deps.StateDir); perr == nil {
				if proj, ok := pf.Find(pname); ok {
					rec = proj.ToolWith(rec)
				}
			}
		}
		config, err := rec.Config(params.Tool.Config)
		if err != nil {
			return SessionStarted{}, &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("tool %s has no configuration %s on %s", params.Tool.Name, params.Tool.Config, plan.host), Hint: "op tool ls " + plan.host}
		}
		configSecrets, err := session.ResolveConfigSecrets(deps.Secrets, params.Tool.Name, config, plan.host)
		if err != nil {
			return SessionStarted{}, link.NodeCallError(plan.host, err)
		}
		params.ConfigSecrets = &configSecrets
		params.Tool.Config, params.Tool.Env, params.Tool.Models, params.Tool.Files = config.Name, config.Env, config.Models, config.Files
		params.Tool.Args = append(slices.Clone(plan.record.Args), config.Args...)
		if plan.effort != "" {
			a, _ := adapter.Lookup(plan.record.Adapter)
			params.Tool.Args = append(params.Tool.Args, adapter.EffortArgs(a, plan.effort)...)
		}
		if params.Model == "" {
			params.Model = config.Model
		}
	}

	// Messages to a container worker go only over the tailnet through its node; exec is
	// bootstrap only. Do not add an exec message path.
	// A start that carries secrets goes over the host's own carrier (exec), where the node sees no
	// chief: it would refuse the first message as a worker's. The start goes without it, and the brief
	// follows over the tailnet, where the node vouches for the chief. A worker is refused there as before.
	brief := ""
	// A remote worker must be listed in its local topic before the brief can make it send.
	if params.Message != "" && (remoteWorker || (plan.host != hosts.Local && hasSecrets && !conn.Hello.Caller.Remote())) {
		brief, params.Message = params.Message, ""
	}
	params.MCPProject = plan.projectName
	var res session.StartResult
	if err := conn.Call(ctx, "start", params, &res); err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) && perr.Code == protocol.CodeUnknownModel {
			return SessionStarted{}, base.Failed(fmt.Sprintf("pass a model the tool accepts, such as claude-haiku-5-5: op start %s %s --dir <dir> --model <name>", plan.host, plan.params.Tool.Name),
				"%s", perr.Message)
		}
		return SessionStarted{}, link.NodeCallError(plan.host, fmt.Errorf("start: %w", err))
	}
	if onStarted != nil {
		onStarted()
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(os.Stderr, "warning: "+w)
	}
	if res.MCP != nil {
		fmt.Fprint(os.Stderr, res.MCP.Line())
	}
	workerHost := cmp.Or(res.Host, plan.host)
	target := link.SessionTarget{Host: workerHost, Name: res.Name}.String()
	peerContainer := res.Container != nil && res.Host != "" && plan.host != hosts.Local && !plan.coordinated
	var topicID string
	if !plan.coordinated {
		// Only the tailnet proves the coordinator, so a start that was not over it cannot bind its worker.
		overTailnet := conn.Hello.Caller.Remote()
		if topicID, err = bindRemoteTopic(deps, trace, plan, workerHost, res.Name, target, brief, overTailnet); err != nil {
			if peerContainer {
				_ = peerworkers.Remove(deps.StateDir, res.Host)
			}
			return SessionStarted{}, err
		}
		if !overTailnet && topicID != "" && plan.params.Topic != "" {
			fmt.Fprintf(os.Stderr, "warning: %s is not bound to topic %s: its node was not reached over the tailnet\n", target, topicID)
		}
	}
	if brief != "" {
		var sent session.SendResult
		if err := sendBrief(ctx, deps, plan, workerHost, trace, session.SendParams{Name: res.Name, Text: brief}, &sent); err != nil {
			if peerContainer {
				_ = peerworkers.Remove(deps.StateDir, res.Host)
			}
			var be *base.Error
			if errors.As(err, &be) {
				be.Message = fmt.Sprintf("%s started, but its first message was refused: %s", target, be.Message)
			}
			return SessionStarted{}, err
		}
		res.MessageID = sent.MessageID
	}
	if peerContainer {
		c := res.Container
		record := peerworkers.Record{Host: res.Host, Node: plan.host, Name: c.Name, Image: c.Image, Runtime: c.Runtime, Mounts: c.Mounts}
		if err := peerworkers.Put(deps.StateDir, record); err != nil {
			return SessionStarted{}, base.Failed("check that the state folder is writable", "%s started, but its container could not be recorded: %v", target, err)
		}
	}
	return SessionStarted{StartResult: res, Target: target, Topic: topicID}, nil
}

// sendBrief sends the deferred brief over the tailnet: as the start's caller when the node runs the start
// for it, else as this process.
func sendBrief(ctx context.Context, deps base.Deps, plan StartPlan, host, trace string, p session.SendParams, out *session.SendResult) error {
	var (
		conn *client.Conn
		err  error
	)
	switch {
	case plan.briefDial != nil:
		conn, err = plan.briefDial(ctx, host, trace)
		if err != nil {
			return link.NodeCallError(host, err)
		}
	case host != plan.host:
		conn, err = link.ConnectPeerWait(ctx, deps, host, trace)
		if err != nil {
			return err
		}
	default:
		return link.CallNode(deps, host, trace, "send", p, out)
	}
	defer conn.Close()
	if err := conn.Call(ctx, "send", p, out); err != nil {
		return link.NodeCallError(host, fmt.Errorf("send: %w", err))
	}
	return nil
}

func checkRemoteTopic(deps base.Deps, trace string, plan StartPlan) error {
	if plan.host == hosts.Local || plan.params.Role == session.SessionRoleChief || plan.params.Topic == "" {
		return nil
	}
	var out topic.Record
	var own topic.Record
	// Only a PM gets an answer to a topic.show with no id; its topic is the only one it may start into.
	if err := link.CallNode(deps, hosts.Local, trace, "topic.show", session.TopicParams{}, &own); err == nil && own.ID != plan.params.Topic {
		return &base.Error{Message: "a topic's lead starts only into its own topic", Hint: "start with --topic " + own.ID + " or leave --topic out", Code: base.CodeForbidden}
	}
	return link.CallNode(deps, hosts.Local, trace, "topic.show", session.TopicParams{ID: plan.params.Topic}, &out)
}

// bindRemoteTopic lists the worker in its topic and binds it on bindHost, the node that holds the session: the
// container of a worker the start made on another node, else the host the start went to.
func bindRemoteTopic(deps base.Deps, trace string, plan StartPlan, bindHost, name, target, brief string, bind bool) (string, error) {
	if plan.host == hosts.Local || plan.params.Role == session.SessionRoleChief {
		return "", nil
	}
	return link.JoinAndBind(deps, trace, bindHost, plan.params.Topic, name, target, plan.params.Tool.Name, brief != "", bind, hostenv.HostReadyTimeout)
}

// sessionDir: a path in another host cannot be resolved here, so it must already be absolute.
func sessionDir(host, dir string) (string, error) {
	if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		return dir, nil // the node expands it to its own home folder
	}
	if strings.HasPrefix(dir, "~") {
		return "", base.Usage("only ~ and ~/ are expanded", "--dir %q starts with ~ but is not ~ or ~/<folder>", dir)
	}
	if host != hosts.Local {
		if !path.IsAbs(dir) && !hosts.IsWindowsAbs(dir) {
			return "", base.Usage("pass a path in the host, such as /work/<folder> or C:\\work\\<folder>", "--dir %q is not an absolute path in host %q", dir, host)
		}
		return dir, nil
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", base.Failed("pass an absolute --dir", "cannot make %q absolute: %v", dir, err)
	}
	return abs, nil
}

// resolveStartTool returns startTool, falling back to a built-in tool's adapter when imageTool is true.
func resolveStartTool(deps base.Deps, host, name string, imageTool bool) (hosts.Tool, bool, error) {
	rec, peer, err := startTool(deps, host, name)
	if err != nil && imageTool {
		if known, ok := tools.Lookup(name); ok {
			return hosts.Tool{Name: name, Adapter: known.Adapter}, false, nil
		}
	}
	return rec, peer, err
}

// startTool is the host's record of the tool. A host that hosts.json does not hold, or holds as a
// node row without the tool, may be a tailnet peer: its node resolves path, adapter and arguments
// from its own record (or its worker image when contained), so a built-in tool goes by name and adapter.
func startTool(deps base.Deps, host, name string) (rec hosts.Tool, peer bool, err error) {
	if name == "shell" {
		return hosts.Tool{Name: "shell", Adapter: "terminal"}, false, nil
	}
	var nodeRow bool
	if host != hosts.Local {
		file, err := hostenv.HostLoad(deps)
		if err != nil {
			return hosts.Tool{}, false, err
		}
		h, ok := file.Find(host)
		if !ok {
			rec := hosts.Tool{Name: name}
			if known, ok := tools.Lookup(name); ok {
				rec.Adapter = known.Adapter
			}
			return rec, true, nil
		}
		nodeRow = h.Kind == hosts.KindNode
	}
	rec, err = recordedTool(deps, host, name)
	var be *base.Error
	if err != nil && nodeRow && errors.As(err, &be) && be.Code == base.CodeNotFound {
		if known, ok := tools.Lookup(name); ok {
			return hosts.Tool{Name: name, Adapter: known.Adapter}, true, nil
		}
	}
	return rec, false, err
}

// recordedTool is the host's record of the tool, which holds the path the node runs.
func recordedTool(deps base.Deps, host, tool string) (hosts.Tool, error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return hosts.Tool{}, err
	}
	h, ok := file.Find(host)
	if !ok {
		return hosts.Tool{}, hostenv.HostNotFound(host)
	}
	if t, ok := file.ToolFor(host, tool); ok {
		return t, nil
	}
	if host == hosts.Local {
		if err := chiefpin.Waiting(deps.StateDir); err != nil {
			return hosts.Tool{}, err
		}
	}
	addHost := host
	if h.Kind == hosts.KindNode {
		addHost = hosts.Local
	}
	hint := "run: op tool add " + addHost + " " + tool + hostenv.AdapterHint(tool)
	if h.Container != nil {
		hint = fmt.Sprintf("run: op template add %s %s", h.Container.Template, tool)
	}
	return hosts.Tool{}, &base.Error{
		Message: fmt.Sprintf("tool %s is not installed on %s", tool, host),
		Hint:    hint,
		Code:    base.CodeNotFound,
	}
}

func StopVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "stop",
		Summary: "end a session and what it started",
		Usage:   "op stop <session> [--json]",
		Args:    []base.Arg{{Name: "session", Summary: sessions.SessionArg, Required: true}},
		Handler: stopHandler(deps),
	}
}

func stopHandler(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		t, err := link.ParseSessionTarget(c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		var res session.StopResult
		if err := link.CallNode(deps, t.Host, c.Trace, "stop", session.StopParams{Name: t.Name}, &res); err != nil {
			return base.Result{}, err
		}
		target := link.SessionTarget{Host: t.Host, Name: res.Name}.String()
		text := fmt.Sprintf("%s %s\n", target, res.State)
		if !res.Changed {
			text = fmt.Sprintf("%s was already %s\n", target, res.State)
		}
		return base.Result{Text: text, Data: sessionStopped{StopResult: res, Target: target}}, nil
	}
}
