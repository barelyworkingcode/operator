package answer

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"fmt"
	"regexp"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/session"
)

var answerID = regexp.MustCompile(`^(latest|q-[0-9]{6})$`)

func QuestionsVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "questions",
		Summary: "list the questions of a session, oldest first",
		Usage:   "op questions <session> [--json]",
		Args:    []base.Arg{{Name: "session", Summary: sessions.SessionArg, Required: true}},
		Handler: func(c base.Call) (base.Result, error) {
			t, err := link.ParseSessionTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			var res session.QuestionsResult
			if err := link.CallNode(deps, t.Host, c.Trace, "questions", session.QuestionsParams{Name: t.Name}, &res); err != nil {
				return base.Result{}, err
			}
			doc := struct {
				Target    string             `json:"target"`
				Name      string             `json:"name"`
				State     session.State      `json:"state"`
				Questions []session.Question `json:"questions"`
			}{t.String(), res.Name, res.State, res.Questions}
			return base.Result{Text: questionsText(t, res.Questions, time.Now(), sessions.NewQuoter(deps, c)), Data: doc}, nil
		},
	}
}

func questionsText(t link.SessionTarget, qs []session.Question, now time.Time, quo *sessions.Quoter) string {
	if len(qs) == 0 {
		return "no questions on " + t.String() + "\n"
	}
	var b strings.Builder
	for _, q := range qs {
		if quo.Active() {
			fmt.Fprintf(&b, "%s  %-9s  %s", q.ID, q.State, sessions.Age(now.Sub(q.AskedAt)))
			if q.State == session.QuestionAnswered {
				fmt.Fprintf(&b, " -> %s", sessions.OneLine(q.Answer))
			}
			b.WriteString("\n")
			b.WriteString(quo.Block(t, "question", q.Question))
			if q.State == session.QuestionPending {
				b.WriteString(quo.Block(t, "recommendation", q.Recommendation))
			}
			continue
		}
		fmt.Fprintf(&b, "%s  %-9s  %s  %s", q.ID, q.State, sessions.Age(now.Sub(q.AskedAt)), sessions.OneLine(q.Question))
		switch {
		case q.State == session.QuestionAnswered:
			fmt.Fprintf(&b, " -> %s", sessions.OneLine(q.Answer))
		case q.State == session.QuestionPending && q.Recommendation != "":
			fmt.Fprintf(&b, " (recommended: %s)", sessions.OneLine(q.Recommendation))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "answer",
		Summary: "answer a question of a session with its context, or dismiss it",
		Usage:   "op answer <session> <id|latest> (<text> | --dismiss) [--json]",
		Args: []base.Arg{
			{Name: "session", Summary: sessions.SessionArg, Required: true},
			{Name: "id", Summary: "latest, or q- and six digits", Required: true},
			{Name: "text", Summary: "the answer"},
		},
		Flags: []base.Flag{{Name: "--dismiss", Summary: "close the question and tell the asker no answer follows"}},
		Handler: func(c base.Call) (base.Result, error) {
			t, err := link.ParseSessionTarget(c.Args[0])
			if err != nil {
				return base.Result{}, err
			}
			target := t.String()
			hint := fmt.Sprintf(`pass one of: op answer %s <id|latest> "…", op answer %s <id|latest> --dismiss`, target, target)
			if !answerID.MatchString(c.Args[1]) {
				return base.Result{}, base.Usage(hint, "%q is not a question id", c.Args[1])
			}
			_, dismiss := c.Flags["--dismiss"]
			text := ""
			if len(c.Args) > 2 {
				text = c.Args[2]
			}
			switch {
			case dismiss && len(c.Args) > 2:
				return base.Result{}, base.Usage(hint, "an answer and --dismiss together")
			case !dismiss && strings.TrimSpace(text) == "":
				return base.Result{}, base.Usage(hint, "no answer given")
			}
			if !dismiss {
				if err := session.CheckMessage(t.Name, text); err != nil {
					return base.Result{}, sessions.TooLargeMessage(err.Error())
				}
			}
			var res session.AnswerResult
			params := session.AnswerParams{Name: t.Name, ID: c.Args[1], Text: text, Dismiss: dismiss}
			if err := link.CallNode(deps, t.Host, c.Trace, "answer", params, &res); err != nil {
				return base.Result{}, err
			}
			waitHint := "op wait " + target
			if !dismiss && !res.Queued {
				res.Next = waitHint
			}
			doc := struct {
				session.AnswerResult
				Target string `json:"target"`
			}{res, target}
			switch {
			case res.Outcome == session.QuestionDismissed:
				if res.MessageID != "" {
					return base.Result{Text: fmt.Sprintf("dismissed %s on %s with %s (%s)\n", res.QuestionID, target, res.MessageID, res.StateAfter), Data: doc}, nil
				}
				return base.Result{Text: fmt.Sprintf("dismissed %s on %s (%s)\n", res.QuestionID, target, res.StateAfter), Data: doc}, nil
			case res.Queued:
				out := fmt.Sprintf("queued the answer to %s as %s for %s: it is attached; it is delivered after the detach\n", res.QuestionID, res.MessageID, target)
				return base.Result{Text: out, Data: doc, Exit: base.CodeQueued}, nil
			}
			return base.Result{Text: fmt.Sprintf("answered %s on %s with %s (%s)\nnext: %s\n", res.QuestionID, target, res.MessageID, res.StateAfter, waitHint), Data: doc}, nil
		},
	}
}
