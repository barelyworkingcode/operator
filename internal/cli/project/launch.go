package project

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/projectrun"
	"barelyworkingcode/operator/internal/cli/vault"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/peerworkers"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/topic"
	"barelyworkingcode/operator/internal/workers"
)

const defaultLaunchHint = "the default project starts with: op start local <tool> --dir <dir>"

type projectLaunched struct {
	session.ProjectStartResult
	Target string              `json:"target"`
	MCP    *projectrun.MCPInfo `json:"mcp,omitempty"`
}

func launchVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "launch",
		Summary: "start a project's tool in its folder with its secrets",
		Usage:   "op project launch [<node>/]<project> [--name <session>] [--model <name>] [--effort <level>] [--isolation <standard|vm>] [--topic <id>] [<message>] [--json]",
		Args: []base.Arg{
			{Name: "project", Summary: "[<node>/]<name>", Required: true},
			{Name: "message", Summary: "the first message; put it after -- if it starts with a dash"},
		},
		Flags: []base.Flag{
			{Name: "--name", Value: "session", Summary: "the session name, at most 24 characters; default <tool>-<n>, or <role>-<word>-<word> on a node that joined a mesh"},
			{Name: "--model", Value: "name", Summary: "run the session on this model; default the tool's own"},
			{Name: "--effort", Value: "level", Summary: "run the session at this effort, such as high; default the tool's own"},
			{Name: "--isolation", Value: "standard|vm", Summary: "standard runs a shared-kernel container, vm runs the project in its own VM and is refused where no engine gives one; default the project's own"},
			{Name: "--topic", Value: "id", Summary: "run the worker in this topic's container on the node; only <node>/<project>"},
		},
		Handler: launch(deps),
	}
}

// parseTarget reads [<node>/]<project>. The node is this one when left out.
func parseTarget(arg string) (node, name string, err error) {
	node, name = hosts.Local, arg
	if n, rest, ok := strings.Cut(arg, "/"); ok {
		node, name = n, rest
		if node == "" {
			return "", "", base.Usage("name a project as name or <node>/name", "%q is not a project", arg)
		}
	}
	if name == project.Default {
		return "", "", base.Usage(defaultLaunchHint, "the default project is not launched")
	}
	if err := project.ValidName(name); err != nil {
		return "", "", nameError(err)
	}
	return node, name, nil
}

