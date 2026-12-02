package projectrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/mcp"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
)

type MCPInfo = mcp.LaunchInfo

func skipped(servers []string, why string) MCPInfo {
	return MCPInfo{State: mcp.LaunchSkipped, Servers: servers, Note: why}
}

// deliverMCP gives the container node what it needs to reach the project's MCPs on this machine's
// node (node1) and returns the tool arguments that name them. It never fails the launch. The
// credential is one local variable, sent once over the exec pipe: it is not printed, logged, wrapped
// in an error or returned.
func deliverMCP(ctx context.Context, deps base.Deps, trace, project, adapterName string, container *client.Conn) (MCPInfo, []string) {
	node1, err := link.ConnectLocal(ctx, deps, trace)
	if err != nil {
		return skipped(nil, "this machine's node did not answer"), nil
	}
	defer node1.Close()

	var grants mcp.GrantLsResult
	if err := node1.Call(ctx, "grant.ls", mcp.GrantLsParams{Project: project}, &grants); err != nil {
		return skipped(nil, reason(err)), nil
	}
	if len(grants.Rules) == 0 {
		return MCPInfo{State: mcp.LaunchNone}, nil
	}
	var servers []string
	for _, r := range grants.Rules {
		if !slices.Contains(servers, r.MCP) {
			servers = append(servers, r.MCP)
		}
	}
	slices.Sort(servers)

	args, ok := adapter.MCPArgs(adapterName, projecthost.NodeCmd[0], servers)
	if !ok {
		return skipped(servers, "the "+adapterName+" adapter cannot take MCP servers"), nil
	}
	var ep mcp.EndpointResult
	if err := node1.Call(ctx, "mcp.endpoint", struct{}{}, &ep); err != nil {
		return skipped(servers, reason(err)), nil
	}

	var st mcp.StateResult
	if err := container.Call(ctx, "mcp.state", mcp.StateParams{Probe: true}, &st); err == nil && st.Held && st.Valid != "no" && st.Node1 != nil && *st.Node1 == ep {
		// A held credential that node1 still knows, for the endpoint node1 serves now, survives the relaunch.
		return MCPInfo{State: mcp.LaunchKept, Servers: servers}, args
	}

	var rot mcp.RotateResult
	if err := node1.Call(ctx, "credential.rotate", mcp.RotateParams{Project: project}, &rot); err != nil {
		return skipped(servers, reason(err)), nil
	}
	var held mcp.HoldResult
	err = container.Call(ctx, "mcp.hold", mcp.HoldParams{Node1: ep, Credential: rot.Credential}, &held)
	rot = mcp.RotateResult{}
	if err != nil {
		return skipped(servers, reason(err)), nil
	}
	return MCPInfo{State: mcp.LaunchDelivered, Servers: servers}, args
}

// reason words a refused call for the note. A node's answer carries no credential.
func reason(err error) string {
	var perr *protocol.Error
	if errors.As(err, &perr) {
		switch perr.Code {
		case protocol.CodeForbidden, protocol.CodeLoginNeeded:
			return "this caller may not issue project credentials now (" + perr.Message + ")"
		}
		return perr.Message
	}
	return "the node did not answer"
}

// announceMCP writes the launch's MCP line on stderr, as the tailnet line is.
func announceMCP(m MCPInfo) { fmt.Fprint(os.Stderr, m.Line()) }
