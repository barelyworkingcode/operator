package stats

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"barelyworkingcode/operator/internal/session"
)

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "stats",
		Summary: "print each turn's tokens and the share read from the prompt cache",
		Usage:   "op stats <session> [--json]",
		Args:    []base.Arg{{Name: "session", Summary: sessions.SessionArg, Required: true}},
		Handler: func(c base.Call) (base.Result, error) {
			t, err := link.ParseSessionTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			var res session.StatsResult
			if err := link.CallNode(deps, t.Host, c.Trace, "stats", session.StatsParams{Name: t.Name}, &res); err != nil {
				return base.Result{}, err
			}
			text := statsText(res, t, sessions.NewQuoter(deps, c))
			if res.Totals.Turns == 0 {
				if terminal, err := isTerminalSession(deps, t, c.Trace); err == nil && terminal {
					text = "no usage: a terminal session reports none\n"
				}
			}
			doc := struct {
				Target string `json:"target"`
				session.StatsResult
			}{t.String(), res}
			return base.Result{Text: text, Data: doc}, nil
		},
	}
}

// isTerminalSession asks the node, whose stats answer does not say it.
func isTerminalSession(deps base.Deps, t link.SessionTarget, trace string) (bool, error) {
	var res session.PsResult
	if err := link.CallNode(deps, t.Host, trace, "ps", struct{}{}, &res); err != nil {
		return false, err
	}
	for _, row := range res.Sessions {
		if row.Name == t.Name {
			return row.Terminal, nil
		}
	}
	return false, nil
}

func statsText(res session.StatsResult, t link.SessionTarget, q *sessions.Quoter) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	next, nextStall := 0, 0
	stallLines := func(after int) {
		for ; nextStall < len(res.Stalls) && res.Stalls[nextStall].AfterTurn <= after; nextStall++ {
			w.Flush()
			b.WriteString(stallLine(res.Stalls[nextStall], t, q))
		}
	}
	switchLines := func(after int) {
		for ; next < len(res.Switches) && res.Switches[next].AfterTurn <= after; next++ {
			w.Flush()
			sw := res.Switches[next]
			suffix := ""
			if sw.Mode == "headless" {
				suffix = reasonSuffix(sw.Reason)
			}
			fmt.Fprintf(&b, "switch to %s%s\n", sw.Mode, suffix)
		}
	}
	if res.Model != "" {
		fmt.Fprintf(&b, "model %s\n", sessions.OneLine(res.Model))
	}
	if res.Totals.Turns == 0 {
		b.WriteString("no turns yet\n")
		switchLines(0)
		stallLines(0)
		return b.String()
	}
	if n := res.Totals.Turns - len(res.Turns); n > 0 {
		fmt.Fprintf(&b, "(%d earlier turns not shown)\n", n)
	}
	fmt.Fprintln(w, "turn\tinput\toutput\tcache_read\tcache_create")
	switchLines(0)
	stallLines(0)
	for _, t := range res.Turns {
		u := t.Usage
		fmt.Fprintf(w, "%d\t%d\t%d\t%d\t%d\n", t.Turn, u.InputTokens, u.OutputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens)
		switchLines(t.Turn)
		stallLines(t.Turn)
	}
	u := res.Totals.Usage
	fmt.Fprintf(w, "total\t%d\t%d\t%d\t%d\tcache_read %.1f%%\n", u.InputTokens, u.OutputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens, res.Totals.CacheReadPct)
	if res.Totals.Stalls > 0 {
		fmt.Fprintf(w, "stalls %d, %s\n", res.Totals.Stalls, duration(res.Totals.StalledMS))
	}
	if res.Context != nil {
		fmt.Fprintln(w, contextLine(*res.Context))
	} else {
		fmt.Fprintln(w, "context unknown (no turn reported usage)")
	}
	if res.Cache != nil && res.Totals.Turns > 0 {
		fmt.Fprintln(w, cacheLine(*res.Cache, time.Now()))
	}
	writeColdLine(w, res, time.Now())
	w.Flush()
	return b.String()
}

// cacheLine counts from expires_at with the CLI's own clock; the value is an estimate.
func cacheLine(c session.CacheBrief, now time.Time) string {
	if c.Tier == "" || c.ExpiresAt == nil {
		return "cache unknown (the tool reported no tier)"
	}
	left := c.ExpiresAt.Sub(now)
	if left <= 0 {
		return fmt.Sprintf("cache cold (%s tier, ended %s ago, estimate)", c.Tier, cacheSpan(-left))
	}
	return fmt.Sprintf("cache %s tier, %s left (estimate), last turn read %.1f%% from the cache", c.Tier, cacheSpan(left), c.ReadPct)
}

// cacheSpan is whole minutes from 10 minutes up ("42m", "1h 05m" from an hour), else "m:ss".
func cacheSpan(d time.Duration) string {
	if d >= 10*time.Minute {
		m := int((d + 30*time.Second) / time.Minute)
		if m >= 60 {
			return fmt.Sprintf("%dh %02dm", m/60, m%60)
		}
		return fmt.Sprintf("%dm", m)
	}
	s := int((d + 500*time.Millisecond) / time.Second)
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// contextLine is the fill gauge. It is not the totals above it, which sum every turn.
func contextLine(c session.ContextBrief) string {
	if c.Window == 0 {
		return fmt.Sprintf("context %d tokens (the tool reports no window)", c.Used)
	}
	return fmt.Sprintf("context %d of %d tokens (%.1f%%)", c.Used, c.Window, c.Percent)
}

func duration(ms int64) string {
	return (time.Duration(ms) * time.Millisecond).Round(time.Second).String()
}

// stallLine is "stall tool_running 12m3s: Bash: go test ./...", with "so far" for a stall that goes on,
// newline included. A quoted tool call leaves the line and follows it as a block.
func stallLine(st session.StallStats, t link.SessionTarget, q *sessions.Quoter) string {
	line := fmt.Sprintf("stall %s %s", st.Reason, duration(st.DurationMS))
	if st.Ongoing {
		line += " so far"
	}
	if q.Active() {
		return line + "\n" + q.Block(t, "stalled tool call", st.ToolCall)
	}
	if st.ToolCall != "" {
		line += ": " + sessions.OneLine(st.ToolCall)
	}
	return line + "\n"
}

func reasonSuffix(reason string) string {
	if reason == "" {
		return ""
	}
	return " (" + reason + ")"
}
