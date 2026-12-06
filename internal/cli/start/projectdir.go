package start

import (
	"context"
	"fmt"
	"maps"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/topic"
	"barelyworkingcode/operator/internal/workers"
)

// defaultDir fills --dir from a project's folder on the target host when the call leaves --dir out.
// The project is --project, else the project of the open topic the calling PM leads. A failed topic
// lookup leaves the call as it was; an explicit --project fails loudly.
func defaultDir(deps base.Deps, c base.Call) (base.Call, *session.StartGit, *project.Project, error) {
	if dir, ok := c.Flags["--dir"]; ok && dir != "" {
		return c, nil, nil, nil
	}
	name, explicit := c.Flags["--project"]
	if !explicit {
		name = leadOpenTopicProject(deps, c)
		if name == "" {
			return c, nil, nil, nil
		}
	}
	host := c.Args[0]
	if err := project.ValidName(name); err != nil {
		if explicit {
			return c, nil, nil, base.Usage(err.Error(), "invalid project name %q", name)
		}
		return c, nil, nil, nil
	}
	// Skip target lookup when a local project record disallows host; prepareStart emits the refusal.
	if file, err := project.Load(deps.StateDir); err == nil {
		if p, found := file.Find(name); found && !p.AllowsHost(host) {
			return c, nil, nil, nil
		}
	}
	dir, git, peerProject, err := projectDirOn(deps, c, host, name)
	if err != nil {
		if explicit {
			return c, nil, nil, err
		}
		return c, nil, nil, nil
	}
	if dir == "" {
		return c, git, peerProject, nil
	}
	out := c
	out.Flags = maps.Clone(c.Flags)
	if out.Flags == nil {
		out.Flags = map[string]string{}
	}
	out.Flags["--dir"] = dir
	return out, git, peerProject, nil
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

func projectDirOn(deps base.Deps, c base.Call, host, name string) (string, *session.StartGit, *project.Project, error) {
	if host == hosts.Local {
		var plan session.ProjectPlanResult
		if err := link.CallLocal(deps, c, "project.plan", session.ProjectPlanParams{Name: name}, &plan); err != nil {
			return "", nil, nil, err
		}
		if plan.Project.Host != "" {
			return "", nil, nil, containerProjectError(name)
		}
		return plan.Dir, nil, nil, nil
	}
	ctx := context.Background()
	peer, err := link.ConnectHost(ctx, deps, host, c.Trace)
	if err != nil {
		return "", nil, nil, err
	}
	defer peer.Close()
	var list session.ProjectLsResult
	if err := peer.Call(ctx, "project.ls", session.ProjectLsParams{}, &list); err != nil {
		return "", nil, nil, link.NodeCallError(host, fmt.Errorf("project.ls: %w", err))
	}
	p, found := (project.File{Projects: list.Projects}).Find(name)
	if !found {
		peerMode, err := sessions.PeerWorkerMode(ctx, peer, host)
		if err != nil {
			return "", nil, nil, err
		}
		if _, ok := containerProjectHere(deps, name, peerMode); ok {
			return projecthost.Work, nil, nil, nil
		}
		return "", nil, nil, &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("project %q is not on %s", name, host),
			Hint: fmt.Sprintf("run: op project launch %s/%s or pass --dir", host, name)}
	}
	if p.Host != "" {
		return "", nil, nil, containerProjectError(name)
	}
	if p.Dir == "" && p.Git != nil {
		peerMode, err := sessions.PeerWorkerMode(ctx, peer, host)
		if err != nil {
			return "", nil, nil, err
		}
		if session.EffectiveWorkerMode(p.Workers, peerMode).Contained() {
			return projecthost.Work, nil, &p, nil
		}
		return "", &session.StartGit{Git: *p.Git, Project: p.Name}, nil, nil
	}
	if p.Dir == "" {
		return "", nil, nil, &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("project %q has no folder on %s", name, host),
			Hint: fmt.Sprintf("run on %s: op project set %s --dir <dir>", host, name)}
	}
	return p.Dir, nil, nil, nil
}

func peerWorkerMode(deps base.Deps, host, trace string) (workers.Mode, error) {
	ctx := context.Background()
	peer, err := link.ConnectHost(ctx, deps, host, trace)
	if err != nil {
		return "", err
	}
	defer peer.Close()
	return sessions.PeerWorkerMode(ctx, peer, host)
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
