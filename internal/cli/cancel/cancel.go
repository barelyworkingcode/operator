// Package cancel is op cancel: interrupt the turn a session works on and keep the session.
package cancel

import (
	"fmt"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"
	"barelyworkingcode/operator/internal/session"
)

type cancelled struct {
	session.CancelResult
	Target string `json:"target"`
}

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "cancel",
		Summary: "interrupt the current turn of a session and keep the session",
		Usage:   "op cancel <session> [--json]",
		Args:    []base.Arg{{Name: "session", Summary: sessions.SessionArg, Required: true}},
		Handler: handler(deps),
	}
}

func handler(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		t, err := link.ParseSessionTarget(c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		wait := true
		var res session.CancelResult
		if err := link.CallNode(deps, t.Host, c.Trace, "cancel", session.CancelParams{Name: t.Name, Wait: &wait}, &res); err != nil {
			return base.Result{}, err
		}
		target := link.SessionTarget{Host: t.Host, Name: res.Name}.String()
		out := base.Result{Data: cancelled{CancelResult: res, Target: target}}
		out.Text, out.Exit = line(target, res)
		return out, nil
	}
}

// line is the one line op cancel prints, and its exit code: 7 when the turn is still open after the wait,
// so op cancel w1 && op send w1 "…" never sends into a turn that still runs.
func line(target string, res session.CancelResult) (string, int) {
	switch {
	case !res.Changed:
		return fmt.Sprintf("%s was %s\n", target, res.State), base.CodeOK
	case !res.Settled:
		return fmt.Sprintf("%s still %s after %ds: op stop %s ends it\n", target, res.State, int(session.CancelWait.Seconds()), target), base.CodeTimedOut
	case res.State == session.Busy:
		return fmt.Sprintf("%s %s (%s): next message started\n", target, res.State, res.Reason), base.CodeOK
	}
	return fmt.Sprintf("%s %s (%s)\n", target, res.State, res.Reason), base.CodeOK
}
