// Package snapshot is op snapshot: the chief's goals, sessions, open topics, pending questions and inbox counts
// from this node alone, in one call.
package snapshot

import (
	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/session"
)

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "snapshot",
		Summary: "show goals, sessions, open topics, pending questions and inbox counts of this node",
		Usage:   "op snapshot [--json]",
		Handler: func(c base.Call) (base.Result, error) {
			var res session.SnapshotResult
			if err := link.CallLocal(deps, c, "snapshot", struct{}{}, &res); err != nil {
				return base.Result{}, err
			}
			return base.Result{Text: text(res, time.Now(), sessions.NewQuoter(deps, c)), Data: res}, nil
		},
	}
}

func text(res session.SnapshotResult, now time.Time, quo *sessions.Quoter) string {
	var b strings.Builder
	fmt.Fprintf(&b, "goals: %d\n", len(res.Goals))
	for _, g := range res.Goals {
		fmt.Fprintf(&b, "  %s  %s\n", g.ID, g.Text)
	}
	fmt.Fprintf(&b, "sessions: %d\n", len(res.Sessions))
	for _, s := range res.Sessions {
		fmt.Fprintf(&b, "  %s  %s %s", s.Name, s.State, sessions.Age(now.Sub(s.Since)))
		if s.Topic != "" {
			fmt.Fprintf(&b, "  topic %s", s.Topic)
		}
		if s.Inbox > 0 {
			fmt.Fprintf(&b, "  inbox %d", s.Inbox)
		}
		if s.OpenCall != "" {
			fmt.Fprintf(&b, "  call: %s", sessions.OneLine(s.OpenCall))
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "topics: %d\n", len(res.Topics))
	for _, t := range res.Topics {
		pm := t.PM
		if pm == "" {
			pm = "-"
		}
		fmt.Fprintf(&b, "  %s  %s  pm %s  %d participants\n", t.ID, sessions.OneLine(t.Title), pm, len(t.Participants))
	}
	fmt.Fprintf(&b, "questions: %d\n", len(res.Questions))
	for _, q := range res.Questions {
		target := link.SessionTarget{Host: hosts.Local, Name: q.Session}
		if quo.Active() {
			fmt.Fprintf(&b, "  %s  %s  %s\n", target, q.ID, sessions.Age(now.Sub(q.AskedAt)))
			b.WriteString(quo.Block(target, "question", q.Question))
			continue
		}
		fmt.Fprintf(&b, "  %s  %s  %s  %s\n", target, q.ID, sessions.Age(now.Sub(q.AskedAt)), sessions.OneLine(q.Question))
	}
	return b.String()
}
