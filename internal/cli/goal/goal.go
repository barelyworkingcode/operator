package goal

import (
	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/session"
)

// Verb is the goal noun: add, ls, done and rm manage the root chief's active goals.
func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "goal",
		Summary: "manage the root chief's active goals",
		Usage:   "op goal add|ls|done|rm",
		Subs: []base.Verb{
			addSub(deps),
			lsSub(deps),
			idSub(deps, "done", "mark an active goal done", "goal.done", "done"),
			idSub(deps, "rm", "remove an active goal", "goal.rm", "removed"),
		},
	}
}

func addSub(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "add",
		Summary: "add an active goal for the root chief",
		Usage:   "op goal add <text> [--json]",
		Args: []base.Arg{
			{Name: "text", Summary: "goal description (single line, at most 240 characters)", Required: true},
		},
		Handler: func(c base.Call) (base.Result, error) {
			var res session.GoalResult
			if err := link.CallLocal(deps, c, "goal.add", session.GoalAddParams{Text: c.Args[0]}, &res); err != nil {
				return base.Result{}, err
			}
			return base.Result{
				Text: fmt.Sprintf("%s  %s\n", res.Goal.ID, res.Goal.Text),
				Data: res,
			}, nil
		},
	}
}

func lsSub(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "ls",
		Summary: "list the root chief's active goals",
		Usage:   "op goal ls [--json]",
		Handler: func(c base.Call) (base.Result, error) {
			var res session.GoalsResult
			if err := link.CallLocal(deps, c, "goal.ls", struct{}{}, &res); err != nil {
				return base.Result{}, err
			}
			return base.Result{Text: goalsText(res.Goals), Data: res}, nil
		},
	}
}

func idSub(deps base.Deps, name, summary, method, prefix string) base.Verb {
	return base.Verb{
		Name:    name,
		Summary: summary,
		Usage:   "op goal " + name + " <id> [--json]",
		Args: []base.Arg{
			{Name: "id", Summary: "active goal id, such as g-1", Required: true},
		},
		Handler: func(c base.Call) (base.Result, error) {
			var res session.GoalResult
			if err := link.CallLocal(deps, c, method, session.GoalIDParams{ID: c.Args[0]}, &res); err != nil {
				return base.Result{}, err
			}
			return base.Result{
				Text: fmt.Sprintf("%s %s  %s\n", prefix, res.Goal.ID, res.Goal.Text),
				Data: res,
			}, nil
		},
	}
}

func goalsText(gs []session.Goal) string {
	if len(gs) == 0 {
		return "no active goals\n"
	}
	var b strings.Builder
	for _, g := range gs {
		fmt.Fprintf(&b, "%s  %s  %s\n", g.ID, g.CreatedAt.UTC().Format(time.RFC3339), g.Text)
	}
	return b.String()
}
