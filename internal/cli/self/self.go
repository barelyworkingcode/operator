package self

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"context"
	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/session"
)

// selfName is the session the running tool belongs to. The verb checks it before any connection.
func selfName(deps base.Deps, verb string) (string, error) {
	name, err := link.SessionEnv(deps)
	if err != nil {
		return "", err
	}
	if name == "" {
		return "", base.Usage(fmt.Sprintf("run it from a session op started; see op help %s", verb),
			"op %s acts on the session that runs it, and %s is not set", verb, session.SessionEnv)
	}
	return name, nil
}

// callSelf sends one self-method to the local node, naming the session in hello.
func callSelf(deps base.Deps, c base.Call, name, method string, params, result any) error {
	conn, err := link.ConnectSelf(deps, c.Trace, name)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.Call(context.Background(), method, params, result); err != nil {
		return link.NodeCallError(hosts.Local, fmt.Errorf("%s: %w", method, err))
	}
	return nil
}

func selfText(c base.Call, verb, what string) (string, error) {
	text := c.Args[0]
	if strings.TrimSpace(text) == "" {
		return "", base.Usage(fmt.Sprintf("pass the %s as one argument: op %s \"…\"", what, verb), "the %s is empty", what)
	}
	return text, nil
}

func NoteVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "note",
		Summary: "set the note of the session that runs this command",
		Usage:   "op note <text> [--json]",
		Args:    []base.Arg{{Name: "text", Summary: "what the session is doing; the first line, cut at 120 characters", Required: true}},
		Handler: func(c base.Call) (base.Result, error) {
			name, err := selfName(deps, "note")
			if err != nil {
				return base.Result{}, err
			}
			text, err := selfText(c, "note", "note")
			if err != nil {
				return base.Result{}, err
			}
			var res session.NoteResult
			if err := callSelf(deps, c, name, "note", session.NoteParams{Text: text}, &res); err != nil {
				return base.Result{}, err
			}
			target := link.SessionTarget{Host: hosts.Local, Name: res.Name}.String()
			doc := struct {
				session.NoteResult
				Target string `json:"target"`
			}{res, target}
			return base.Result{Text: "note set on " + target + "\n", Data: doc}, nil
		},
	}
}

func WaitingVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "waiting",
		Summary: "tell op what the session that runs this command waits on, so op holds its idle notices",
		Usage:   `op waiting <duration> "<what>" | op waiting --clear [--json]`,
		Args: []base.Arg{
			{Name: "duration", Summary: "how long the wait lasts, such as 45m or 2700 (seconds); at most the wait_max setting, 4h by default"},
			{Name: "what", Summary: "what the session waits on; the first line, cut at 80 characters"},
		},
		Flags: []base.Flag{{Name: "--clear", Summary: "end the declared wait now"}},
		Handler: func(c base.Call) (base.Result, error) {
			name, err := selfName(deps, "waiting")
			if err != nil {
				return base.Result{}, err
			}
			_, clear := c.Flags["--clear"]
			var params session.WaitingParams
			switch {
			case clear && len(c.Args) > 0:
				return base.Result{}, base.Usage(`pass --clear alone, or a duration and what the session waits on: op waiting 45m "CI on the PR"`, "--clear takes no argument")
			case clear:
				params.Clear = true
			case len(c.Args) < 2:
				return base.Result{}, base.Usage(`pass a duration and what the session waits on: op waiting 45m "CI on the PR"`, "op waiting needs a duration and a description")
			default:
				d, err := base.ParseDuration(c.Args[0])
				if err != nil || d < time.Second {
					return base.Result{}, base.Usage(`pass a duration of 1s or more, such as 45m or a number of seconds: op waiting 45m "CI on the PR"`, "%q is not a wait", c.Args[0])
				}
				if _, err := selfText(c, "waiting", "description"); err != nil {
					return base.Result{}, err
				}
				params = session.WaitingParams{DurationMS: d.Milliseconds(), What: c.Args[1]}
			}
			var res session.WaitingResult
			if err := callSelf(deps, c, name, "waiting.set", params, &res); err != nil {
				return base.Result{}, err
			}
			target := link.SessionTarget{Host: hosts.Local, Name: res.Name}.String()
			doc := struct {
				session.WaitingResult
				Target string `json:"target"`
			}{res, target}
			if res.Until == nil {
				return base.Result{Text: "wait cleared on " + target + "\n", Data: doc}, nil
			}
			return base.Result{Text: fmt.Sprintf("%s waits until %s\n", target, res.Until.Format(time.RFC3339)), Data: doc}, nil
		},
	}
}

func RenameVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "rename",
		Summary: "set the title of a session: the one that runs this command, or another by name",
		Usage:   "op rename [<session>] <title> [--json]",
		Args: []base.Arg{
			{Name: "session-or-title", Summary: "with one argument, the new title of the session that runs this command; with two, the session to rename: name, local/name or <host>/name (an operator or chief may name any, a worker only its own)", Required: true},
			{Name: "title", Summary: "the new title; the first line, cut at 60 characters"},
		},
		Handler: func(c base.Call) (base.Result, error) {
			if len(c.Args) < 2 {
				return renameSelf(deps, c)
			}
			target, err := link.ParseSessionTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			title := c.Args[1]
			if strings.TrimSpace(title) == "" {
				return base.Result{}, base.Usage("pass the title as one argument: op rename <session> \"…\"", "the title is empty")
			}
			var res session.RenameResult
			if err := link.CallNode(deps, target.Host, c.Trace, "rename", session.RenameParams{Title: title, Name: target.Name}, &res); err != nil {
				return base.Result{}, err
			}
			if res.Name != target.Name {
				return base.Result{}, base.Failed("upgrade the node on "+target.Host, "the node renamed %s, not %s: it is older than this op", res.Name, target.Name)
			}
			return renameResult(target.Host, res), nil
		},
	}
}

func renameSelf(deps base.Deps, c base.Call) (base.Result, error) {
	name, err := selfName(deps, "rename")
	if err != nil {
		return base.Result{}, err
	}
	title, err := selfText(c, "rename", "title")
	if err != nil {
		return base.Result{}, err
	}
	var res session.RenameResult
	if err := callSelf(deps, c, name, "rename", session.RenameParams{Title: title}, &res); err != nil {
		return base.Result{}, err
	}
	return renameResult(hosts.Local, res), nil
}

func renameResult(host string, res session.RenameResult) base.Result {
	target := link.SessionTarget{Host: host, Name: res.Name}.String()
	doc := struct {
		session.RenameResult
		Target string `json:"target"`
	}{res, target}
	return base.Result{Text: fmt.Sprintf("%s is now titled: %s\n", target, res.Title), Data: doc}
}

func AskVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "ask",
		Summary: "record a question of the session that runs this command, and return at once",
		Usage:   "op ask <question> [--rec <answer>] [--to <session>] [--no-forward] [--json]",
		Args:    []base.Arg{{Name: "question", Summary: "the question, at most 4 KiB", Required: true}},
		Flags: []base.Flag{
			{Name: "--rec", Value: "answer", Summary: "the answer the session will act on if nobody answers, at most 4 KiB"},
			{Name: "--to", Value: "session", Summary: "also deliver the question to this session on this node: a name or local/name; chief notifies the chief"},
			{Name: "--no-forward", Summary: "only record the question: do not notify the chief"},
		},
		Handler: func(c base.Call) (base.Result, error) {
			name, err := selfName(deps, "ask")
			if err != nil {
				return base.Result{}, err
			}
			question, err := selfText(c, "ask", "question")
			if err != nil {
				return base.Result{}, err
			}
			rec := c.Flags["--rec"]
			if len(question) > session.MaxQuestionBytes || len(rec) > session.MaxQuestionBytes {
				return base.Result{}, base.Usage("shorten it", "a question and a recommendation are each at most %d bytes", session.MaxQuestionBytes)
			}
			to, bare, noForward, err := askRoute(c)
			if err != nil {
				return base.Result{}, err
			}
			params := session.AskParams{Question: question, Recommendation: rec, To: to, NoForward: noForward}
			var res session.AskResult
			// A default ask forwards to the chief, so a bound remote worker's follows its topic too.
			forwardsToChief := to == "" && !noForward
			reached, err := sessions.ReachChief(deps, link.SessionTarget{Host: hosts.Local, Name: to}, bare || forwardsToChief, c.Trace, func(t link.SessionTarget) (err error) {
				if t.Host != hosts.Local {
					res, err = askChiefOn(deps, c, name, t.Host, params)
					return err
				}
				if err = callSelf(deps, c, name, "ask", params, &res); err != nil {
					return err
				}
				return checkAskForwarded(to, res)
			})
			if err != nil {
				return base.Result{}, err
			}
			doc := struct {
				session.AskResult
				Target string `json:"target"`
			}{res, link.SessionTarget{Host: hosts.Local, Name: res.Name}.String()}
			if res.To != "" {
				doc.To = link.SessionTarget{Host: reached.Host, Name: res.To}.String()
			}
			text := res.QuestionID + "\nqueued: this call does not wait for the answer. End your turn now; the answer arrives as a new message.\n"
			return base.Result{Text: text, Data: doc}, nil
		},
	}
}
