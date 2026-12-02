package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/serve"
)

// ProjectStartParams carries a project name and the start options. It never carries a secret value:
// the node reads each bound secret from its own store.
type ProjectStartParams struct {
	Name        string `json:"name"`
	Message     string `json:"message,omitempty"`
	SessionName string `json:"session_name,omitempty"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
}

type ProjectStartResult struct {
	StartResult
	Project string `json:"project"`
}

const defaultLaunchHint = "the default project starts with: op start local <tool> --dir <dir>"

// projectStart starts a session of the project's tool in the project's folder, with the project's
// bound secrets in the harness environment. It gives the session the bindings and no held secret.
func (m *Manager) projectStart(ctx context.Context, req serve.Request) (any, error) {
	var q ProjectStartParams
	if err := json.Unmarshal(req.Params, &q); err != nil {
		return nil, badParams(`project.start params are {"name": "<project>", "message", "session_name", "model", "effort"}`)
	}
	return m.startProject(ctx, req, q)
}

// startProject is the body of project.start after the caller is cleared and the params are read.
func (m *Manager) startProject(ctx context.Context, req serve.Request, q ProjectStartParams) (any, error) {
	if q.Name == "" || q.Name == project.Default {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "the default project is not launched", Hint: defaultLaunchHint}
	}
	proj, err := m.loadProject(q.Name)
	if err != nil {
		return nil, err
	}
	if proj.Host != "" {
		return nil, containerProjectRefusal(proj.Name)
	}
	var dir string
	useWorkdir := false
	if proj.Git != nil {
		_, pinned, err := chiefpin.Pinned(filepath.Dir(m.root))
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "cannot check chief pin: " + err.Error()}
		}
		if pinned {
			mode, _, err := m.startWorkerMode("", proj.Name, proj.Workers)
			if err != nil {
				return nil, err
			}
			useWorkdir = mode.Contained()
		}
	}
	if !useWorkdir {
		_, dir, err = expandProjectDir(proj)
		if err != nil {
			return nil, err
		}
	}
	rec, err := m.resolveStartTool(proj.Tool, proj.Config, dir, proj.Name, proj.Workers, "")
	if err != nil {
		return nil, err
	}
	if a, ok := adapter.Lookup(rec.Adapter); ok && adapter.IsTerminal(a) && len(proj.Bindings) > 0 {
		return nil, badParams("project %q has secrets and its tool %q is a terminal tool, which gets none", proj.Name, rec.Name)
	}
	secrets, err := m.projectSecrets(proj)
	if err != nil {
		return nil, err
	}
	if err := checkSecrets(secrets); err != nil {
		return nil, err
	}
	rec = proj.ToolWith(rec)
	spec, model, err := configuredTool(rec, proj.Config, m.nodeName())
	if err != nil {
		return nil, err
	}
	if q.Model != "" {
		model = q.Model
	}
	var configSecrets []Secret
	if spec.Config != "" {
		configSecrets, err = m.configSecretsFor(spec.Name, spec.Config, proj.Name)
		if err != nil {
			return nil, err
		}
	}
	p := StartParams{
		ConfigSecrets: &configSecrets,
		Dir:           dir, Message: q.Message, Name: q.SessionName,
		Tool:    spec,
		Secrets: secrets, Model: model, Effort: q.Effort, TrustDir: true, project: proj.Name,
		projectStart: true,
	}
	if proj.Git != nil {
		p.Git = &StartGit{Git: *proj.Git, Project: proj.Name}
	}
	res, err := m.startWith(ctx, req.Caller, req.Trace, p, true)
	if err != nil {
		return nil, err
	}
	switch r := res.(type) {
	case StartResult:
		return ProjectStartResult{StartResult: r, Project: proj.Name}, nil
	case TerminalStartResult:
		return ProjectStartResult{StartResult: StartResult{Name: r.Name, SessionID: r.SessionID, State: r.State, Reason: r.Reason, Dir: r.Dir}, Project: proj.Name}, nil
	}
	return res, nil
}

// containerProjectRefusal is the answer of a node-side door to a project that runs in a container:
// the machine that holds the project starts it, where Docker and the secret store are.
func containerProjectRefusal(name string) error {
	return &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("project %q runs in a container", name), Hint: "run on that machine: op project launch " + name}
}

func (m *Manager) loadProject(name string) (project.Project, error) {
	file, err := project.Load(filepath.Dir(m.root))
	if err != nil {
		return project.Project{}, projectErr(err)
	}
	proj, ok := file.Find(name)
	if !ok {
		return project.Project{}, projectErr(fmt.Errorf("project %q: %w", name, project.ErrNotFound))
	}
	if proj.Node != "" && proj.Node != m.nodeName() {
		return project.Project{}, &protocol.Error{
			Code:    protocol.CodeBadParams,
			Message: fmt.Sprintf("project %q belongs to node %s", proj.Name, proj.Node),
			Hint:    fmt.Sprintf("run: op project launch %s/%s", proj.Node, proj.Name),
		}
	}
	return proj, nil
}

// resumeSecrets binds a project session's secrets again from this node's store, so a resumed session
// keeps its environment. The held set plays no part.
func (m *Manager) resumeSecrets(name string) ([]Secret, error) {
	proj, err := m.loadProject(name)
	if err != nil {
		return nil, err
	}
	secrets, err := m.projectSecrets(proj)
	if err != nil {
		return nil, err
	}
	return secrets, checkSecrets(secrets)
}

// projectSecrets reads each bound secret from this node's own store. An error names the secret and the
// project, never a value.
func (m *Manager) projectSecrets(proj project.Project) ([]Secret, error) {
	if len(proj.Bindings) == 0 {
		return nil, nil
	}
	if m.store == nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node has no secret store", Hint: "run: op node restart"}
	}
	out := make([]Secret, 0, len(proj.Bindings))
	for _, b := range proj.Bindings {
		v, err := m.store.Get(b.Secret)
		var pathErr *secret.PathReadError
		switch {
		case errors.As(err, &pathErr):
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: pathErr.Error(), Hint: pathErr.Hint()}
		case errors.Is(err, secret.ErrNotFound):
			return nil, &protocol.Error{Code: protocol.CodeNotFound,
				Message: fmt.Sprintf("secret %q, bound to project %q, is not stored on this node", b.Secret, proj.Name),
				Hint:    "run on that node: op secret add " + b.Secret}
		case err != nil:
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot read secret %q of project %q: %v", b.Secret, proj.Name, err), Hint: "run: op secret ls"}
		}
		out = append(out, Secret{Name: b.Secret, Deliver: DeliverEnv, Env: b.Env, Value: v})
	}
	return out, nil
}