func launch(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		node, name, err := parseTarget(c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		projects, err := project.Load(deps.StateDir)
		if err != nil {
			return base.Result{}, base.Failed("check projects.json", "%v", err)
		}
		if r := projects.CheckHost(node, name, ""); r != nil {
			return base.Result{}, base.Usage(r.Hint(), "%s", r.Error())
		}
		params := session.ProjectStartParams{Name: name}
		if len(c.Args) > 1 {
			params.Message = c.Args[1]
		}
		if v, ok := c.Flags["--name"]; ok {
			if err := session.ValidName(v); err != nil {
				return base.Result{}, base.Usage(err.Error(), "session name %q cannot be a folder name", v)
			}
			params.SessionName = v
		}
		if v, ok := c.Flags["--model"]; ok {
			if v == "" || session.ValidModel(v) != nil {
				return base.Result{}, base.Usage("pass one model name of letters, digits and . _ : / @ [ ] -, not starting with a dash", "%q is not a model name", v)
			}
			params.Model = v
		}
		params.Effort = c.Flags["--effort"]
		isolation := c.Flags["--isolation"]
		if err := projectrun.ValidateChoice(isolation); err != nil {
			return base.Result{}, err
		}
		chose := isolation != ""
		if node != hosts.Local && chose {
			return base.Result{}, base.Usage("leave out --isolation, or run the launch on that machine", "--isolation chooses the isolation of a project on this machine, not on node %s", node)
		}
		if node == hosts.Local {
			if plan, inContainer, err := projectrun.Plan(deps, c.Trace, name); err != nil {
				return base.Result{}, err
			} else if inContainer {
				started, err := projectrun.Launch(deps, c.Trace, plan, projectrun.Options{
					Message: params.Message, SessionName: params.SessionName, Model: params.Model, Effort: params.Effort,
					Isolation: isolation,
				})
				if err != nil {
					return base.Result{}, err
				}
				return base.Result{Text: started.Target() + "\n", Data: projectLaunched{ProjectStartResult: started.ProjectStartResult, Target: started.Target(), MCP: &started.MCP}}, nil
			}
			if chose {
				// A missing project is reported as the launch reports it: exit 3, or the default project's hint.
				if known, err := projectrun.Exists(deps, c.Trace, name); err != nil {
					return base.Result{}, err
				} else if !known {
					if _, err := callLaunch(deps, node, c.Trace, c.Args[0], params); err != nil {
						return base.Result{}, err
					}
				}
				return base.Result{}, base.Usage("set a container first: op project set "+name+" --mode ephemeral", "project %q does not run in a container, so --isolation does not apply", name)
			}
		}
		topicID, hasTopic := c.Flags["--topic"]
		if hasTopic {
			if err := checkLaunchTopic(deps, c.Trace, node, topicID); err != nil {
				return base.Result{}, err
			}
		}
		if node != hosts.Local {
			started, handled, err := peerStart(deps, node, c.Trace, name, topicID, params)
			if err != nil {
				return base.Result{}, err
			}
			if !handled && hasTopic {
				return base.Result{}, base.Usage("start the topic's workers with: op start "+node+" <tool> --dir <dir> --topic "+topicID, "node %s holds project %q itself and launches it there, outside the topic's container", node, name)
			}
			if handled {
				host := started.Host
				if host == "" {
					host = node
				}
				target := link.SessionTarget{Host: host, Name: started.Name}.String()
				return base.Result{Text: target + "\n", Data: projectLaunched{
					ProjectStartResult: session.ProjectStartResult{StartResult: started, Project: name},
					Target:             target,
				}}, nil
			}
		}
		res, err := callLaunch(deps, node, c.Trace, c.Args[0], params)
		if err != nil {
			return base.Result{}, err
		}
		host := res.Host
		if host == "" {
			host = node
		}
		target := link.SessionTarget{Host: host, Name: res.Name}.String()
		return base.Result{Text: target + "\n", Data: projectLaunched{ProjectStartResult: res, Target: target, MCP: res.MCP}}, nil
	}
}

func peerStart(deps base.Deps, node, trace, name, topicID string, params session.ProjectStartParams) (session.StartResult, bool, error) {
	ctx := context.Background()
	peer, err := link.ConnectHost(ctx, deps, node, trace)
	if err != nil {
		return session.StartResult{}, true, err
	}
	defer peer.Close()
	var list session.ProjectLsResult
	if err := peer.Call(ctx, "project.ls", session.ProjectLsParams{}, &list); err != nil {
		return session.StartResult{}, true, link.NodeCallError(node, fmt.Errorf("project.ls: %w", err))
	}
	if _, found := (project.File{Projects: list.Projects}).Find(name); found {
		return session.StartResult{}, false, nil
	}

	projects, err := lsNode(deps, hosts.Local, trace)
	if err != nil {
		return session.StartResult{}, true, err
	}
	p, found := (project.File{Projects: projects}).Find(name)
	if found && p.Node != "" && p.Node != node {
		return session.StartResult{}, true, base.Usage("run: op project launch "+p.Node+"/"+p.Name, "project %q belongs to node %s", p.Name, p.Node)
	}
	if !found || (p.Git == nil && p.Host == "") {
		return session.StartResult{}, true, &base.Error{
			Code: base.CodeNotFound, Message: fmt.Sprintf("project %q: %s", name, project.ErrNotFound), Hint: "run: op project ls",
		}
	}
	peerMode, err := peerWorkerMode(ctx, peer, node)
	if err != nil {
		return session.StartResult{}, true, err
	}
	mode := session.EffectiveWorkerMode(p.Workers, peerMode)
	frame, perr := session.PeerStartFrame(deps.StateDir, p, mode)
	if perr != nil {
		return session.StartResult{}, true, link.NodeCallError(hosts.Local, perr)
	}
	frame["name"] = params.SessionName
	frame["model"] = params.Model
	frame["effort"] = params.Effort
	var beforeBrief func(session.StartResult) error
	if topicID != "" {
		frame["topic_route"] = topicID
		beforeBrief = func(res session.StartResult) error {
			target := link.SessionTarget{Host: node, Name: res.Name}.String()
			// The container's node joined the tailnet a moment ago and may not answer yet.
			conn, err := link.ConnectPeerWait(ctx, deps, cmp.Or(res.Host, node), trace)
			if err != nil {
				return err
			}
			conn.Close()
			_, err = link.JoinAndBind(deps, trace, cmp.Or(res.Host, node), topicID, res.Name, target, p.Tool, params.Message != "", true, 0)
			return err
		}
	}
	res, err := launchPeer(deps, ctx, peer, node, trace, p.Name, projects, frame, params.Message, beforeBrief)
	return res, true, err
}

