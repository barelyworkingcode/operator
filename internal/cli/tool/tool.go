package tool

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"

	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/tools"
)

type toolAdded struct {
	Host    string     `json:"host"`
	Tool    hosts.Tool `json:"tool"`
	Updated bool       `json:"updated"`
}

type toolList struct {
	Host  string `json:"host"`
	Tools []any  `json:"tools"`
}

// listedTool is a recorded tool with the credential slots its adapter declares.
type listedTool struct {
	hosts.Tool
	Credentials []session.CredentialBrief `json:"credentials,omitempty"`
}

type toolRemoved struct {
	removalSessions
	Host    string `json:"host"`
	Removed string `json:"removed"`
}

type removalSessions struct {
	Affected     *[]string `json:"affected,omitempty"`
	AffectedNote string    `json:"affected_note,omitempty"`
}

func sessionsForRemoval(deps base.Deps, trace, host, tool, config string) removalSessions {
	var result session.PsResult
	if err := link.CallNode(deps, host, trace, "ps", session.PsParams{}, &result); err != nil {
		return removalSessions{AffectedNote: err.Error()}
	}
	affected := []string{}
	for _, row := range result.Sessions {
		if row.Tool == tool && (config == "" || row.Config == config) {
			affected = append(affected, link.SessionTarget{Host: host, Name: row.Name}.String())
		}
	}
	if host == hosts.Local {
		if cfg, joined, err := mesh.LoadConfig(deps.StateDir); err == nil && joined {
			var peers mesh.PeersResult
			if err := link.CallNode(deps, hosts.Local, trace, "mesh.peers", struct{}{}, &peers); err == nil {
				for _, p := range peers.Peers {
					if p.State != "online" || p.Name == "" || p.Name == cfg.Name {
						continue
					}
					var peerPs session.PsResult
					if err := link.CallNode(deps, p.Name, trace, "ps", session.PsParams{}, &peerPs); err != nil {
						continue
					}
					for _, row := range peerPs.Sessions {
						if row.Tool == tool && (config == "" || row.Config == config) {
							affected = append(affected, link.SessionTarget{Host: p.Name, Name: row.Name}.String())
						}
					}
				}
			}
		}
	}
	sort.Strings(affected)
	return removalSessions{Affected: &affected}
}

func (r removalSessions) text(host, tool, config string) string {
	if r.AffectedNote != "" {
		return "sessions not checked: " + r.AffectedNote + "\n"
	}
	if r.Affected == nil || len(*r.Affected) == 0 {
		return ""
	}
	label := tool
	if config != "" {
		label += " · " + config
	}
	text := fmt.Sprintf("sessions started with %s on %s: %s\n", label, host, strings.Join(*r.Affected, ", "))
	if config != "" {
		text += "they cannot resume with this configuration\n"
	}
	return text
}

func Verb(deps base.Deps) base.Verb {
	hostArg := base.Arg{Name: "host", Summary: "the host name", Required: true}
	toolArg := base.Arg{Name: "tool", Summary: "claude, codex, pi or agy, or any name with --adapter", Required: true}
	return base.Verb{
		Name:    "tool",
		Summary: "record which agent tools a host can run",
		Usage:   "op tool <add|ls|show|rm|config> ...",
		Subs: []base.Verb{
			configVerb(deps),
			{Name: "show", Summary: "show a recorded tool and its configurations", Usage: "op tool show <host> <tool> [--json]", Args: []base.Arg{hostArg, toolArg}, Handler: toolShow(deps)},
			{
				Name:    "add",
				Summary: "find a tool on a host and record it",
				Usage:   "op tool add <host> <tool> [--adapter claude|codex|pi|agy|agy-acp|terminal] [--path <path>] [--arg <arg>]... [--dir <folder>] [--json]",
				Args:    []base.Arg{hostArg, toolArg},
				Flags: []base.Flag{
					{Name: "--dir", Value: "folder", Summary: "the folder the page's New session form starts in for this tool; an absolute path on the host, a start folder only"},
					{Name: "--adapter", Value: "adapter", Summary: "the protocol the tool speaks, claude, codex, pi, agy or agy-acp, or terminal for any command-line tool; lets <tool> be any name matching " + session.NameRule},
					{Name: "--path", Value: "path", Summary: "record the tool at this path instead of looking in the host's login shell"},
					{Name: "--arg", Value: "arg", Repeat: true, Summary: "an argument for the tool's launch, after the adapter's own; one argument each, repeat for more"},
				},
				Handler: toolAdd(deps),
			},
			{
				Name:    "ls",
				Summary: "list the tools recorded for a host",
				Usage:   "op tool ls [<host>] [--json]",
				Args:    []base.Arg{{Name: "host", Summary: "the host; local by default"}},
				Handler: toolLs(deps),
			},
			{
				Name:    "rm",
				Summary: "remove a tool's record",
				Usage:   "op tool rm <host> <tool> [--json]",
				Args:    []base.Arg{hostArg, toolArg},
				Handler: toolRm(deps),
			},
		},
	}
}

