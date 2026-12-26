package wait

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/session"
)

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "wait",
		Summary: "wait until a session is idle, then print its last reply; for a terminal session, wait for the tool to exit and print its exit code",
		Usage:   "op wait <session> [--timeout <duration>] [--async] [--json]",
		Args:    []base.Arg{{Name: "session", Summary: sessions.ReachArg, Required: true}},
		Flags: []base.Flag{{Name: "--timeout", Value: "duration", Summary: "give up after this long, such as 90s, 30m or 3000 (seconds); default no limit"},
			{Name: "--async", Summary: "return at once; the node sends this session a notice: wait when the wait ends (a node restart drops it: run it again)"}},
		Handler: waitHandler(deps),
	}
}

func waitHandler(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		t, bare, search, err := sessions.ParseReachTarget(c.Args[0])
		if err != nil {
			return base.Result{}, err
		}
		t.Host = link.NodeHost(deps, t.Host)
		var timeout time.Duration
		if v, ok := c.Flags["--timeout"]; ok {
			if timeout, err = base.ParseTimeout(v, "op wait "+c.Args[0], "30m"); err != nil {
				return base.Result{}, err
			}
		}
		var out base.Result
		if _, async := c.Flags["--async"]; async {
			_, err = sessions.Reach(deps, t, bare, search, c.Trace, func(t link.SessionTarget) (err error) {
				out, err = waitAsync(deps, c, t, timeout)
				return err
			})
			return out, err
		}
		_, err = sessions.Reach(deps, t, bare, search, c.Trace, func(t link.SessionTarget) (err error) {
			out, err = waitOn(context.Background(), deps, c, t, timeout)
			return err
		})
		return out, err
	}
}

// waitAsync asks this node to watch t for the calling session; a peer target goes by its tailnet name.
func waitAsync(deps base.Deps, c base.Call, t link.SessionTarget, timeout time.Duration) (base.Result, error) {
	host := t.Host
	if host != hosts.Local {
		if file, err := hostenv.HostLoad(deps); err == nil {
			if h, ok := file.Find(host); ok && h.Kind == hosts.KindNode {
				host = h.TailnetName()
			}
		}
	}
	conn, err := link.ConnectLocal(context.Background(), deps, c.Trace)
	if err != nil {
		return base.Result{}, err
	}
	defer conn.Close()
	var res session.WaitAsyncResult
	params := session.WaitAsyncParams{Host: host, Name: t.Name, TimeoutMS: timeout.Milliseconds()}
	if err := conn.Call(context.Background(), "wait.async", params, &res); err != nil {
		return base.Result{}, link.NodeCallError(t.Host, err)
	}
	target := res.Target
	if t.Host != hosts.Local {
		target = link.SessionTarget{Host: t.Host, Name: t.Name}.String()
	}
	return base.Result{Text: fmt.Sprintf("watching %s; a notice: wait comes when the wait ends\n", target), Data: struct {
		Target string `json:"target"`
	}{target}}, nil
}

// waitOn streams the wait of one session on one node and shapes its answer.
func waitOn(ctx context.Context, deps base.Deps, c base.Call, t link.SessionTarget, timeout time.Duration) (base.Result, error) {
	target := t.String()
	conn, err := link.ConnectHost(link.WithStart(ctx), deps, t.Host, c.Trace)
	if err != nil {
		return base.Result{}, err
	}
	defer conn.Close()

	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	events := []json.RawMessage{}
	current := ""
	onEvent := func(raw json.RawMessage) error {
		events = append(events, raw)
		var ev struct {
			Kind  string `json:"kind"`
			State string `json:"state"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.State != "" {
			current = ev.State
		}
		return nil
	}
	var res session.WaitResult
	err = conn.Stream(ctx, "wait", session.WaitParams{Name: t.Name}, onEvent, &res)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return base.Result{}, &base.Error{
			Message: fmt.Sprintf("timed out after %s; %s is %s", timeout, target, sessions.OrUnknown(current)),
			Hint:    fmt.Sprintf("op wait %s again, or op peek %s", target, target),
			Code:    base.CodeTimedOut,
		}
	case err != nil:
		return base.Result{}, sessions.StreamError(err, t)
	}
	t = sessions.AnsweredTarget(t, res.Name)
	target = t.String()
	if res.Terminal && res.Outcome == session.OutcomeExited && res.Reason == "tool_exit" && res.ExitCode != nil {
		doc := struct {
			Target   string            `json:"target"`
			Outcome  string            `json:"outcome"`
			State    session.State     `json:"state"`
			Reason   string            `json:"reason"`
			ExitCode int               `json:"exit_code"`
			Terminal bool              `json:"terminal"`
			Events   []json.RawMessage `json:"events"`
		}{target, res.Outcome, res.State, res.Reason, *res.ExitCode, true, events}
		return base.Result{Text: fmt.Sprintf("%s exited with code %d\n", target, *res.ExitCode), Data: doc}, nil
	}
	switch res.Outcome {
	case session.OutcomeDead, session.OutcomeExited:
		code := base.CodeNotRunning
		if res.Outcome == session.OutcomeDead {
			code = base.CodeDead
		}
		hint := session.NotRunningHint(t.Name, res.Tool, res.State, res.Reason)
		if res.Terminal {
			hint = session.StartNewHint
		}
		return base.Result{}, &base.Error{
			Message: fmt.Sprintf("session %s is %s (%s)", target, res.State, res.Reason),
			Hint:    link.ShowHost(t.Host, hint),
			Code:    code,
		}
	}
	doc := struct {
		Target    string              `json:"target"`
		Outcome   string              `json:"outcome"`
		State     session.State       `json:"state"`
		Reason    string              `json:"reason"`
		Reply     string              `json:"reply"`
		Turn      int                 `json:"turn"`
		Questions []session.Question  `json:"questions,omitempty"`
		Stall     *session.StallBrief `json:"stall,omitempty"`
		Hint      string              `json:"hint,omitempty"`
		Events    []json.RawMessage   `json:"events"`
	}{target, res.Outcome, res.State, res.Reason, res.Reply, res.Turn, res.Questions, res.Stall, "", events}
	text := res.Reply
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	q := sessions.NewQuoter(deps, c)
	if q.Active() {
		text = q.Block(t, "last reply", text)
	}
	if res.Outcome == session.OutcomeNeedsYou {
		doc.Hint = fmt.Sprintf(`op answer %s latest "…"`, target)
		return base.Result{Text: text + sessions.NeedsYouText(t, res.Questions, doc.Hint, time.Now(), q), Data: doc, Exit: base.CodeNeedsYou}, nil
	}
	if res.Outcome == session.OutcomeStalled && res.Stall != nil {
		doc.Hint = "op peek " + target
		return base.Result{Text: text + stalledWaitText(t, res.Stall, doc.Hint, q), Data: doc, Exit: base.CodeStalled}, nil
	}
	return base.Result{Text: text, Data: doc}, nil
}

func stalledWaitText(t link.SessionTarget, s *session.StallBrief, hint string, q *sessions.Quoter) string {
	line := fmt.Sprintf("%s stalled (%s)", t, s.Reason)
	call := ""
	if s.ToolCall != "" {
		if q.Active() {
			call = q.Block(t, "stalled tool call", s.ToolCall)
		} else {
			line += ": " + sessions.OneLine(s.ToolCall)
		}
	}
	return fmt.Sprintf("%s; no output for %s\n%slook with: %s\n", line, time.Duration(s.LimitMS)*time.Millisecond, call, hint)
}
