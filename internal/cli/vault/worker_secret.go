package vault

import (
	"errors"
	"fmt"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/session"
)

// WorkerSecrets reads the named project's env bindings for a worker start or resume.
func WorkerSecrets(deps base.Deps, projects []project.Project, key string) ([]session.Secret, error) {
	p, ok := (project.File{Projects: projects}).Find(key)
	if !ok || len(p.Bindings) == 0 {
		return nil, nil
	}
	if deps.Secrets == nil {
		return nil, base.Failed("run: op secret ls", "this machine has no secret store")
	}
	bindings := make([]hosts.SecretBinding, 0, len(p.Bindings))
	for _, b := range p.Bindings {
		bindings = append(bindings, hosts.SecretBinding{Name: b.Secret, Deliver: hosts.DeliverEnv, Env: b.Env})
	}
	if err := CheckBindings(nil, bindings); err != nil {
		return nil, err
	}
	out := make([]session.Secret, 0, len(bindings))
	for _, b := range bindings {
		value, err := deps.Secrets.Get(b.Name)
		switch {
		case errors.Is(err, secret.ErrNotFound):
			return nil, &base.Error{
				Message: fmt.Sprintf("secret %q, bound to project %q, is not stored", b.Name, p.Name),
				Hint:    "run: op secret add " + b.Name, Code: base.CodeNotFound,
			}
		case err != nil:
			return nil, SecretFailure(err)
		}
		out = append(out, session.Secret{Name: b.Name, Deliver: b.Deliver, Env: b.Env, Value: value})
	}
	return out, nil
}
