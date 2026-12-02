package session

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

const (
	questionsFile = "questions.json"

	QuestionPending   = "pending"
	QuestionAnswered  = "answered"
	QuestionDismissed = "dismissed"

	maxPendingQuestions = 100
	maxClosedQuestions  = 100
	MaxQuestionBytes    = 4 << 10
)

var (
	ErrNoQuestion       = errors.New("no such question")
	ErrQuestionClosed   = errors.New("the question is closed")
	ErrTooManyQuestions = errors.New("too many questions are pending")
)

// Question is one entry of questions.json.
type Question struct {
	ID                string     `json:"id"`
	Question          string     `json:"question"`
	Recommendation    string     `json:"recommendation,omitempty"`
	To                string     `json:"to,omitempty"` // the session noticed or delivered to at the ask; "" when none
	AskedAt           time.Time  `json:"asked_at"`
	AskedTurn         int        `json:"asked_turn"`
	State             string     `json:"state"`
	ClosedAt          *time.Time `json:"closed_at,omitempty"`
	ClosedBy          string     `json:"closed_by,omitempty"` // "owner", or <node>/<session> of the chief that closed it
	StateWhenAnswered State      `json:"state_when_answered,omitempty"`
	Answer            string     `json:"answer,omitempty"`
	MessageID         string     `json:"message_id,omitempty"`
	Trace             string     `json:"trace,omitempty"`
}

// Closing is how CloseQuestion closes a question.
type Closing struct {
	Outcome           string // QuestionAnswered or QuestionDismissed
	Answer, MessageID string // answered only
	StateWhenAnswered State  // answered only
	By                string // who closes it: "owner" or <node>/<session>
	Trace             string
}

type questionFile struct {
	Next      int        `json:"next"`
	Questions []Question `json:"questions"`
}

func (r *Record) loadQuestions() (questionFile, error) {
	qf := questionFile{Next: 1}
	err := readJSON(filepath.Join(r.dir, questionsFile), &qf)
	if errors.Is(err, fs.ErrNotExist) {
		return questionFile{Next: 1}, nil
	}
	return qf, err
}

func (r *Record) saveQuestions(qf questionFile) error {
	closed := 0
	for _, q := range qf.Questions {
		if q.State != QuestionPending {
			closed++
		}
	}
	kept := qf.Questions[:0:0]
	for _, q := range qf.Questions {
		if q.State != QuestionPending && closed > maxClosedQuestions {
			closed--
			continue
		}
		kept = append(kept, q)
	}
	qf.Questions = kept
	return writeJSON(filepath.Join(r.dir, questionsFile), qf)
}

func pendingOf(qs []Question) []Question {
	var out []Question
	for _, q := range qs {
		if q.State == QuestionPending {
			out = append(out, q)
		}
	}
	return out
}

// Questions are every kept question, oldest first.
func (r *Record) Questions() []Question {
	r.mu.Lock()
	defer r.mu.Unlock()
	qf, _ := r.loadQuestions()
	return qf.Questions
}

// Pending are the pending questions, oldest first.
func (r *Record) Pending() []Question {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pendingLocked()
}

func (r *Record) pendingLocked() []Question {
	qf, _ := r.loadQuestions()
	return pendingOf(qf.Questions)
}

// Question finds one by id; "latest" is the newest pending one.
func (r *Record) Question(id string) (Question, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	qf, err := r.loadQuestions()
	if err != nil {
		return Question{}, err
	}
	i, err := indexOf(qf.Questions, id)
	if err != nil {
		return Question{}, err
	}
	return qf.Questions[i], nil
}

func indexOf(qs []Question, id string) (int, error) {
	for i := len(qs) - 1; i >= 0; i-- {
		if (id == "latest" && qs[i].State == QuestionPending) || qs[i].ID == id {
			return i, nil
		}
	}
	return 0, ErrNoQuestion
}

