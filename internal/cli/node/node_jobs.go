package node

import (
	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/schedule"
)

type jobsResult struct {
	Jobs []schedule.Status `json:"jobs"`
}

func nodeJobsVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name: "jobs", Summary: "list a node's scheduled jobs, or run a local job now",
		Usage: "op node jobs ls|run",
		Subs: []base.Verb{
			{
				Name: "ls", Summary: "list the node's jobs with their last and next run",
				Usage: "op node jobs ls [--host <node>] [--json]",
				Flags: []base.Flag{{Name: "--host", Value: "node", Summary: "target a peer node on the tailnet"}},
				Handler: func(c base.Call) (base.Result, error) {
					var res jobsResult
					target := c.Flags["--host"]
					if target == hosts.Local {
						target = ""
					}
					if err := callTarget(deps, c, target, "node.jobs", struct{}{}, &res); err != nil {
						return base.Result{}, err
					}
					return base.Result{Text: jobsText(res.Jobs), Data: res}, nil
				},
			},
			{
				Name: "run", Summary: "run a job now and wait for it",
				Usage: "op node jobs run <name> [--json]",
				Args:  []base.Arg{{Name: "name", Required: true}},
				Handler: func(c base.Call) (base.Result, error) {
					var st schedule.Status
					if err := link.CallLocal(deps, c, "node.jobs.run", map[string]string{"name": c.Args[0]}, &st); err != nil {
						return base.Result{}, err
					}
					if st.LastResult == "error" {
						return base.Result{}, base.Failed("run: op node jobs ls", "job %s failed: %s", st.Name, st.LastError)
					}
					return base.Result{Text: fmt.Sprintf("%s ran: ok, next %s\n", st.Name, st.NextRun), Data: st}, nil
				},
			},
		},
	}
}

func jobsText(jobs []schedule.Status) string {
	var b strings.Builder
	for _, j := range jobs {
		last, result := "never", "-"
		if j.LastRun != "" {
			last, result = j.LastRun, j.LastResult
		}
		fmt.Fprintf(&b, "%s  every %s  last %s %s  next %s\n", j.Name, j.Every, last, result, j.NextRun)
		if j.LastResult == "error" {
			fmt.Fprintf(&b, "  error: %s\n", j.LastError)
		}
	}
	return b.String()
}
