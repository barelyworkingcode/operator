package refusals

import (
	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/hosts"
)

type result struct {
	Refusals []authz.Entry `json:"refusals"`
}

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "refusals",
		Summary: "list the requests this node's authz gate refused, newest first",
		Usage:   "op node refusals [--json]",
		Handler: func(c base.Call) (base.Result, error) {
			var res result
			if err := link.CallNode(deps, hosts.Local, c.Trace, "refusals", struct{}{}, &res); err != nil {
				return base.Result{}, err
			}
			if res.Refusals == nil {
				res.Refusals = []authz.Entry{}
			}
			return base.Result{Text: text(res.Refusals), Data: res}, nil
		},
	}
}

func text(entries []authz.Entry) string {
	if len(entries) == 0 {
		return "no refusals\n"
	}
	var b strings.Builder
	for _, e := range entries {
		what := e.Method
		if e.Target != "" {
			what += " " + e.Target
		}
		fmt.Fprintf(&b, "%s  %s  %s  %s", e.At, e.Caller, what, e.Outcome)
		if e.HandledAt != "" {
			fmt.Fprintf(&b, "  handled %s", e.HandledAt)
		}
		b.WriteString("\n")
	}
	return b.String()
}