func toolAdd(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		host, name, path := c.Args[0], c.Args[1], c.Flags["--path"]
		if name == "shell" {
			return base.Result{}, base.Usage("start it with: op start "+host+" shell --dir <dir>", "shell is built in")
		}
		kind := name
		adapterName, free := c.Flags["--adapter"]
		if free {
			kind = adapterName
		}
		known, ok := tools.Lookup(kind)
		if !ok {
			hint := "known tools: " + strings.Join(tools.Names(), ", ")
			if free {
				return base.Result{}, base.Usage("known adapters: "+strings.Join(tools.Adapters(), ", "), "unknown adapter %q", adapterName)
			}
			return base.Result{}, base.Usage(hint, "unknown tool %q", name)
		}
		if !free && known.AdapterOnly {
			return base.Result{}, base.Usage("pass the adapter: op tool add "+host+" "+name+" --adapter "+known.Name, "%q is an adapter, not a tool", name)
		}
		if free {
			if err := session.ValidName(name); err != nil {
				return base.Result{}, base.Usage(err.Error(), "tool name %q cannot be a command name", name)
			}
			if own, reserved := tools.Lookup(name); reserved && !own.AdapterOnly && own.Adapter != known.Adapter {
				return base.Result{}, base.Usage("use --adapter "+name+", or another name", "the name %q is the %s tool, not an alias for %s", name, name, adapterName)
			}
		}
		ctx := context.Background()
		binary := known.Name
		if known.AdapterOnly {
			binary = name // the tool has no binary of its own: the record's name is what the host is searched for
		}
		query := []protocol.ToolQuery{{Name: binary, Path: path}}
		if err := requireEntry(ctx, deps, c.Trace, host, name); err != nil {
			return base.Result{}, err
		}
		h, _, res, err := link.ProbeHost(ctx, deps, c.Trace, host, query)
		if err != nil {
			return base.Result{}, err
		}
		rec, err := toolRecord(deps, h, name, binary, path, adapterFlag(name, adapterName, free), known.Adapter, res, c)
		if err != nil {
			return base.Result{}, err
		}
		updated, err := hosts.PutTool(deps.StateDir, host, rec)
		if err != nil {
			return base.Result{}, base.Failed("fix "+hosts.Path(deps.StateDir)+", then run the command again", "record %s on host %q: %v", name, host, err)
		}
		verb := "added"
		if updated {
			verb = "updated"
		}
		text := fmt.Sprintf("%s: %s %s at %s %s\n", host, verb, name, rec.Path, rec.Version)
		return base.Result{Text: text, Data: toolAdded{Host: host, Tool: rec, Updated: updated}}, nil
	}
}

// requireEntry refuses node hosts (tools are global) and a joined peer with no host entry.
func requireEntry(ctx context.Context, deps base.Deps, trace, host, toolName string) error {
	if host == hosts.Local {
		return nil
	}
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return err
	}
	if h, ok := file.Find(host); ok {
		if h.Kind == hosts.KindNode {
			return base.Usage("tools are global: op tool add local "+toolName, "host %q is a node; tools are global", host)
		}
		return nil
	}
	conn, err := link.ConnectPeer(ctx, deps, host, trace)
	if err != nil {
		return err
	}
	if conn == nil {
		return hostenv.HostNotFound(host)
	}
	conn.Close()
	return base.Usage("tools are global: op tool add local "+toolName, "host %q is a node; tools are global", host)
}

// toolRecord turns the host's answer to the probe into the record to keep.
func toolRecord(deps base.Deps, h hosts.Host, name, binary, path, flag, adapter string, res protocol.ProbeResult, c base.Call) (hosts.Tool, error) {
	if len(res.Tools) != 1 {
		return hosts.Tool{}, base.Failed("run: op container show "+h.Name, "host %q answered probe with %d tools, not 1", h.Name, len(res.Tools))
	}
	found := res.Tools[0]
	if !found.Present {
		return hosts.Tool{}, toolMissing(h, name, binary, path, found.Error, flag)
	}
	rec := hosts.Tool{
		Name: name, Path: found.Path, Version: found.Version, Adapter: adapter, Args: c.Lists["--arg"],
		Dir: c.Flags["--dir"], AddedAt: time.Now().UTC().Truncate(time.Second),
	}
	if err := checkToolDir(rec.Dir, res.OS); err != nil {
		return hosts.Tool{}, err
	}
	return rec, nil
}

// checkToolDir: --dir names a folder on the host, so it is absolute in the host's OS.
func checkToolDir(dir, hostOS string) error {
	if dir == "" {
		return nil
	}
	if hostOS == hosts.OSWindows && hosts.IsWindowsAbs(dir) || hostOS != hosts.OSWindows && strings.HasPrefix(dir, "/") {
		return nil
	}
	return base.Usage("pass an absolute folder on the host, such as /home/dev/work or C:\\Users\\dev\\work", "--dir %q is not an absolute path on the host", dir)
}

// adapterFlag is what a retyped add needs; a terminal tool needs its adapter named.
func adapterFlag(name, adapterName string, free bool) string {
	if free && adapterName == "terminal" {
		return " --adapter " + adapterName
	}
	return hostenv.AdapterHint(name)
}

