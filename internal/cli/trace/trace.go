package trace

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
)

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "trace",
		Summary: "print when a message to a session was queued, delivered, made it busy, and when the turn that followed ended",
		Usage:   "op trace <session> <message-id> [--json]",
		Args: []base.Arg{
			{Name: "session", Summary: sessions.SessionArg, Required: true},
			{Name: "message-id", Summary: "the id op send printed, such as m-000009; ids are per receiving session", Required: true},
		},
		Handler: func(c base.Call) (base.Result, error) {
			t, err := link.ParseSessionTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			var res session.TraceResult
			if err := link.CallNode(deps, t.Host, c.Trace, "trace", session.TraceParams{Name: t.Name, ID: c.Args[1]}, &res); err != nil {
				return base.Result{}, err
			}
			return base.Result{Text: traceText(res, t), Data: res}, nil
		},
	}
}

func traceText(res session.TraceResult, t link.SessionTarget) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s to %s/%s from %s", sessions.OneLine(res.ID), t.Host, res.Name, fromText(res.From))
	if res.Trace != "" {
		fmt.Fprintf(&b, " trace %s", sessions.OneLine(res.Trace))
	}
	b.WriteString("\n")
	step := func(label string, at *time.Time, suffix string) {
		v := "-"
		if at != nil {
			v = at.UTC().Format(time.RFC3339) + suffix
		}
		fmt.Fprintf(&b, "%-10s %s\n", label, v)
	}
	step("queued", res.QueuedAt, "")
	step("delivered", res.DeliveredAt, "")
	step("busy", res.BusyAt, "")
	step("turn end", res.TurnEndAt, fmt.Sprintf(" (turn %d)", res.Turn))
	return b.String()
}

// fromText is "<node>/<session> (<role>, <carrier>)"; a caller with no session is named by its role.
func fromText(c protocol.Caller) string {
	who, node := c.Session, c.Node
	if who == "" {
		who = c.Role
	}
	if node == "" {
		node = "local"
	}
	return fmt.Sprintf("%s/%s (%s, %s)", sessions.OneLine(node), sessions.OneLine(who), sessions.OneLine(c.Role), sessions.OneLine(c.Carrier))
}