// A question is pending until CloseQuestion makes it answered or dismissed, once; it never goes back. Ask moves
// an idle or running session to needs-you under the same lock. CloseQuestion moves a needs-you session back to
// idle (running for a terminal session) when none is left pending. In any other session state the question
// waits for settle, which every rest path calls (turn end, deliver, resume, attach).
// Ask adds a pending question and writes its event. An idle or running session becomes needs-you in the same step.
func (r *Record) Ask(question, recommendation, to, trace string) (Question, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.trash != "" {
		return Question{}, ErrNotRunning
	}
	qf, err := r.loadQuestions()
	if err != nil {
		return Question{}, err
	}
	if len(pendingOf(qf.Questions)) >= maxPendingQuestions {
		return Question{}, ErrTooManyQuestions
	}
	now := time.Now().UTC()
	q := Question{
		ID: fmt.Sprintf("q-%06d", qf.Next), Question: question, Recommendation: recommendation, To: to,
		AskedAt: now, AskedTurn: r.status.Turns, State: QuestionPending, Trace: trace,
	}
	qf.Next++
	qf.Questions = append(qf.Questions, q)
	if err := r.saveQuestions(qf); err != nil {
		return Question{}, err
	}
	ev := Event{Kind: EventQuestion, QuestionID: q.ID, Question: question, Recommendation: recommendation, Trace: trace}
	if _, err := r.updateLocked(nil, ev, nil); err != nil {
		return q, err
	}
	_, err = r.updateLocked(func(s Status) bool { return s.State == Idle || s.State == StateRunning },
		Event{Kind: EventState, State: NeedsYou, Reason: reasonAsk, QuestionID: q.ID, Turn: r.status.Turns, Trace: trace},
		func(s *Status) { s.State, s.Reason = NeedsYou, reasonAsk })
	return q, err
}

// CloseQuestion closes a pending question and writes the answer event. A close that leaves
// none pending turns a needs-you session idle, or running for a terminal session.
func (r *Record) CloseQuestion(id string, c Closing) (Question, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.trash != "" {
		return Question{}, ErrNotRunning
	}
	qf, err := r.loadQuestions()
	if err != nil {
		return Question{}, err
	}
	i, err := indexOf(qf.Questions, id)
	if err != nil {
		return Question{}, err
	}
	if qf.Questions[i].State != QuestionPending {
		return qf.Questions[i], ErrQuestionClosed
	}
	now := time.Now().UTC()
	q := &qf.Questions[i]
	q.State, q.ClosedAt, q.ClosedBy = c.Outcome, &now, c.By
	if c.Outcome == QuestionAnswered {
		q.Answer, q.MessageID, q.StateWhenAnswered = c.Answer, c.MessageID, c.StateWhenAnswered
	}
	closed := *q
	if err := r.saveQuestions(qf); err != nil {
		return Question{}, err
	}
	ev := Event{Kind: EventAnswer, QuestionID: closed.ID, Outcome: c.Outcome, MessageID: c.MessageID, Trace: c.Trace}
	if _, err := r.updateLocked(nil, ev, nil); err != nil {
		return closed, err
	}
	if len(pendingOf(qf.Questions)) == 0 {
		reason := reasonDismiss
		if c.Outcome == QuestionAnswered {
			reason = reasonAnswer
		}
		rest := Idle
		if isTerminalSession(r) {
			rest = StateRunning
		}
		_, err = r.updateLocked(func(s Status) bool { return s.State == NeedsYou },
			Event{Kind: EventState, State: rest, Reason: reason, Trace: c.Trace},
			func(s *Status) { s.State, s.Reason = rest, reason })
	}
	return closed, err
}

// settle is the rest rule (DESIGN section 6): where a session comes to rest it is needs-you with
// the newest pending question, else idle. It runs under the record's lock, so an ask that races
// it is seen by one or the other. extra changes the status further.
func (r *Record) settle(cond func(Status) bool, reason, trace string, turn int, extra func(*Status)) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	state, ev := Idle, Event{Kind: EventState, State: Idle, Reason: reason, Turn: turn, Trace: trace}
	if pending := r.pendingLocked(); len(pending) > 0 {
		state, reason = NeedsYou, reasonAsk
		ev.State, ev.Reason, ev.QuestionID = NeedsYou, reasonAsk, pending[len(pending)-1].ID
	}
	return r.updateLocked(cond, ev, func(s *Status) {
		s.State, s.Reason = state, reason
		if extra != nil {
			extra(s)
		}
	})
}

// firstLine is the first line of text, cut at n code points.
func firstLine(text string, n int) string {
	first, _, _ := strings.Cut(text, "\n")
	return cut(strings.TrimSuffix(first, "\r"), n)
}
