package adapter

import (
	"encoding/json"
	"slices"
	"strings"
)

// MCPArgs are the launch arguments that point a tool at the project's MCPs, one stdio server
// `op-<mcp>` per MCP, each run as `op mcp bridge <mcp>`. The bool is false for an adapter with no
// way to take them or no server.
func MCPArgs(adapterName, op string, servers []string) ([]string, bool) {
	if len(servers) == 0 {
		return nil, false
	}
	servers = slices.Compact(slices.Sorted(slices.Values(servers)))
	switch adapterName {
	case claudeName:
		cfg := map[string]map[string]any{}
		for _, s := range servers {
			cfg["op-"+s] = map[string]any{"command": op, "args": []string{"mcp", "bridge", s}}
		}
		b, err := json.Marshal(map[string]any{"mcpServers": cfg})
		if err != nil {
			return nil, false
		}
		return []string{"--mcp-config", string(b)}, true
	case codexName:
		var out []string
		for _, s := range servers {
			cmd, _ := json.Marshal(op)
			args, _ := json.Marshal([]string{"mcp", "bridge", s})
			// Codex starts an MCP server with a cleared environment; the bridge needs OP_TOKEN to name its session.
			out = append(out, "-c", "mcp_servers.op-"+s+".command="+string(cmd),
				"-c", "mcp_servers.op-"+s+".args="+strings.TrimSpace(string(args)),
				"-c", "mcp_servers.op-"+s+".env_vars=[\"OP_TOKEN\"]")
		}
		return out, true
	}
	return nil, false
}
