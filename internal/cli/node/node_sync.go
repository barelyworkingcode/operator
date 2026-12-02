package node

import (
	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/fleet"
)

type syncResult struct {
	Nodes []fleet.NudgeResult `json:"nodes"`
}

func nodeSyncVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name: "sync", Summary: "make a peer node pull the chief's configuration now, or every online peer",
		Usage: "op node sync [<node>] [--json]",
		Args:  []base.Arg{{Name: "node"}},
		Handler: func(c base.Call) (base.Result, error) {
			node := ""
			if len(c.Args) > 0 {
				node = c.Args[0]
			}
			res := syncResult{Nodes: []fleet.NudgeResult{}}
			if err := link.CallLocal(deps, c, "config.nudge", map[string]any{"node": node, "wait": true}, &res); err != nil {
				return base.Result{}, err
			}
			return base.Result{Text: syncText(res.Nodes), Data: res}, nil
		},
	}
}

func syncText(nodes []fleet.NudgeResult) string {
	if len(nodes) == 0 {
		return "no peers online\n"
	}
	var b strings.Builder
	for _, n := range nodes {
		if n.State == fleet.NudgeFailed {
			fmt.Fprintf(&b, "%s failed: %s\n", n.Node, n.Error)
			continue
		}
		if n.Detail != "" {
			fmt.Fprintf(&b, "%s %s: %s\n", n.Node, n.State, n.Detail)
			continue
		}
		fmt.Fprintf(&b, "%s %s\n", n.Node, n.State)
	}
	return b.String()
}
