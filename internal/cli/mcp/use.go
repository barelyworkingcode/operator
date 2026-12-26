package mcp

import (
	"encoding/json"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mcp"
)

type used struct {
	Node  string            `json:"node"`
	MCP   string            `json:"mcp"`
	Tools []json.RawMessage `json:"tools"`
}

// use is op mcp use: the session's own grants, checked by the node as for op mcp bridge.
func use(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		name := c.Args[0]
		if len(c.Args) == 1 {
			var res mcp.ToolsResult
			if err := link.CallLocal(deps, c, "mcp.via.tools", mcp.ViaToolsParams{MCP: name}, &res); err != nil {
				return base.Result{}, err
			}
			out := used{Node: hosts.Local, MCP: name, Tools: []json.RawMessage{}}
			var b strings.Builder
			for _, g := range res.MCPs {
				if g.Name != name {
					continue
				}
				for _, t := range g.Tools {
					var tool struct{ Name string }
					_ = json.Unmarshal(t, &tool)
					b.WriteString(tool.Name + "\n")
					out.Tools = append(out.Tools, t)
				}
			}
			return base.Result{Text: b.String(), Data: out}, nil
		}
		p := mcp.ViaCallParams{MCP: name, Tool: c.Args[1]}
		if len(c.Args) > 2 {
			var obj map[string]json.RawMessage
			if err := json.Unmarshal([]byte(c.Args[2]), &obj); err != nil || obj == nil {
				return base.Result{}, base.Usage("run: op help mcp use", "arguments must be a JSON object")
			}
			p.Arguments = json.RawMessage(c.Args[2])
		}
		var res json.RawMessage
		if err := link.CallLocal(deps, c, "mcp.via.call", p, &res); err != nil {
			return base.Result{}, err
		}
		return callResult(res, called{Node: hosts.Local, MCP: p.MCP, Tool: p.Tool, Result: res}), nil
	}
}
