package project

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mcp"
	"barelyworkingcode/operator/internal/project"
)

type grantChanged struct {
	Node       string     `json:"node"`
	Project    string     `json:"project"`
	MCP        string     `json:"mcp"`
	Before     []mcp.Rule `json:"before"`
	After      []mcp.Rule `json:"after"`
	Credential string     `json:"credential,omitempty"` // shown once, by the verb that minted it
}

type grantsListed struct {
	Node    string     `json:"node"`
	Project string     `json:"project"`
	Rules   []mcp.Rule `json:"rules"`
}

type credentialRotated struct {
	Node       string `json:"node"`
	Project    string `json:"project"`
	Credential string `json:"credential"`
}

const shownOnce = "This credential is shown once. This node keeps only its hash; copy it now."

func grantVerbs(deps base.Deps) []base.Verb {
	projectArg := base.Arg{Name: "project", Summary: "the project name", Required: true}
	mcpArg := base.Arg{Name: "mcp", Summary: "the MCP's registered name", Required: true}
	return []base.Verb{
		{
			Name:    "grant",
			Summary: "let a project use an MCP's tools, take one away, or list them",
			Usage:   "op project grant add|rm|ls ...",
			Subs: []base.Verb{
				{
					Name:    "add",
					Summary: "let a project use an MCP's tools",
					Usage:   "op project grant add <project> <mcp> [--read] [--tool <name>]... [--context <key>=<value>[,<value>...]]... [--json]",
					Args:    []base.Arg{projectArg, mcpArg},
					Flags: []base.Flag{
						{Name: "--read", Summary: "grant only the tools the MCP marks readOnlyHint: true"},
						{Name: "--tool", Value: "name", Repeat: true, Summary: "grant only this tool"},
						{Name: "--context", Value: "key=values", Repeat: true, Summary: "set an MCP context key to a comma-separated list of values"},
					},
					Handler: grant(deps),
				},
				{
					Name:    "rm",
					Summary: "take an MCP away from a project",
					Usage:   "op project grant rm <project> <mcp> [--json]",
					Args:    []base.Arg{projectArg, mcpArg},
					Handler: revoke(deps),
				},
				{
					Name:    "ls",
					Summary: "show the MCPs a project may use",
					Usage:   "op project grant ls <project> [--json]",
					Args:    []base.Arg{projectArg},
					Handler: grants(deps),
				},
			},
		},
		{
			Name:    "rotate",
			Summary: "replace a project's MCP credential",
			Usage:   "op project rotate <project> [--json]",
			Args:    []base.Arg{projectArg},
			Handler: rotate(deps),
		},
	}
}

func checkNames(projectName, mcpName string) error {
	if err := project.ValidName(projectName); err != nil {
		return nameError(err)
	}
	if mcpName != "" {
		if err := mcp.ValidName(mcpName); err != nil {
			return base.Usage("an MCP name uses a-z, 0-9 and -", "%v", err)
		}
	}
	return nil
}

func renderRules(rules []mcp.Rule) string {
	if len(rules) == 0 {
		return "none"
	}
	parts := make([]string, len(rules))
	for i, r := range rules {
		detail := strings.Join(r.Tools, ", ")
		if len(r.Context) != 0 {
			detail += "; context " + renderContext(r.Context)
		}
		parts[i] = fmt.Sprintf("%s (%s: %s)", r.MCP, r.Access, detail)
	}
	return strings.Join(parts, "; ")
}

func renderContext(scope map[string][]string) string {
	parts := make([]string, 0, len(scope))
	for _, key := range slices.Sorted(maps.Keys(scope)) {
		parts = append(parts, key+"="+strings.Join(scope[key], ","))
	}
	return strings.Join(parts, "; ")
}

