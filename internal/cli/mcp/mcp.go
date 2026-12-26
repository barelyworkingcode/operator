// Package mcp is op mcp add|ls|rm|call|use: the chief's registry of MCP servers, each run by the node it names.
package mcp

import (
	"encoding/json"
	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mcp"
)

type added struct {
	Node string     `json:"node"`
	MCP  mcp.Status `json:"mcp"`
}

type listed struct {
	Node     string             `json:"node"`
	MCPs     []mcp.Status       `json:"mcps"`
	Listener mcp.ListenerStatus `json:"listener"`
}

type removed struct {
	Node    string `json:"node"`
	Removed string `json:"removed"`
}

func Verb(deps base.Deps) base.Verb {
	nameArg := base.Arg{Name: "name", Summary: "the MCP's name: a-z, 0-9 and -, up to 41 characters", Required: true}
	return base.Verb{
		Name:    "mcp",
		Summary: "register the MCP servers the chief keeps and its nodes run",
		Usage:   "op mcp <add|ls|rm|call|use> ...",
		Subs: []base.Verb{
			{
				Name:    "add",
				Summary: "register an MCP server and start it",
				Usage:   "op mcp add <name> [--node <node>] [--] <command> [<arg>...] [--json]\nop mcp add <name> [--node <node>] --url <url> [--secret <name>[=header:<H>]] [--json]",
				Args: []base.Arg{
					nameArg,
					{Name: "command", Summary: "the program to run, then its arguments; the node keeps them in mcp.json, so put no secret there", Variadic: true},
				},
				Flags: []base.Flag{
					{Name: "--node", Value: "node", Summary: "the node that runs it; the chief keeps the entry and checks every call (default: the chief itself)"},
					{Name: "--url", Value: "url", Summary: "the HTTP MCP endpoint (HTTPS or loopback HTTP); replaces the command"},
					{Name: "--secret", Value: "name[=header:<H>]", Summary: "stored secret name for Bearer authentication, or for a custom HTTP header; requires --url"},
				},
				Handler: add(deps),
			},
			{
				Name:    "ls",
				Summary: "list the MCP servers, their state and their tools",
				Usage:   "op mcp ls [--json]",
				Handler: ls(deps),
			},
			{
				Name:    "bridge",
				Hidden:  true,
				Summary: "serve one granted MCP to an agent over stdio (a project container's agent runs this)",
				Usage:   "op mcp bridge <name>",
				Args:    []base.Arg{nameArg},
				Handler: bridge(deps),
			},
			{
				Name:    "call",
				Summary: "call one tool of a registered MCP server and print its result",
				Usage:   "op mcp call <mcp> <tool> [<arguments>] [--json]",
				Args: []base.Arg{
					{Name: "mcp", Summary: "the MCP's name", Required: true},
					{Name: "tool", Summary: "the tool to call", Required: true},
					{Name: "arguments", Summary: "the tool's arguments: one JSON object"},
				},
				Handler: call(deps),
			},
			{
				Name:    "use",
				Summary: "list or call the tools your project is granted on an MCP",
				Usage:   "op mcp use <mcp> [<tool> [<arguments>]] [--json]",
				Args: []base.Arg{
					{Name: "mcp", Summary: "the MCP's name", Required: true},
					{Name: "tool", Summary: "the tool to call; without it, list the granted tools"},
					{Name: "arguments", Summary: "the tool's arguments: one JSON object"},
				},
				Handler: use(deps),
			},
			{
				Name:    "rm",
				Summary: "stop an MCP server and remove it",
				Usage:   "op mcp rm <name> [--json]",
				Args:    []base.Arg{nameArg},
				Handler: rm(deps),
			},
		},
	}
}

func add(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		p := mcp.PutParams{Name: c.Args[0], Command: c.Args[1:], Node: c.Flags["--node"]}
		const hint = "run: op help mcp add"
		if url, ok := c.Flags["--url"]; ok {
			if url == "" {
				return base.Result{}, base.Usage(hint, "--url needs a nonempty URL")
			}
			p.URL = url
		}
		if spec, ok := c.Flags["--secret"]; ok {
			name, header, err := parseSecretSpec(spec)
			if err != nil {
				return base.Result{}, err
			}
			p.Secret, p.SecretHeader = name, header
		}
		if err := mcp.Validate(mcp.Entry{Name: p.Name, Command: p.Command, URL: p.URL, Secret: p.Secret, SecretHeader: p.SecretHeader, Node: p.Node}); err != nil {
			return base.Result{}, base.Usage(hint, "%v", err)
		}
		var res mcp.PutResult
		if err := link.AskedLocal(deps, c, "mcp.put", p, &res); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: fmt.Sprintf("%s  %s\n", res.MCP.Name, res.MCP.State), Data: added{Node: hosts.Local, MCP: res.MCP}}, nil
	}
}