// checkLaunchTopic refuses --topic where it cannot route and an id that names no topic, before anything starts.
func checkLaunchTopic(deps base.Deps, trace, node, id string) error {
	if !topic.ValidID(id) {
		return base.Usage("a topic id looks like 1a2b3c4d-5e6f70; see: op topic ls", "%q is not a topic id", id)
	}
	if node == hosts.Local {
		return base.Usage("name a project of this node as <node>/<project>, or start with: op start local <tool> --dir <dir> --topic "+id, "--topic needs <node>/<project>: a project this node holds does not run in a topic's container")
	}
	var rec topic.Record
	return link.CallNode(deps, hosts.Local, trace, "topic.show", session.TopicParams{ID: id}, &rec)
}

// StartPeerWorker starts a contained project from this node's registry on the peer.
func StartPeerWorker(deps base.Deps, node, trace string, p project.Project, projects []project.Project, params session.StartParams, beforeBrief func(session.StartResult) error) (session.StartResult, error) {
	if p.Node != "" && p.Node != node {
		return session.StartResult{}, base.Usage("run: op project launch "+p.Node+"/"+p.Name, "project %q belongs to node %s", p.Name, p.Node)
	}
	if p.Git == nil {
		hint := fmt.Sprintf("give it a source: op project set %s --git-url <url>, or run: op project launch %s/%s", p.Name, node, p.Name)
		return session.StartResult{}, base.Usage(hint, "project %s runs workers in containers", p.Name)
	}
	ctx := context.Background()
	peer, err := link.ConnectHost(ctx, deps, node, trace)
	if err != nil {
		return session.StartResult{}, err
	}
	defer peer.Close()
	peerMode, err := peerWorkerMode(ctx, peer, node)
	if err != nil {
		return session.StartResult{}, err
	}
	mode := session.EffectiveWorkerMode(p.Workers, peerMode)
	frame, perr := session.PeerStartFrame(deps.StateDir, p, mode)
	if perr != nil {
		return session.StartResult{}, link.NodeCallError(hosts.Local, perr)
	}
	tool := map[string]string{"name": params.Tool.Name}
	if params.Tool.Config != "" {
		tool["config"] = params.Tool.Config
	}
	frame["tool"] = tool
	frame["name"] = params.Name
	frame["model"] = params.Model
	frame["effort"] = params.Effort
	frame["stall_ms"] = params.StallMS
	frame["idle_ms"] = params.IdleMS
	frame["trust_dir"] = params.TrustDir
	if params.Topic != "" {
		frame["topic_route"] = params.Topic
	}
	if params.Agent != nil {
		frame["agent"] = params.Agent
	}
	return launchPeer(deps, ctx, peer, node, trace, p.Name, projects, frame, params.Message, beforeBrief)
}

