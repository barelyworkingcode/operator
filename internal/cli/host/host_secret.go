package host

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/vault"

	"fmt"
	"slices"
	"strings"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/secret"
)

type hostBound struct {
	Host    string                `json:"host"`
	Secrets []hosts.SecretBinding `json:"secrets"`
}

func hostSetVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "set",
		Summary: "bind secrets to launches on a host, or stop binding them",
		Usage:   "op container set <name> [--secret <secret>[=env:<VAR>]]... [--no-secret <secret>]... [--json]",
		Args:    []base.Arg{{Name: "name", Summary: "the host name; local too", Required: true}},
		Flags: []base.Flag{
			{Name: "--secret", Value: "secret[=env:VAR]", Summary: "bind a stored secret: on descriptor 3, or in the variable VAR; repeatable", Repeat: true},
			{Name: "--no-secret", Value: "secret", Summary: "stop giving launches on this host this secret; the secret stays in the store; repeatable", Repeat: true},
		},
		Handler: hostSet(deps),
	}
}

func hostSet(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		specs, drops := c.Lists["--secret"], c.Lists["--no-secret"]
		if len(specs) == 0 && len(drops) == 0 {
			return base.Result{}, base.Usage("run: op help container set", "nothing to set: pass --secret <name> or --no-secret <name>")
		}
		file, err := hostenv.HostLoad(deps)
		if err != nil {
			return base.Result{}, err
		}
		h, ok := file.Find(name)
		if !ok {
			return base.Result{}, hostenv.HostNotFound(name)
		}
		if h.Container != nil && h.Container.Project != "" {
			return base.Result{}, base.Usage("a project host gets the secrets of its project: op project set "+h.Container.Project+" --secret ...",
				"host %q belongs to project %q and takes no host secrets", name, h.Container.Project)
		}
		for _, d := range drops {
			if err := secret.ValidName(d); err != nil {
				return base.Result{}, base.Usage("a secret name uses a-z, 0-9 and -", "%v", err)
			}
		}
		var bindings []hosts.SecretBinding
		for _, spec := range specs {
			b, err := parseBinding(spec)
			if err != nil {
				return base.Result{}, err
			}
			bindings = append(bindings, b)
		}
		if err := vault.RefuseFDOnWindows(h, bindings); err != nil {
			return base.Result{}, err
		}
		if len(bindings) > 0 {
			list, err := deps.Secrets.List()
			if err != nil {
				return base.Result{}, vault.SecretFailure(err)
			}
			stored := map[string]bool{}
			for _, s := range list {
				stored[s.Name] = true
			}
			for _, b := range bindings {
				if !stored[b.Name] {
					return base.Result{}, &base.Error{Message: fmt.Sprintf("no secret %q is stored", b.Name), Hint: "run: op secret add " + b.Name, Code: base.CodeNotFound}
				}
			}
		}
		if err := vault.CheckBindings(withoutSecrets(h.Secrets, drops), bindings); err != nil {
			return base.Result{}, err
		}
		for _, d := range drops {
			if err := hosts.DropSecret(deps.StateDir, name, d); err != nil {
				return base.Result{}, base.Failed("fix "+hosts.Path(deps.StateDir)+", then run the command again", "%v", err)
			}
		}
		if len(bindings) == 0 {
			return hostBoundResult(deps, name)
		}
		if err := hosts.SetSecrets(deps.StateDir, name, bindings); err != nil {
			return base.Result{}, base.Failed("fix "+hosts.Path(deps.StateDir)+", then run the command again", "%v", err)
		}
		return hostBoundResult(deps, name)
	}
}

// hostBoundResult prints the host's bindings as the file holds them now.
func hostBoundResult(deps base.Deps, name string) (base.Result, error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return base.Result{}, err
	}
	h, _ := file.Find(name)
	doc := hostBound{Host: name, Secrets: vault.OrEmpty(h.Secrets)}
	return base.Result{Text: vault.SecretLines(h.Secrets), Data: doc}, nil
}

// parseBinding reads "name" as an fd binding and "name=env:VAR" as an env binding.
func parseBinding(spec string) (hosts.SecretBinding, error) {
	name, how, hasHow := strings.Cut(spec, "=")
	if err := secret.ValidName(name); err != nil {
		return hosts.SecretBinding{}, base.Usage("a secret name uses a-z, 0-9 and -", "%v", err)
	}
	if !hasHow {
		return hosts.SecretBinding{Name: name, Deliver: hosts.DeliverFD}, nil
	}
	v, ok := strings.CutPrefix(how, "env:")
	if !ok {
		return hosts.SecretBinding{}, base.Usage("write --secret <name> or --secret <name>=env:VAR", "a binding is <name> or <name>=env:VAR")
	}
	if err := secret.ValidEnvName(v); err != nil {
		return hosts.SecretBinding{}, base.Usage("write --secret <name>=env:VAR", "%v", err)
	}
	return hosts.SecretBinding{Name: name, Deliver: hosts.DeliverEnv, Env: v}, nil
}

// withoutSecrets is the bindings that remain once the dropped names go, which is what a new binding is checked against.
func withoutSecrets(bound []hosts.SecretBinding, drops []string) []hosts.SecretBinding {
	var kept []hosts.SecretBinding
	for _, b := range bound {
		if !slices.Contains(drops, b.Name) {
			kept = append(kept, b)
		}
	}
	return kept
}
