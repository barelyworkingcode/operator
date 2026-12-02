package secret

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/page"
	"barelyworkingcode/operator/internal/cli/vault"

	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/notify"
	pageservice "barelyworkingcode/operator/internal/page"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/secret"
)

type secretSaved struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	Replaced  bool      `json:"replaced"`
}

type secretBinding struct {
	Host    string `json:"host"`
	Deliver string `json:"deliver"`
	Env     string `json:"env"`
}

type secretListed struct {
	secret.Info
	Bindings []secretBinding `json:"bindings"`
}

type secretRemoved struct {
	Removed string   `json:"removed"`
	Unbound []string `json:"unbound"`
}

func Verb(deps base.Deps) base.Verb {
	nameArg := base.Arg{Name: "name", Summary: "the secret name", Required: true}
	// The variadic argument exists so the dispatcher never echoes a value given by mistake.
	valueArg := base.Arg{Name: "value", Summary: "refused: the value comes on stdin or a hidden prompt", Variadic: true}
	return base.Verb{
		Name:    "secret",
		Summary: "keep secrets and see where they are bound",
		Usage:   "op secret <add|ls|rm> ...",
		Subs: []base.Verb{
			{
				Name:    "add",
				Summary: "store a secret value or record a path to a secret file",
				Usage:   "op secret add <name> [--path <file> | --replace] [--json]",
				Flags: []base.Flag{
					{Name: "--path", Value: "file", Summary: "read the secret from this file at each use"},
					{Name: "--replace", Summary: "overwrite a stored secret; later launches use the new value; not with --path"},
				},
				Args: []base.Arg{nameArg, valueArg},
				Handler: func(c base.Call) (base.Result, error) {
					_, replace := c.Flags["--replace"]
					return secretSave(deps, replace)(c)
				},
			},
			{
				Name:    "ls",
				Summary: "list secrets with their dates and bindings, never a value",
				Usage:   "op secret ls [--json]",
				Handler: secretLs(deps),
			},
			{
				Name:    "rm",
				Summary: "remove a secret and its bindings",
				Usage:   "op secret rm <name> [--yes] [--json]",
				Args:    []base.Arg{nameArg},
				Flags:   []base.Flag{{Name: "--yes", Summary: "remove without asking"}},
				Handler: secretRm(deps),
			},
		},
	}
}

func secretSave(deps base.Deps, replace bool) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		if len(c.Args) > 1 {
			return base.Result{}, base.Usage("pipe the value on stdin, or run the command in a terminal for the hidden prompt",
				"secret %s takes the value on stdin or a prompt, never as an argument", verbWord(replace))
		}
		if err := secret.ValidName(name); err != nil {
			return base.Result{}, base.Usage("a secret name uses a-z, 0-9 and -", "%v", err)
		}
		path, mapped := c.Flags["--path"]
		if mapped && replace {
			return base.Result{}, base.Usage("drop --path, or drop --replace", "--replace cannot be used with --path")
		}
		if replace {
			if err := link.AllowSensitive(deps, c, "op secret add "+name+" --replace"); err != nil {
				return base.Result{}, err
			}
		}
		if mapped {
			switch name {
			case vault.OAuthSecret, vault.ChiefOAuthSecret, pageservice.KeySecret, pageservice.SessionSecret, "pushover-token", "pushover-user":
				return base.Result{}, base.Usage("", "%s is a name op writes itself; it cannot be a path secret", name)
			}
		}
		list, err := deps.Secrets.List()
		if err != nil {
			return base.Result{}, vault.SecretFailure(err)
		}
		var have bool
		for _, info := range list {
			if info.Name == name {
				have = true
				if replace && info.Path != "" {
					return base.Result{}, vault.SecretFailure(&secret.PathReplaceError{Name: name})
				}
				break
			}
		}
		switch {
		case replace && !have:
			return base.Result{}, &base.Error{Message: fmt.Sprintf("no secret %q is stored", name), Hint: "run: op secret add " + name, Code: base.CodeNotFound}
		case !replace && have:
			return base.Result{}, &base.Error{Message: fmt.Sprintf("secret %q is already stored", name), Hint: "run: op secret add " + name + " --replace", Code: base.CodeExists}
		}
		if mapped {
			if err := addPath(deps, name, path); err != nil {
				return base.Result{}, err
			}
		} else {
			value, err := vault.ReadSecretValue(deps, name)
			if err != nil {
				return base.Result{}, err
			}
			if err := deps.Secrets.Put(name, value); err != nil {
				return base.Result{}, vault.SecretFailure(err)
			}
		}
		list, err = deps.Secrets.List()
		if err != nil {
			return base.Result{}, vault.SecretFailure(err)
		}
		doc := secretSaved{Name: name, Replaced: replace}
		for _, s := range list {
			if s.Name == name {
				doc.CreatedAt = s.CreatedAt
			}
		}
		verb := "stored"
		if replace {
			verb = "replaced"
		}
		return base.Result{Text: fmt.Sprintf("secret %s %s\n", name, verb), Data: doc}, nil
	}
}

