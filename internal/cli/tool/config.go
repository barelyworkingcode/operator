package tool

import (
	"fmt"
	"os"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/tools"
)

func configVerb(deps base.Deps) base.Verb {
	args := []base.Arg{{Name: "tool", Required: true}, {Name: "config", Required: true}}
	projectFlag := base.Flag{Name: "--project", Value: "project", Summary: "store or remove this configuration on a project instead of globally"}
	return base.Verb{Name: "config", Summary: "edit global or project-scoped named tool configurations on the chief; requires login", Usage: "op tool config <add|rm|default> ...", Subs: []base.Verb{
		{Name: "add", Summary: "add or replace a configuration", Usage: "op tool config add <tool> <config> [--project <project>] [--model <m>] [--arg <a>]... [--env NAME=value]... [--file <name>=<path>]... [--secret <name>=env:<VAR>]... [--models-from openai=<url>|anthropic[=<url>]] [--default] [--json]", Args: args, Flags: []base.Flag{
			projectFlag,
			{Name: "--model", Value: "model", Summary: "default model"},
			{Name: "--arg", Value: "arg", Repeat: true, Summary: "one launch argument"},
			{Name: "--env", Value: "NAME=value", Repeat: true, Summary: "plain environment value, shown in tool listings"},
			{Name: "--file", Value: "name=path", Repeat: true, Summary: "plain configuration file for pi; keys belong in bound secrets"},
			{Name: "--secret", Value: "name=env:VAR", Repeat: true, Summary: "bind a stored secret to an environment variable"},
			{Name: "--models-from", Value: "kind[=url]", Summary: "check the model of a start against this provider's list: openai=<url> (the server's /models) or anthropic[=<url>] (needs a secret bound to ANTHROPIC_API_KEY)"},
			{Name: "--default", Summary: "make this the default configuration"},
		}, Handler: configChange(deps, "put")},
		{Name: "rm", Summary: "remove a configuration", Usage: "op tool config rm <tool> <config> [--project <project>] [--json]", Args: args, Flags: []base.Flag{projectFlag}, Handler: configChange(deps, "rm")},
		{Name: "default", Summary: "choose the default configuration", Usage: "op tool config default <tool> <config> [--json]", Args: args, Handler: configChange(deps, "default")},
	}}
}

func configChange(deps base.Deps, verb string) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		tool, name := c.Args[0], c.Args[1]
		for _, v := range []string{tool, name} {
			if err := session.ValidName(v); err != nil {
				return base.Result{}, base.Usage(err.Error(), "invalid name %q", v)
			}
		}
		proj := c.Flags["--project"]
		if proj != "" {
			if err := project.ValidName(proj); err != nil {
				return base.Result{}, base.Usage("a project name uses a-z, 0-9 and -, starts with a letter or digit, up to 41 characters", "%v", err)
			}
		}
		var params any = session.ToolConfigParams{Tool: tool, Config: name, Project: proj}
		if verb == "put" {
			_, makeDefault := c.Flags["--default"]
			if proj != "" && makeDefault {
				return base.Result{}, base.Usage("remove --default when using --project", "--default cannot be combined with --project")
			}
			if len(c.Lists["--file"]) > 0 {
				h, err := toolHost(deps, hosts.Local)
				if err != nil {
					return base.Result{}, err
				}
				nonPi := tool == "shell"
				for _, record := range h.Tools {
					if record.Name == tool {
						nonPi = nonPi || record.Adapter != "pi-rpc"
						break
					}
				}
				if nonPi {
					return base.Result{}, base.Usage("use --file with a pi tool", "--file needs a pi tool")
				}
			}
			model := c.Flags["--model"]
			if err := session.ValidModel(model); err != nil {
				return base.Result{}, base.Usage(err.Error(), "invalid model %q", model)
			}
			var bindings []hosts.ConfigSecret
			for _, raw := range c.Lists["--secret"] {
				name, env, ok := strings.Cut(raw, "=env:")
				if !ok {
					return base.Result{}, base.Usage("use --secret <name>=env:<VAR>", "a configuration secret requires an environment variable")
				}
				bindings = append(bindings, hosts.ConfigSecret{Secret: name, Env: env})
			}
			models, err := parseModelsFrom(c.Flags["--models-from"], bindings)
			if err != nil {
				return base.Result{}, err
			}
			var files []hosts.ConfigFile
			for _, raw := range c.Lists["--file"] {
				filename, path, ok := strings.Cut(raw, "=")
				if !ok || path == "" {
					return base.Result{}, base.Usage("use --file <name>=<path>", "invalid configuration file argument")
				}
				files = append(files, hosts.ConfigFile{Name: filename})
				if err := (hosts.ToolConfig{Name: name, Files: files, Env: c.Lists["--env"]}).Validate(); err != nil {
					return base.Result{}, base.Usage("use valid configuration files", "%v", err)
				}
				content, err := os.ReadFile(path)
				if err != nil {
					return base.Result{}, &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("cannot read %s: %v", path, err)}
				}
				files[len(files)-1].Content = string(content)
			}
			if err := (hosts.ToolConfig{Name: name, Files: files, Env: c.Lists["--env"]}).Validate(); err != nil {
				return base.Result{}, base.Usage("use valid configuration files", "%v", err)
			}
			params = session.ToolConfigPutParams{Tool: tool, Project: proj, Config: hosts.ToolConfig{Name: name, Files: files, Secrets: bindings, Model: model, Args: c.Lists["--arg"], Env: c.Lists["--env"], Models: models}, Default: makeDefault}
		}
		var result session.ToolConfigResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "tool.config."+verb, params, &result); err != nil {
			return base.Result{}, err
		}
		text := fmt.Sprintf("%s: configuration %s %s; default %s\n", tool, name, verb, result.Default)
		if proj != "" {
			text = fmt.Sprintf("%s: configuration %s %s on project %s\n", tool, name, verb, proj)
		}
		if verb == "rm" {
			affected := sessionsForRemoval(deps, c.Trace, hosts.Local, tool, name)
			doc := struct {
				session.ToolConfigResult
				removalSessions
			}{result, affected}
			return base.Result{Text: text + affected.text(hosts.Local, tool, name), Data: doc}, nil
		}
		return base.Result{Text: text, Data: result}, nil
	}
}