func parseSecretSpec(spec string) (name, header string, err error) {
	name, suffix, custom := strings.Cut(spec, "=")
	if custom {
		var ok bool
		header, ok = strings.CutPrefix(suffix, "header:")
		if !ok || header == "" {
			return "", "", base.Usage("run: op help mcp add", "--secret takes a name or name=header:<H>")
		}
	}
	if name == "" {
		return "", "", base.Usage("run: op help mcp add", "--secret needs a secret name")
	}
	return name, header, nil
}

func ls(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		var res mcp.LsResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "mcp.ls", struct{}{}, &res); err != nil {
			return base.Result{}, err
		}
		var b strings.Builder
		if len(res.MCPs) == 0 {
			b.WriteString("no MCP servers registered; add one: op mcp add <name> <command>\n")
		}
		for _, m := range res.MCPs {
			fmt.Fprintf(&b, "%s  %s  ", m.Name, m.State)
			if m.URL != "" {
				b.WriteString(m.URL)
				if m.Secret != "" {
					fmt.Fprintf(&b, "  secret %s", m.Secret)
					if m.SecretHeader != "" {
						fmt.Fprintf(&b, "=header:%s", m.SecretHeader)
					}
				}
			} else {
				b.WriteString(strings.Join(m.Command, " "))
			}
			if m.Node != "" {
				fmt.Fprintf(&b, "  node %s", m.Node)
			}
			if m.State == mcp.StateReady {
				fmt.Fprintf(&b, "  %d tools", len(m.Tools))
			} else if m.Error != "" {
				fmt.Fprintf(&b, "  (%s)", m.Error)
			}
			b.WriteByte('\n')
		}
		if l := res.Listener; l.State != "" && l.State != "off" {
			fmt.Fprintf(&b, "listener  %s", l.State)
			if l.Name != "" {
				fmt.Fprintf(&b, "  %s:%d  %d connections", l.Name, l.Port, l.Conns)
			}
			if l.Error != "" {
				fmt.Fprintf(&b, "  (%s)", l.Error)
			}
			if l.Hint != "" {
				fmt.Fprintf(&b, "  %s", l.Hint)
			}
			b.WriteByte('\n')
		}
		return base.Result{Text: b.String(), Data: listed{Node: hosts.Local, MCPs: res.MCPs, Listener: res.Listener}}, nil
	}
}

func rm(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		var res mcp.RmResult
		if err := link.CallNode(deps, hosts.Local, c.Trace, "mcp.rm", mcp.RmParams{Name: name}, &res); err != nil {
			return base.Result{}, err
		}
		return base.Result{Text: "removed " + name + "\n", Data: removed{Node: hosts.Local, Removed: name}}, nil
	}
}

type called struct {
	Node   string          `json:"node"`
	MCP    string          `json:"mcp"`
	Tool   string          `json:"tool"`
	Result json.RawMessage `json:"result"`
}

func call(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		p := mcp.CallAsParams{MCP: c.Args[0], Tool: c.Args[1]}
		if len(c.Args) > 2 {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal([]byte(c.Args[2]), &obj); err != nil || obj == nil {
				return base.Result{}, base.Usage("run: op help mcp call", "arguments must be a JSON object")
			}
			p.Arguments = json.RawMessage(c.Args[2])
		}
		var res json.RawMessage
		if err := link.CallNode(deps, hosts.Local, c.Trace, "mcp.call", p, &res); err != nil {
			return base.Result{}, err
		}
		return callResult(res, called{Node: hosts.Local, MCP: p.MCP, Tool: p.Tool, Result: res}), nil
	}
}

// callResult prints the text items of a tools/call result and exits 1 when the result is an error.
func callResult(res json.RawMessage, data any) base.Result {
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	_ = json.Unmarshal(res, &out)
	var b strings.Builder
	for _, item := range out.Content {
		if item.Type == "text" {
			b.WriteString(item.Text + "\n")
		}
	}
	r := base.Result{Text: b.String(), Data: data}
	if out.IsError {
		r.Exit = 1
	}
	return r
}
