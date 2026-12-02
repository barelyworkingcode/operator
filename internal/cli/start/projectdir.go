package start

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/topic"
	"barelyworkingcode/operator/internal/workers"
)

// defaultDir fills --dir from a project's folder on the target host when the call leaves --dir out.
// The project is --project, else the project of the open topic the calling PM leads. A failed topic
// lookup leaves the call as it was; an explicit --project fails loudly.
func defaultDir(deps base.Deps, c base.Call) (base.Call, *session.StartGit, error) {
	if dir, ok := c.Flags["--dir"]; ok && dir != "" {
		return c, nil, nil
	}
	name, explicit := c.Flags["--project"]
	if !explicit {
		name = leadOpenTopicProject(deps, c)
		if name == "" {
			return c, nil, nil
		}
	}
	host := c.Args[0]
	if err := project.ValidName(name); err != nil {
		if explicit {
			return c, nil, base.Usage(err.Error(), "invalid project name %q", name)
		}
		return c, nil, nil
	}
	// Skip target lookup when a local project record disallows host; prepareStart emits the refusal.
	if file, err := project.Load(deps.StateDir); err == nil {
		if p, found := file.Find(name); found && !p.AllowsHost(host) {
			return c, nil, nil
		}
	}
	dir, git, err := projectDirOn(deps, c, host, name)
	if err != nil {
		if explicit {
			return c, nil, err
		}
		return c, nil, nil
	}
	if dir == "" {
		return c, git, nil
	}
	out := c
	out.Flags = maps.Clone(c.Flags)
	if out.Flags == nil {
		out.Flags = map[string]string{}
	}
	out.Flags["--dir"] = dir
	return out, git, nil
}

func leadOpenTopicProject(deps base.Deps, c base.Call) string {
	lead, err := link.SessionEnv(deps)
	if err != nil || lead == "" {
		return ""
	}
	var res session.TopicsResult
	if err := link.CallLocal(deps, c, "topic.ls", struct{}{}, &res); err != nil {
		return ""
	}
	for _, t := range res.Topics {
		if t.Status == topic.StatusOpen && t.Lead == lead && t.Project != "" {
			return t.Project
		}
	}
	return ""
}

func projectDirOn(deps base.Deps, c base.Call, host, name string) (string, *session.StartGit, error) {
	if host == hosts.Local {
		var plan session.ProjectPlanResult
		if err := link.CallLocal(deps, c, "project.plan", session.ProjectPlanParams{Name: name}, &plan); err != nil {
			return "", nil, err
		}
		if plan.Project.Host != "" {
			return "", nil, containerProjectError(name)
		}
		return plan.Dir, nil, nil
	}
	ctx := context.Background()
	peer, err := link.ConnectHost(ctx, deps, host, c.Trace)
	if err != nil {
		return "", nil, err
	}
	defer peer.Close()
	var list session.ProjectLsResult
	if err := peer.Call(ctx, "project.ls", session.ProjectLsParams{}, &list); err != nil {
		return "", nil, link.NodeCallError(host, fmt.Errorf("project.ls: %w", err))
	}
	p, found := (project.File{Projects: list.Projects}).Find(name)
	if !found {
		peerMode, err := peerModeOn(ctx, peer, host)
		if err != nil {
			return "", nil, err
		}
		if _, ok := containerProjectHere(deps, name, peerMode); ok {
			return projecthost.Work, nil, nil
		}
		return "", nil, &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("project %q is not on %s", name, host),
			Hint: fmt.Sprintf("run: op project launch %s/%s or pass --dir", host, name)}
	}
	if p.Host != "" {
		return "", nil, containerProjectError(name)
	}
	if p.Dir == "" && p.Git != nil {
		peerMode, err := peerModeOn(ctx, peer, host)
		if err != nil {
			return "", nil, err
		}
		if session.EffectiveWorkerMode(p.Workers, peerMode).Contained() {
			return projecthost.Work, nil, nil
		}
		return "", &session.StartGit{Git: *p.Git, Project: p.Name}, nil
	}
	if p.Dir == "" {
		return "", nil, &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("project %q has no folder on %s", name, host),
			Hint: fmt.Sprintf("run on %s: op project set %s --dir <dir>", host, name)}
	}
	return p.Dir, nil, nil
}

// peerModeOn reads host's worker mode from node.stats {} on an open connection. Absent workers means host.
func peerModeOn(ctx context.Context, peer *client.Conn, host string) (workers.Mode, error) {
	var st struct {
		Workers string `json:"workers"`
	}
	if err := peer.Call(ctx, "node.stats", struct{}{}, &st); err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) && perr.Code == protocol.CodeUnknownMethod {
			return workers.Host, nil
		}
		return "", link.NodeCallError(host, fmt.Errorf("node.stats: %w", err))
	}
	if m, err := workers.Valid(st.Workers); err == nil {
		return m, nil
	}
	return workers.Host, nil
}

func peerWorkerMode(deps base.Deps, host, trace string) (workers.Mode, error) {
	ctx := context.Background()
	peer, err := link.ConnectHost(ctx, deps, host, trace)
	if err != nil {
		return "", err
	}
	defer peer.Close()
	return peerModeOn(ctx, peer, host)
}

// containerProjectHere reports a project of this node's registry that starts contained (container or vm) workers from a Git source.
// The peer never reads the folder of such a start, so the peer need not hold the project.
func containerProjectHere(deps base.Deps, name string, peerMode workers.Mode) (project.Project, bool) {
	file, err := project.Load(deps.StateDir)
	if err != nil {
		return project.Project{}, false
	}
	p, found := file.Find(name)
	return p, found && session.EffectiveWorkerMode(p.Workers, peerMode).Contained() && p.Git != nil
}

func containerProjectError(name string) error {
	return base.Usage("run: op project launch "+name, "project %q runs in a container host; op start is not its door", name)
}