func addPath(deps base.Deps, name, path string) error {
	if strings.HasPrefix(path, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("cannot read %s: %v", path, err)}
		}
		expanded, err := project.ExpandDir(home, path)
		if err != nil {
			return base.Usage("pass an absolute path", "%v", err)
		}
		path = expanded
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("cannot read %s: %v", path, err)}
	}
	err = deps.Secrets.AddPath(name, absolute)
	var readErr *secret.PathReadError
	if errors.As(err, &readErr) {
		reason := readErr.Err
		var pathErr *os.PathError
		if errors.As(reason, &pathErr) {
			reason = pathErr.Err
		}
		return &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("cannot read %s: %v", readErr.Path, reason)}
	}
	if err != nil {
		return vault.SecretFailure(err)
	}
	return nil
}

func verbWord(replace bool) string {
	if replace {
		return "add --replace"
	}
	return "add"
}

func secretLs(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(base.Call) (base.Result, error) {
		list, err := deps.Secrets.List()
		if err != nil {
			return base.Result{}, vault.SecretFailure(err)
		}
		file, err := hostenv.HostLoad(deps)
		if err != nil {
			return base.Result{}, err
		}
		notifyBound := pushoverBound(deps)
		docs := make([]secretListed, 0, len(list))
		var b strings.Builder
		for _, info := range list {
			d := secretListed{Info: info, Bindings: []secretBinding{}}
			var where []string
			for _, h := range file.Hosts {
				for _, bind := range h.Secrets {
					if bind.Name == info.Name {
						d.Bindings = append(d.Bindings, secretBinding{Host: h.Name, Deliver: bind.Deliver, Env: bind.Env})
						where = append(where, h.Name+" ("+vault.BindingHow(bind)+")")
					}
				}
			}
			if notifyBound[info.Name] {
				d.Bindings = append(d.Bindings, secretBinding{Host: "local", Deliver: "notify", Env: ""})
				where = append(where, "local (notify)")
			}
			if info.Name == "page-key" && page.Configured(deps) {
				d.Bindings = append(d.Bindings, secretBinding{Host: "local", Deliver: "page", Env: ""})
				where = append(where, "local (page)")
			}
			docs = append(docs, d)
			replaced, bound := "-", "-"
			if info.ReplacedAt != nil {
				replaced = info.ReplacedAt.Format(time.DateOnly)
			}
			if len(where) > 0 {
				bound = strings.Join(where, ", ")
			}
			fmt.Fprintf(&b, "%s  %s  %s  %s", info.Name, info.CreatedAt.Format(time.DateOnly), replaced, bound)
			if info.Path != "" {
				fmt.Fprintf(&b, "  path %s", info.Path)
			}
			b.WriteByte('\n')
		}
		if len(docs) == 0 {
			b.WriteString("no secrets; add one with: op secret add <name>\n")
		}
		return base.Result{Text: b.String(), Data: map[string]any{"secrets": docs}}, nil
	}
}

func secretRm(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		if err := secret.ValidName(name); err != nil {
			return base.Result{}, base.Usage("run: op secret ls", "%v", err)
		}
		file, err := hostenv.HostLoad(deps)
		if err != nil {
			return base.Result{}, err
		}
		have, err := vault.SecretStored(deps, name)
		if err != nil {
			return base.Result{}, err
		}
		if !have {
			return base.Result{}, vault.SecretFailure(secret.ErrNotFound)
		}
		bound := 0
		for _, h := range file.Hosts {
			for _, bind := range h.Secrets {
				if bind.Name == name {
					bound++
					break
				}
			}
		}
		question := fmt.Sprintf("remove secret %s and its bindings on %d host(s)?", name, bound)
		if err := base.Confirm(deps, c, "secret rm", question, "pass --yes to confirm: op secret rm "+name+" --yes"); err != nil {
			return base.Result{}, err
		}
		if err := link.AllowSensitive(deps, c, "op secret rm "+name); err != nil {
			return base.Result{}, err
		}
		if err := deps.Secrets.Delete(name); err != nil {
			return base.Result{}, vault.SecretFailure(err)
		}
		unbound := []string{}
		for _, h := range file.Hosts {
			for _, bind := range h.Secrets {
				if bind.Name != name {
					continue
				}
				if err := hosts.DropSecret(deps.StateDir, h.Name, name); err != nil {
					return base.Result{}, base.Failed("run: op container show "+h.Name, "secret %s is removed but its binding on host %s is not: %v", name, h.Name, err)
				}
				unbound = append(unbound, h.Name)
			}
		}
		sort.Strings(unbound)
		text := fmt.Sprintf("secret %s removed\n", name)
		if len(unbound) > 0 {
			text += "unbound from: " + strings.Join(unbound, ", ") + "\n"
		}
		return base.Result{Text: text, Data: secretRemoved{Removed: name, Unbound: unbound}}, nil
	}
}

// pushoverBound: the secrets in use while notify.json names pushover.
func pushoverBound(deps base.Deps) map[string]bool {
	cfg, ok, err := notify.LoadConfig(deps.StateDir)
	if err != nil || !ok || cfg.Kind != notify.KindPushover {
		return nil
	}
	return map[string]bool{"pushover-token": true, "pushover-user": true}
}
