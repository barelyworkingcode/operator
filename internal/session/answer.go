package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

var questionID = regexp.MustCompile(`^q-[0-9]{6}$`)

type QuestionsParams struct {
	Name string `json:"name"`
}

type QuestionsResult struct {
	Name      string     `json:"name"`
	State     State      `json:"state"`
	Questions []Question `json:"questions"`
}

type AnswerParams struct {
	Name    string `json:"name"`
	ID      string `json:"id"`
	Text    string `json:"text,omitempty"`
	Dismiss bool   `json:"dismiss"`
}

type AnswerResult struct {
	Name             string `json:"name"`
	QuestionID       string `json:"question_id"`
	Outcome          string `json:"outcome"`
	MessageID        string `json:"message_id,omitempty"`
	StateBefore      State  `json:"state_before"`
	StateAfter       State  `json:"state_after"`
	PendingQuestions int    `json:"pending_questions"`
	Queued           bool   `json:"queued"`
	Next             string `json:"next,omitempty"`
}

func (m *Manager) questions(_ context.Context, req serve.Request) (any, error) {
	var p QuestionsParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`questions params are {"name"}`)
	}
	rec, _, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	qs := rec.Questions()
	if qs == nil {
		qs = []Question{}
	}
	return QuestionsResult{Name: p.Name, State: rec.Status().State, Questions: qs}, nil
}

func (m *Manager) answer(ctx context.Context, req serve.Request) (any, error) {
	var p AnswerParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`answer params are {"name", "id", "text", "dismiss"}`)
	}
	if p.ID != "latest" && !questionID.MatchString(p.ID) {
		return nil, badParams(`the id is "latest" or q- and six digits`)
	}
	hasText := strings.TrimSpace(p.Text) != ""
	if hasText == p.Dismiss {
		return nil, badParams("give the answer text, or dismiss, and not both")
	}
	rec, run, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	rec.answerMu.Lock()
	defer rec.answerMu.Unlock()
	q, err := rec.Question(p.ID)
	if err != nil {
		return nil, questionError(rec, err)
	}
	if q.State != QuestionPending {
		return nil, closedError(rec, q)
	}
	by := closer(req.Caller)
	before := rec.Status()
	res := AnswerResult{Name: p.Name, QuestionID: q.ID, StateBefore: before.State}

	if p.Dismiss {
		res.Outcome = QuestionDismissed
		if _, _, gone := ended(rec); !gone && !isTerminalSession(rec) && run != nil {
			sent, err := m.deliver(ctx, rec, run, dismissMessage(q), req)
			if err != nil {
				return nil, err
			}
			res.MessageID, res.StateBefore, res.Queued = sent.MessageID, sent.StateBefore, sent.Queued
		}
		if _, err := rec.CloseQuestion(q.ID, Closing{Outcome: QuestionDismissed, By: by, Trace: req.Trace}); err != nil {
			return nil, questionError(rec, err)
		}
		return m.answered(rec, res, req.Trace), nil
	}

	if state, reason, gone := ended(rec); gone {
		return nil, notRunning(rec, state, reason)
	}
	text := p.Text
	if !isTerminalSession(rec) {
		text = answerMessage(q, before.State, before.Turns-q.AskedTurn, p.Text)
	}
	if err := CheckMessage(p.Name, text); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: err.Error(), Hint: "shorten the answer"}
	}
	sent, err := m.deliver(ctx, rec, run, text, req)
	if err != nil {
		return nil, err
	}
	res.Outcome, res.MessageID, res.StateBefore, res.Queued = QuestionAnswered, sent.MessageID, sent.StateBefore, sent.Queued
	answer := p.Text
	if isTerminalSession(rec) {
		answer = "" // typed keys may be a secret; the record keeps the message id only
	}
	closing := Closing{Outcome: QuestionAnswered, Answer: answer, MessageID: sent.MessageID, StateWhenAnswered: sent.StateBefore, By: by, Trace: req.Trace}
	if _, err := rec.CloseQuestion(q.ID, closing); err != nil {
		return nil, questionError(rec, err)
	}
	return m.answered(rec, res, req.Trace), nil
}

func (m *Manager) answered(rec *Record, res AnswerResult, trace string) AnswerResult {
	res.StateAfter = rec.Status().State
	res.PendingQuestions = len(rec.Pending())
	m.log(rec.Name(), "session.answer", "info", fmt.Sprintf("question %s of %s %s", res.QuestionID, rec.Name(), res.Outcome), trace, nil)
	return res
}

// closer is who a close is recorded under: the owner for an operator, else the calling chief as <node>/<session>.
func closer(c protocol.Caller) string {
	if c.Role == protocol.RoleOperator {
		return "owner"
	}
	node := c.Node
	if node == "" {
		node = "local"
	}
	if c.Remote() && c.Session == "" {
		return node + "/operator"
	}
	return node + "/" + c.Session
}

// closedError tells the loser of a race who closed the question.
func closedError(rec *Record, q Question) error {
	how := "answered"
	if q.State == QuestionDismissed {
		how = "dismissed"
	}
	msg := fmt.Sprintf("%s on local/%s was already %s", q.ID, rec.Name(), how)
	if q.ClosedBy != "" {
		msg += " by " + q.ClosedBy
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: msg, Hint: fmt.Sprintf("run: op questions local/%s", rec.Name())}
}

func questionError(rec *Record, err error) error {
	target := "local/" + rec.Name()
	switch {
	case errors.Is(err, ErrNoQuestion):
		return &protocol.Error{Code: protocol.CodeNotFound, Message: "no such question on " + target, Hint: "run: op questions " + target}
	case errors.Is(err, ErrQuestionClosed):
		return &protocol.Error{
			Code: protocol.CodeFailed, Message: "the question is already closed",
			Hint: fmt.Sprintf(`send a message instead: op send %s "…"`, target),
		}
	case errors.Is(err, ErrNotRunning):
		return notFound(rec.Name())
	}
	return failed(err)
}

// answerMessage is the text a session gets for an answer.
func answerMessage(q Question, state State, turnsSince int, answer string) string {
	rec := q.Recommendation
	if rec == "" {
		rec = "none given"
	}
	when := fmt.Sprintf("When the answer arrived you were still working (%s).", state)
	if state == NeedsYou {
		when = fmt.Sprintf("When the answer arrived your turn had ended and you were waiting (%s).", state)
	}
	turns := "turns"
	if turnsSince == 1 {
		turns = "turn"
	}
	return fmt.Sprintf("Your operator answered your question %s.\n"+
		"Question, asked %s: %s\n"+
		"Your recommendation: %s\n"+
		"%s %d %s had ended since you asked.\n"+
		"Answer: %s\n"+
		"If you went ahead on your recommendation and this answer differs, undo or adjust that work.\n",
		q.ID, q.AskedAt.Format(time.RFC3339Nano), q.Question, rec, when, turnsSince, turns, answer)
}

// dismissMessage is the text a session gets when its question is dismissed: no answer follows.
func dismissMessage(q Question) string {
	return fmt.Sprintf("Your question %s was dismissed without an answer.\n"+
		"Question, asked %s: %s\n"+
		"No answer follows. Go on without it; ask again only if it still blocks you.\n",
		q.ID, q.AskedAt.Format(time.RFC3339Nano), q.Question)
}
