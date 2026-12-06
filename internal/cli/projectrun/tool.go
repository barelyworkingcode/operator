package projectrun

import (
	"context"
	"fmt"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/tools"
)

// adapterOf is the adapter of the project's tool: the built-in one for claude, codex, pi and agy, else the
// project's own. It reads the project record only, so a launch can ask before it reads a secret.
func adapterOf(p project.Project) (string, error) {
	if t, ok := tools.Lookup(p.Tool); ok && !t.AdapterOnly {
		return t.Adapter, nil
	}
	if t, ok := tools.Lookup(p.Adapter); ok {
		return t.Adapter, nil
	}
	return "", base.Usage(fmt.Sprintf("name its adapter: op project set %s --adapter claude|codex|pi|agy|terminal", p.Name),
		"project %q: tool %q has no built-in adapter", p.Name, p.Tool)
}

// refuseTerminalSecrets: a terminal tool gets no bound secret, so a project that binds one is refused.
func refuseTerminalSecrets(p project.Project, adapterName string) error {
	a, ok := adapter.Lookup(adapterName)
	if !ok || !adapter.IsTerminal(a) || len(p.Bindings) == 0 {
		return nil
	}
	return base.Usage(fmt.Sprintf("remove the bindings: op project set %s --no-secret %s", p.Name, p.Bindings[0].Secret),
		"project %q has secrets and its tool %q is a terminal tool, which gets none", p.Name, p.Tool)
}

// ProbeTool looks up toolName in the container through conn and returns the probed hosts.Tool record.
// notFoundMsg formats the error when the tool is absent; empty defaults to "tool <name> is not installed on <host>".
func ProbeTool(ctx context.Context, conn *client.Conn, hostName, templateName, toolName, toolPath, notFoundMsg string) (hosts.Tool, error) {
	var res protocol.ProbeResult
	q := protocol.ProbeParams{Tools: []protocol.ToolQuery{{Name: toolName, Path: toolPath}}}
	if err := conn.Call(ctx, "probe", q, &res); err != nil {
		return hosts.Tool{}, base.Failed("run: op container show "+hostName, "cannot look for tool %q in host %q: %v", toolName, hostName, err)
	}
	if len(res.Tools) != 1 || !res.Tools[0].Present {
		if notFoundMsg == "" {
			notFoundMsg = fmt.Sprintf("tool %s is not installed on %s", toolName, hostName)
		}
		return hosts.Tool{}, &base.Error{
			Message: notFoundMsg,
			Hint:    fmt.Sprintf("run: op template add %s %s, then op template build %s", templateName, toolName, templateName),
			Code:    base.CodeNotFound,
		}
	}
	found := res.Tools[0]
	return hosts.Tool{Name: toolName, Path: found.Path, Version: found.Version, AddedAt: time.Now().UTC().Truncate(time.Second)}, nil
}

// resolveTool finds the project's tool in the container: the host's record, else the node's probe
// (command -v as dev, or the project's tool_path). The record is kept on the host row only for a
// persistent host; an ephemeral host keeps it in memory.
func resolveTool(ctx context.Context, conn *client.Conn, stateDir string, h hosts.Host, p project.Project, adapterName string) (hosts.Tool, error) {
	for _, t := range h.Tools {
		if t.Name == p.Tool && (p.ToolPath == "" || t.Path == p.ToolPath) {
			return t, nil
		}
	}
	rec, err := ProbeTool(ctx, conn, h.Name, h.Container.Template, p.Tool, p.ToolPath, "")
	if err != nil {
		return hosts.Tool{}, err
	}
	rec.Adapter = adapterName
	if h.Container.Lifetime == hosts.Persistent {
		if _, err := hosts.PutTool(stateDir, h.Name, rec); err != nil {
			return hosts.Tool{}, base.Failed("check that "+stateDir+" is writable, then run the command again", "cannot record tool %q on host %q: %v", p.Tool, h.Name, err)
		}
	}
	return rec, nil
}