func parseGrantContext(entries []string) (map[string][]string, error) {
	scope := make(map[string][]string, len(entries))
	const hint = "run: op help project grant add"
	for _, entry := range entries {
		key, values, ok := strings.Cut(entry, "=")
		if !ok {
			return nil, base.Usage(hint, "--context needs key=value")
		}
		if _, exists := scope[key]; exists {
			return nil, base.Usage(hint, "--context keys must be unique")
		}
		scope[key] = strings.Split(values, ",")
	}
	if err := mcp.ValidContext(scope); err != nil {
		return nil, base.Usage(hint, "%v", err)
	}
	return scope, nil
}

func renderChange(verb, projectName, mcpName string, before, after []mcp.Rule) string {
	return fmt.Sprintf("%s %s for project %s\nbefore: %s\nafter:  %s\n", verb, mcpName, projectName, renderRules(before), renderRules(after))
}

func grant(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name, mcpName := c.Args[0], c.Args[1]
		if err := checkNames(name, mcpName); err != nil {
			return base.Result{}, err
		}
		access := mcp.AccessWrite
		if _, read := c.Flags["--read"]; read {
			access = mcp.AccessRead
		}
		scope, err := parseGrantContext(c.Lists["--context"])
		if err != nil {
			return base.Result{}, err
		}
		var res mcp.GrantPutResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "grant.put", mcp.GrantPutParams{Project: name, MCP: mcpName, Tools: c.Lists["--tool"], Access: access, Context: scope}, &res); err != nil {
			return base.Result{}, err
		}
		text := renderChange("granted", name, mcpName, res.Before, res.After)
		if res.Credential != "" {
			text += fmt.Sprintf("credential for %s: %s\n%s\n", name, res.Credential, shownOnce)
		}
		return base.Result{Text: text, Data: grantChanged{Node: hosts.Local, Project: name, MCP: mcpName, Before: res.Before, After: res.After, Credential: res.Credential}}, nil
	}
}

func revoke(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name, mcpName := c.Args[0], c.Args[1]
		if err := checkNames(name, mcpName); err != nil {
			return base.Result{}, err
		}
		var res mcp.GrantRmResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "grant.rm", mcp.GrantRmParams{Project: name, MCP: mcpName}, &res); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: renderChange("revoked", name, mcpName, res.Before, res.After), Data: grantChanged{Node: hosts.Local, Project: name, MCP: mcpName, Before: res.Before, After: res.After}}, nil
	}
}

func grants(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		if err := checkNames(name, ""); err != nil {
			return base.Result{}, err
		}
		var res mcp.GrantLsResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "grant.ls", mcp.GrantLsParams{Project: name}, &res); err != nil {
			return base.Result{}, err
		}
		if res.Rules == nil {
			res.Rules = []mcp.Rule{}
		}
		var b strings.Builder
		if len(res.Rules) == 0 {
			fmt.Fprintf(&b, "project %s has no grants; grant one: op project grant add %s <mcp>\n", name, name)
		}
		for _, r := range res.Rules {
			fmt.Fprintf(&b, "%s  %s  %s", r.MCP, r.Access, strings.Join(r.Tools, ", "))
			if len(r.Context) != 0 {
				fmt.Fprintf(&b, "  context %s", renderContext(r.Context))
			}
			b.WriteByte('\n')
		}
		return base.Result{Text: b.String(), Data: grantsListed{Node: hosts.Local, Project: name, Rules: res.Rules}}, nil
	}
}

func rotate(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		if err := checkNames(name, ""); err != nil {
			return base.Result{}, err
		}
		// The credential is printed here, so the owner allows it. op project launch calls credential.rotate without asking: no caller sees that one.
		if err := link.AllowSensitive(deps, c, "op project rotate "+name); err != nil {
			return base.Result{}, err
		}
		var res mcp.RotateResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "credential.rotate", mcp.RotateParams{Project: name}, &res); err != nil {
			return base.Result{}, err
		}
		text := fmt.Sprintf("rotated the credential of project %s; the old one no longer works\ncredential for %s: %s\n%s\n", name, name, res.Credential, shownOnce)
		return base.Result{Text: text, Data: credentialRotated{Node: hosts.Local, Project: name, Credential: res.Credential}}, nil
	}
}