// parseModelsFrom reads openai=<url> or anthropic[=<url>]. "" is no models source.
func parseModelsFrom(v string, bindings []hosts.ConfigSecret) (*hosts.ModelSource, error) {
	if v == "" {
		return nil, nil
	}
	kind, url, _ := strings.Cut(v, "=")
	switch kind {
	case tools.ModelsOpenAI:
		if url == "" {
			return nil, base.Usage("use --models-from openai=<url>, such as openai=http://modelbox.lan:8888/v1", "an openai models source needs a URL")
		}
	case tools.ModelsAnthropic:
		bound := false
		for _, b := range bindings {
			bound = bound || b.Env == tools.AnthropicKeyEnv
		}
		if !bound {
			return nil, base.Usage("add --secret <name>=env:ANTHROPIC_API_KEY", "an anthropic models source needs a secret bound to ANTHROPIC_API_KEY in the same configuration")
		}
	default:
		return nil, base.Usage("use openai=<url> or anthropic[=<url>]", "unknown models source %q", kind)
	}
	if err := tools.CheckModelsURL(kind, url); err != nil {
		return nil, base.Usage("use an https URL, or http to 127.0.0.1, ::1 or localhost", "%v", err)
	}
	src := &hosts.ModelSource{Kind: kind, URL: url}
	if err := (hosts.ToolConfig{Name: "check", Secrets: bindings, Models: src}).Validate(); err != nil {
		return nil, base.Usage("use an http or https URL without credentials", "%v", err)
	}
	return src, nil
}

func configurationText(t hosts.Tool) string {
	var b strings.Builder
	for _, c := range t.Configs {
		fmt.Fprintf(&b, "  %s", c.Name)
		if c.Name == t.Default {
			b.WriteString(" (default)")
		}
		if c.Model != "" {
			fmt.Fprintf(&b, "  model %s", c.Model)
		}
		if len(c.Args) > 0 {
			fmt.Fprintf(&b, "  args %s", quoteArgs(c.Args))
		}
		if len(c.Env) > 0 {
			fmt.Fprintf(&b, "  env %s", quoteArgs(c.Env))
		}
		for _, secret := range c.Secrets {
			fmt.Fprintf(&b, "  secret %s=env:%s", secret.Secret, secret.Env)
		}
		if c.Models != nil {
			fmt.Fprintf(&b, "  models %s", c.Models.Kind)
			if c.Models.URL != "" {
				fmt.Fprintf(&b, " %s", c.Models.URL)
			}
		}
		if len(c.Files) > 0 {
			names := make([]string, len(c.Files))
			for i, f := range c.Files {
				names[i] = f.Name
			}
			fmt.Fprintf(&b, "  files: %s", strings.Join(names, ", "))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func toolShow(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		host, name := c.Args[0], c.Args[1]
		h, toolsList, err := hostTools(deps, host)
		if err != nil {
			return base.Result{}, err
		}
		if name == "shell" {
			text := "shell  built in  terminal\n"
			for _, t := range toolsList {
				if t.Name == name {
					text += fmt.Sprintf("record shell ignored: shell is built in; op tool rm %s shell\n", host)
					break
				}
			}
			return base.Result{Text: text, Data: map[string]any{"name": "shell", "adapter": "terminal", "builtin": true}}, nil
		}
		for _, t := range toolsList {
			if t.Name == name {
				text := fmt.Sprintf("%s  %s  %s  %s\n", t.Name, t.Path, t.Version, t.Adapter)
				if len(t.Args) > 0 {
					text += "args " + quoteArgs(t.Args) + "\n"
				}
				if t.Dir != "" {
					text += "dir " + t.Dir + "\n"
				}
				return base.Result{Text: text + configurationText(t), Data: t}, nil
			}
		}
		addHost := host
		if h.Kind == hosts.KindNode {
			addHost = hosts.Local
		}
		return base.Result{}, &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("tool %s is not installed on %s", name, host), Hint: "op tool add " + addHost + " " + name}
	}
}
