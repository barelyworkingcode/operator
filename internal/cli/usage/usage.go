package usage

import (
	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/usage"
)

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "usage",
		Summary: "show the rate-limit windows of each tool that reports them",
		Usage:   "op usage [--json]",
		Handler: func(c base.Call) (base.Result, error) {
			var res usage.Result
			if err := link.CallNode(deps, hosts.Local, c.Trace, "usage", map[string]bool{"follow": false}, &res); err != nil {
				return base.Result{}, err
			}
			if res.Tools == nil {
				res.Tools = []usage.Reading{}
			}
			return base.Result{Text: text(res.Tools), Data: res}, nil
		},
	}
}

func text(tools []usage.Reading) string {
	var b strings.Builder
	for _, t := range tools {
		if len(t.Windows) == 0 {
			fmt.Fprintf(&b, "%s  no reading\n", t.Tool)
			continue
		}
		for _, w := range t.Windows {
			fmt.Fprintf(&b, "%s  %s  %.0f%% used", t.Tool, w.Name, w.Used)
			if w.ResetsAt > 0 {
				fmt.Fprintf(&b, "  resets %s", time.Unix(w.ResetsAt, 0).UTC().Format(time.RFC3339))
			}
			if t.Stale {
				b.WriteString("  stale")
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}
