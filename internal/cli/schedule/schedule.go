// Package schedule is op schedule add|ls|rm|run: scripts and prompts that run at a wall-clock time on a cron.
package schedule

import (
	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cron"
)

// Verb is the schedule noun: add, ls, rm and run manage the node's cron schedules.
func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "schedule",
		Summary: "operator and root chief only: run a script or a prompt on a cron schedule",
		Usage:   "op schedule add|ls|rm|run",
		Subs: []base.Verb{
			{
				Name:    "add",
				Summary: "add a schedule, or replace the definition of one with the same name and keep its runs",
				Usage:   `op schedule add <name> --cron "<min hour dom mon dow>" [--tz <zone>] (--script "<command>" | --prompt "<text>" [--project [<node>/]<project> [--tool <tool>]] [--model <name>] [--effort <level>]) [--json]`,
				Args:    []base.Arg{{Name: "name", Summary: "lower-case letters, digits and dashes, starting with a letter, at most 32 long", Required: true}},
				Flags: []base.Flag{
					{Name: "--cron", Value: "expr", Summary: "five fields: minute hour day-of-month month day-of-week; each takes *, N, A-B, */S, A-B/S and lists"},
					{Name: "--tz", Value: "zone", Summary: "an IANA zone such as Asia/Tokyo; the default is this node's zone"},
					{Name: "--script", Value: "command", Summary: "a command line run with sh -c in your home folder"},
					{Name: "--prompt", Value: "text", Summary: "a message: sent to the chief, or with --project, the first message of a session that runs one turn and is then stopped"},
					{Name: "--project", Value: "project", Summary: "with --prompt: launch this project, [<node>/]<project>, with the prompt"},
					{Name: "--tool", Value: "tool", Summary: "with --project: start this tool in the project, as op start does, instead of op project launch"},
					{Name: "--model", Value: "name", Summary: "with --project: the session's model"},
					{Name: "--effort", Value: "level", Summary: "with --project: the session's effort"},
				},
				Handler: func(c base.Call) (base.Result, error) { return add(deps, c) },
			},
			{
				Name:    "ls",
				Summary: "list the schedules, or one schedule with its last 20 runs",
				Usage:   "op schedule ls [<name>] [--json]",
				Args:    []base.Arg{{Name: "name", Summary: "a schedule name"}},
				Handler: func(c base.Call) (base.Result, error) { return ls(deps, c) },
			},
			{
				Name:    "rm",
				Summary: "remove a schedule and its runs",
				Usage:   "op schedule rm <name> [--json]",
				Args:    []base.Arg{{Name: "name", Summary: "a schedule name", Required: true}},
				Handler: func(c base.Call) (base.Result, error) { return rm(deps, c) },
			},
			{
				Name:    "run",
				Summary: "run a schedule now, wait for the run to end and print it; exits 1 when the run failed",
				Usage:   "op schedule run <name> [--json]",
				Args:    []base.Arg{{Name: "name", Summary: "a schedule name", Required: true}},
				Handler: func(c base.Call) (base.Result, error) { return run(deps, c) },
			},
		},
	}
}

type nameParams struct {
	Name string `json:"name"`
}

func add(deps base.Deps, c base.Call) (base.Result, error) {
	if c.Flags["--cron"] == "" {
		return base.Result{}, base.Usage("run: op help schedule add", "op schedule add needs --cron")
	}
	p := cron.Def{Name: c.Args[0], Cron: c.Flags["--cron"], TZ: c.Flags["--tz"], Script: c.Flags["--script"], Prompt: c.Flags["--prompt"],
		Project: c.Flags["--project"], Tool: c.Flags["--tool"], Model: c.Flags["--model"], Effort: c.Flags["--effort"]}
	var res struct {
		Schedule cron.View `json:"schedule"`
	}
	if err := link.CallLocal(deps, c, "schedule.add", p, &res); err != nil {
		return base.Result{}, err
	}
	return base.Result{Text: fmt.Sprintf("%s  next %s\n", res.Schedule.Name, res.Schedule.NextRun), Data: res}, nil
}

func ls(deps base.Deps, c base.Call) (base.Result, error) {
	var p nameParams
	if len(c.Args) > 0 {
		p.Name = c.Args[0]
	}
	var res struct {
		Schedules []cron.View `json:"schedules"`
		Runs      *[]cron.Run `json:"runs,omitempty"`
	}
	if err := link.CallLocal(deps, c, "schedule.ls", p, &res); err != nil {
		return base.Result{}, err
	}
	var b strings.Builder
	if len(res.Schedules) == 0 {
		b.WriteString("no schedules\n")
	}
	for _, v := range res.Schedules {
		last := "last never -"
		if v.LastRun != nil {
			last = "last " + stamp(v.LastRun.StartedAt) + " " + v.LastRun.Result
		}
		zone := v.TZ
		if zone == "" {
			zone = "local"
		}
		fmt.Fprintf(&b, "%s  %q %s  next %s  %s", v.Name, v.Cron, zone, v.NextRun, last)
		if v.Running {
			b.WriteString("  running")
		}
		b.WriteByte('\n')
	}
	if res.Runs != nil {
		for _, r := range *res.Runs {
			b.WriteString(runLine(r))
		}
	}
	return base.Result{Text: b.String(), Data: res}, nil
}

func rm(deps base.Deps, c base.Call) (base.Result, error) {
	var res nameParams
	if err := link.CallLocal(deps, c, "schedule.rm", nameParams{Name: c.Args[0]}, &res); err != nil {
		return base.Result{}, err
	}
	return base.Result{Text: "removed " + res.Name + "\n", Data: res}, nil
}

func run(deps base.Deps, c base.Call) (base.Result, error) {
	var res cron.Run
	if err := link.CallLocal(deps, c, "schedule.run", nameParams{Name: c.Args[0]}, &res); err != nil {
		return base.Result{}, err
	}
	out := base.Result{Text: runLine(res), Data: res}
	if res.Result != cron.ResultOK {
		out.Exit = base.CodeFailed
	}
	return out, nil
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// runLine is one run: its id, start, result and length, then the exit code and the reason when it has them.
func runLine(r cron.Run) string {
	line := fmt.Sprintf("#%d  %s  %s  %s", r.ID, stamp(r.StartedAt), r.Result, r.EndedAt.Sub(r.StartedAt).Round(time.Millisecond))
	if r.ExitCode != nil {
		line += fmt.Sprintf("  exit %d", *r.ExitCode)
	}
	if r.Session != "" {
		line += "  session " + r.Session
	}
	if r.Error != "" {
		line += "  error: " + r.Error
	}
	return line + "\n"
}
