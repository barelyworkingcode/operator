package vault

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/session"
)

// ProjectSecrets reads p's env bindings from deps.Secrets, checking for duplicates when check is true.
func ProjectSecrets(deps base.Deps, p project.Project, check bool) ([]session.Secret, error) {
	if len(p.Bindings) == 0 {
		return nil, nil
	}
	bindings := make([]hosts.SecretBinding, 0, len(p.Bindings))
	for _, b := range p.Bindings {
		bindings = append(bindings, hosts.SecretBinding{Name: b.Secret, Deliver: hosts.DeliverEnv, Env: b.Env})
	}
	if check {
		if err := CheckBindings(nil, bindings); err != nil {
			return nil, err
		}
	}
	return ReadSecrets(deps, "project", p.Name, bindings)
}

// WorkerSecrets reads the named project's env bindings for a worker start or resume.
func WorkerSecrets(deps base.Deps, projects []project.Project, key string) ([]session.Secret, error) {
	p, ok := (project.File{Projects: projects}).Find(key)
	if !ok {
		return nil, nil
	}
	return ProjectSecrets(deps, p, true)
}