// toolMissing: name is what the owner recorded, binary what the host was searched for.
func toolMissing(h hosts.Host, name, binary, path, reason, flag string) *base.Error {
	if path != "" {
		hint := "pass the path of an executable file: op tool add " + h.Name + " " + name + flag + " --path <path>"
		if reason == "" {
			return base.Failed(hint, "cannot record %s at %s", name, path)
		}
		return base.Failed(hint, "cannot record %s: %s", name, reason)
	}
	if reason != "" {
		return base.Failed("run: op container show "+h.Name, "cannot look for %s on host %q: %s", binary, h.Name, reason)
	}
	hint := fmt.Sprintf("pass --path <path>: op tool add %s %s%s --path <path>", h.Name, name, flag)
	if h.Kind == hosts.KindContainer && h.Container != nil {
		hint += fmt.Sprintf(", or put it in the project's environment: op project set <project> --env-tool %s=<version>", binary)
	}
	msg := fmt.Sprintf("host %q has no %s in its login shell's PATH", h.Name, binary)
	return &base.Error{Message: msg, Hint: hint, Code: base.CodeNotFound}
}

func toolLs(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		host := hosts.Local
		if len(c.Args) > 0 {
			host = c.Args[0]
		}
		h, toolsList, err := hostTools(deps, host)
		if err != nil {
			return base.Result{}, err
		}
		list := []any{map[string]any{"name": "shell", "adapter": "terminal", "builtin": true}}
		var b strings.Builder
		fmt.Fprintln(&b, "shell  built in  terminal")
		for _, t := range toolsList {
			if t.Name == "shell" {
				fmt.Fprintf(&b, "record shell ignored: shell is built in; op tool rm %s shell\n", h.Name)
				continue
			}
			list = append(list, listedTool{Tool: t, Credentials: session.CredentialBriefsOf(t.Adapter)})
			line := fmt.Sprintf("%s  %s  %s  %s", t.Name, t.Path, t.Version, t.Adapter)
			if len(t.Args) > 0 {
				line += "  " + quoteArgs(t.Args)
			}
			fmt.Fprintln(&b, line)
			b.WriteString(configurationText(t))
		}
		return base.Result{Text: b.String(), Data: toolList{Host: h.Name, Tools: list}}, nil
	}
}

func toolRm(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		host, name := c.Args[0], c.Args[1]
		h, err := toolHost(deps, host)
		if err != nil {
			return base.Result{}, err
		}
		if h.Kind == hosts.KindNode {
			return base.Result{}, base.Usage("tools are global: op tool rm local "+name, "host %q is a node; tools are global", host)
		}
		recorded := false
		for _, t := range h.Tools {
			recorded = recorded || t.Name == name
		}
		if !recorded {
			return base.Result{}, &base.Error{
				Message: fmt.Sprintf("host %q has no tool %q recorded", host, name),
				Hint:    "run: op tool ls " + host, Code: base.CodeNotFound,
			}
		}
		if err := hosts.RemoveTool(deps.StateDir, host, name); err != nil {
			return base.Result{}, base.Failed("fix "+hosts.Path(deps.StateDir)+", then run the command again", "%v", err)
		}
		text := fmt.Sprintf("%s: removed %s\n", host, name)
		affected := sessionsForRemoval(deps, c.Trace, host, name, "")
		text += affected.text(host, name, "")
		return base.Result{Text: text, Data: toolRemoved{Host: host, Removed: name, removalSessions: affected}}, nil
	}
}

func toolHost(deps base.Deps, name string) (hosts.Host, error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return hosts.Host{}, err
	}
	h, ok := file.Find(name)
	if !ok {
		return hosts.Host{}, hostenv.HostNotFound(name)
	}
	return h, nil
}

// hostTools returns the tools effective for name: global (local) tools for a node host,
// container tools overlaid with global configs for a container host, and local's own tools for local.
func hostTools(deps base.Deps, name string) (hosts.Host, []hosts.Tool, error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return hosts.Host{}, nil, err
	}
	h, ok := file.Find(name)
	if !ok {
		return hosts.Host{}, nil, hostenv.HostNotFound(name)
	}
	switch h.Kind {
	case hosts.KindNode:
		loc, ok := file.Find(hosts.Local)
		if !ok {
			return h, nil, nil
		}
		return h, loc.Tools, nil
	case hosts.KindContainer:
		out := make([]hosts.Tool, 0, len(h.Tools))
		for _, t := range h.Tools {
			if t.Name != "shell" {
				if merged, ok := file.ToolFor(h.Name, t.Name); ok {
					t = merged
				}
			}
			out = append(out, t)
		}
		return h, out, nil
	default:
		return h, h.Tools, nil
	}
}

// quoteArgs joins arguments for one line; an argument with a space, a quote or nothing in it is quoted.
func quoteArgs(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = a
		if a == "" || strings.ContainsAny(a, " \t\"'") {
			out[i] = strconv.Quote(a)
		}
	}
	return strings.Join(out, " ")
}
