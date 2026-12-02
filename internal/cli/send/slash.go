package send

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/session"
)

const slashHint = `op slash <session> <command> [args...], or op slash <session> --list`

func SlashVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "slash",
		Summary: "run a slash command such as /clear in an idle session, or op's own /cancel, /name and /stop; --list shows what the session accepts",
		Usage:   "op slash <session> (<command> [args...] | --list) [--json]",
		Args: []base.Arg{
			{Name: "session", Summary: sessions.SessionArg, Required: true},
			{Name: "command", Summary: "the command, with or without its leading slash, then its arguments", Variadic: true},
		},
		Flags: []base.Flag{{Name: "--list", Summary: "print the commands the session's tool supports and run nothing"}},
		Handler: func(c base.Call) (base.Result, error) {
			t, err := link.ParseSessionTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			_, list := c.Flags["--list"]
			words := c.Args[1:]
			switch {
			case list && len(words) > 0:
				return base.Result{}, base.Usage(slashHint, "--list runs no command")
			case !list && len(words) == 0:
				return base.Result{}, base.Usage(slashHint, "no command given")
			}
			params := session.SlashParams{Name: t.Name, List: list}
			if !list {
				params.Command, params.Args = words[0], strings.Join(words[1:], " ")
			}
			var res session.SlashResult
			if err := link.CallNode(deps, t.Host, c.Trace, "slash", params, &res); err != nil {
				return base.Result{}, err
			}
			target := t.String()
			doc := struct {
				session.SlashResult
				Target string `json:"target"`
			}{res, target}
			if list {
				var b strings.Builder
				for _, cmd := range res.Commands {
					fmt.Fprintf(&b, "%s  %s\n", cmd.Usage(), cmd.Summary)
				}
				return base.Result{Text: b.String(), Data: doc}, nil
			}
			out := fmt.Sprintf("sent %s to %s (%s -> %s)\n", res.Command, target, res.StateBefore, res.StateAfter)
			return base.Result{Text: out, Data: doc}, nil
		},
	}
}
