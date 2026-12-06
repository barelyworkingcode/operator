package vault

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"

	"errors"
	"fmt"
	"runtime"
	"strings"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/session"
)

func OrEmpty(b []hosts.SecretBinding) []hosts.SecretBinding {
	if b == nil {
		return []hosts.SecretBinding{}
	}
	return b
}

func BindingHow(b hosts.SecretBinding) string {
	if b.Deliver == hosts.DeliverEnv {
		return "env " + b.Env
	}
	return "fd 3"
}

// SecretLines is one "secret: <name> (<how>)" line per binding.
func SecretLines(bindings []hosts.SecretBinding) string {
	var sb strings.Builder
	for _, b := range bindings {
		fmt.Fprintf(&sb, "secret: %s (%s)\n", b.Name, BindingHow(b))
	}
	return sb.String()
}

// ReadSecrets reads every binding from deps.Secrets. ownerKind ("host" or "project")
// and ownerName format the missing-secret message.
func ReadSecrets(deps base.Deps, ownerKind, ownerName string, bindings []hosts.SecretBinding) ([]session.Secret, error) {
	if len(bindings) == 0 {
		return nil, nil
	}
	if deps.Secrets == nil {
		return nil, base.Failed("run: op secret ls", "this machine has no secret store")
	}
	out := make([]session.Secret, 0, len(bindings))
	for _, b := range bindings {
		v, err := deps.Secrets.Get(b.Name)
		switch {
		case errors.Is(err, secret.ErrNotFound):
			return nil, &base.Error{
				Message: fmt.Sprintf("secret %q, bound to %s %q, is not stored", b.Name, ownerKind, ownerName),
				Hint:    "run: op secret add " + b.Name, Code: base.CodeNotFound,
			}
		case err != nil:
			return nil, SecretFailure(err)
		}
		out = append(out, session.Secret{Name: b.Name, Deliver: b.Deliver, Env: b.Env, Value: v})
	}
	return out, nil
}

// ParseEnvBinding parses <name>=env:<VAR> and validates both the secret and variable names.
func ParseEnvBinding(spec, formatHint, formatMsg, envHint string) (name, env string, err error) {
	name, rest, ok := strings.Cut(spec, "=")
	env, isEnv := strings.CutPrefix(rest, "env:")
	if !ok || !isEnv || env == "" {
		return "", "", base.Usage(formatHint, "%s", formatMsg)
	}
	if err := secret.ValidName(name); err != nil {
		return "", "", base.Usage("a secret name uses a-z, 0-9 and -", "%v", err)
	}
	if err := secret.ValidEnvName(env); err != nil {
		return "", "", base.Usage(envHint, "%v", err)
	}
	return name, env, nil
}

// BoundSecrets reads the host's bound secrets from the store, to send in a start or resume.
func BoundSecrets(deps base.Deps, host string) ([]session.Secret, error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return nil, err
	}
	h, ok := file.Find(host)
	if !ok {
		return nil, hostenv.HostNotFound(host)
	}
	return ReadSecrets(deps, "host", host, h.Secrets)
}

// HostHoldsSecrets is true for a host of hosts.json with bound secrets.
func HostHoldsSecrets(deps base.Deps, host string) (bool, error) {
	if host == hosts.Local {
		return false, nil
	}
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return false, err
	}
	h, ok := file.Find(host)
	return ok && len(h.Secrets) > 0, nil
}

// CheckBindings refuses a set that leaves two secrets on descriptor 3, or two on one variable.
// It names the secrets, never a value, and runs before any write, so a refused call changes nothing.
func CheckBindings(existing, added []hosts.SecretBinding) error {
	var final []hosts.SecretBinding
	for _, b := range existing {
		replaced := false
		for _, a := range added {
			replaced = replaced || a.Name == b.Name
		}
		if !replaced {
			final = append(final, b)
		}
	}
	final = append(final, added...)
	fd, envs := "", map[string]string{}
	for _, b := range final {
		switch b.Deliver {
		case hosts.DeliverFD:
			if fd != "" {
				return base.Usage(fmt.Sprintf("bind %s or %s with =env:VAR", fd, b.Name), "a host takes at most one secret on descriptor 3: %s and %s", fd, b.Name)
			}
			fd = b.Name
		case hosts.DeliverEnv:
			if other, taken := envs[b.Env]; taken {
				return base.Usage(fmt.Sprintf("give %s or %s another variable", other, b.Name), "secrets %s and %s are both bound to variable %s", other, b.Name, b.Env)
			}
			envs[b.Env] = b.Name
		}
	}
	return nil
}

// RefuseFDOnWindows refuses a descriptor-3 binding for a host that runs Windows, where a harness
// has no descriptor 3. One such binding refuses the call, before the store is read or written.
func RefuseFDOnWindows(h hosts.Host, bindings []hosts.SecretBinding) error {
	windows := h.Node != nil && h.Node.OS == hosts.OSWindows
	if h.Kind == hosts.KindLocal && runtime.GOOS == "windows" {
		windows = true
	}
	if !windows {
		return nil
	}
	for _, b := range bindings {
		if b.Deliver == hosts.DeliverFD {
			return base.Usage("bind it with --secret "+b.Name+"=env:VAR",
				"host %q runs Windows, and a secret on descriptor 3 cannot reach a harness there", h.Name)
		}
	}
	return nil
}
