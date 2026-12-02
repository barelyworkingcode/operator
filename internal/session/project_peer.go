package session

import (
	"fmt"

	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/template"
	"barelyworkingcode/operator/internal/workers"
)

// EffectiveWorkerMode returns the stronger of peerMode (absent means host) and a project's workers setting.
func EffectiveWorkerMode(projectWorkers string, peerMode workers.Mode) workers.Mode {
	mode := workers.Host
	if m, err := workers.Valid(string(peerMode)); err == nil {
		mode = m
	}
	if pm, err := workers.Valid(projectWorkers); err == nil && pm.Stronger(mode) {
		mode = pm
	}
	return mode
}

// PeerStartFrame builds an ordinary start request without the project's bindings.
// With a contained effective mode, the frame carries workers and, when the project names a worker template,
// the template document loaded from stateDir.
func PeerStartFrame(stateDir string, p project.Project, mode workers.Mode) (map[string]any, *protocol.Error) {
	if p.Host != "" {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("project %q runs in a container", p.Name), Hint: "run on that machine: op project launch " + p.Name}
	}
	tool := map[string]string{"name": p.Tool}
	if p.Config != "" {
		tool["config"] = p.Config
	}
	dir := p.Dir
	if mode.Contained() && p.Git != nil {
		dir = ""
	}
	frame := map[string]any{"dir": dir, "tool": tool}
	if p.Git != nil {
		frame["git"] = StartGit{Git: *p.Git, Project: p.Name}
	}
	if mode.Contained() {
		frame["workers"] = string(mode)
		if p.WorkerTemplate != "" {
			frame["worker_template"] = p.WorkerTemplate
			def, err := template.Load(stateDir, p.WorkerTemplate)
			if err != nil {
				return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("worker template %q: %v", p.WorkerTemplate, err), Hint: "run: op template show " + p.WorkerTemplate}
			}
			frame["worker_template_def"] = def
		}
	}
	return frame, nil
}