func peerWorkerMode(ctx context.Context, peer *client.Conn, node string) (workers.Mode, error) {
	var st struct {
		Workers string `json:"workers"`
	}
	if err := peer.Call(ctx, "node.stats", struct{}{}, &st); err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) && perr.Code == protocol.CodeUnknownMethod {
			return workers.Host, nil
		}
		return "", link.NodeCallError(node, fmt.Errorf("node.stats: %w", err))
	}
	if m, err := workers.Valid(st.Workers); err == nil {
		return m, nil
	}
	return workers.Host, nil
}

func launchPeer(deps base.Deps, ctx context.Context, peer *client.Conn, node, trace, name string, projects []project.Project, frame map[string]any, message string, beforeBrief func(session.StartResult) error) (session.StartResult, error) {
	frame["message"] = message
	var brief string
	if _, contained := frame["workers"]; contained {
		secrets, err := vault.WorkerSecrets(deps, projects, name)
		if err != nil {
			return session.StartResult{}, err
		}
		frame["secrets"] = secrets
		key, ok, err := vault.WorkerJoinKey(ctx, deps)
		if err != nil {
			return session.StartResult{}, base.Failed("run: op setup to check the OAuth client", "cannot mint a tailnet key for the worker on %s: %v", node, err)
		}
		if !ok && message != "" {
			return session.StartResult{}, base.Failed("run: op setup", "no tailnet key for the worker on %s, so its first message cannot reach it; nothing was started", node)
		}
		if ok {
			frame["tailnet_key"] = key
		}
		brief = message
		frame["message"] = ""
	}
	var res session.StartResult
	if err := peer.Call(ctx, "start", frame, &res); err != nil {
		return res, link.NodeCallError(node, fmt.Errorf("start: %w", err))
	}
	if beforeBrief != nil {
		if err := beforeBrief(res); err != nil {
			if res.Container != nil && res.Host != "" {
				_ = peerworkers.Remove(deps.StateDir, res.Host)
			}
			return res, err
		}
	}
	if brief != "" {
		var sent session.SendResult
		conn, err := link.ConnectPeerWait(ctx, deps, res.Host, trace)
		if err == nil {
			defer conn.Close()
			err = conn.Call(ctx, "send", session.SendParams{Name: res.Name, Text: brief}, &sent)
		}
		if err != nil {
			if res.Container != nil && res.Host != "" {
				_ = peerworkers.Remove(deps.StateDir, res.Host)
			}
			target := link.SessionTarget{Host: res.Host, Name: res.Name}.String()
			return res, base.Failed("", "%s started, but its first message was refused: %v", target, err)
		}
		res.MessageID = sent.MessageID
	}
	if c := res.Container; c != nil {
		record := peerworkers.Record{Host: res.Host, Node: node, Name: c.Name, Image: c.Image, Runtime: c.Runtime, Mounts: c.Mounts}
		if err := peerworkers.Put(deps.StateDir, record); err != nil {
			target := link.SessionTarget{Host: res.Host, Name: res.Name}
			return res, base.Failed("check that the state folder is writable", "%s started, but its container could not be recorded: %v", target, err)
		}
	}
	return res, nil
}

// callLaunch makes the one call itself: the answer's code decides the hint, and link.CallNode turns it
// into an exit code before the caller can read it.
func callLaunch(deps base.Deps, node, trace, arg string, params session.ProjectStartParams) (session.ProjectStartResult, error) {
	ctx := context.Background()
	conn, err := link.ConnectHost(ctx, deps, node, trace)
	if err != nil {
		return session.ProjectStartResult{}, err
	}
	defer conn.Close()
	var res session.ProjectStartResult
	if err := conn.Call(ctx, "project.start", params, &res); err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) {
			switch perr.Code {
			case protocol.CodeUnknownModel:
				return res, base.Failed("pass a model the tool accepts: op project launch "+arg+" --model <name>", "%s", perr.Message)
			}
		}
		return res, link.NodeCallError(node, fmt.Errorf("project.start: %w", err))
	}
	if res.MCP != nil {
		fmt.Fprint(os.Stderr, res.MCP.Line())
	}
	return res, nil
}
