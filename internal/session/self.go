package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const noteRunes = 120

type NoteParams struct {
	Text string `json:"text"`
}

type NoteResult struct {
	Name string `json:"name"`
	Note string `json:"note"`
}

type RenameParams struct {
	Title string `json:"title"`
	Name  string `json:"name,omitempty"` // the session to rename; empty is the caller's own
}

type RenameResult struct {
	Name  string `json:"name"`
	Title string `json:"title"`
}

type AskParams struct {
	Question       string `json:"question"`
	Recommendation string `json:"recommendation,omitempty"`
	To             string `json:"to,omitempty"`         // "chief" or a session name on this node
	NoForward      bool   `json:"no_forward,omitempty"` // record only: no delivery to the chief
}

type AskResult struct {
	Name             string    `json:"name"`
	QuestionID       string    `json:"question_id"`
	AskedAt          time.Time `json:"asked_at"`
	State            State     `json:"state"`
	PendingQuestions int       `json:"pending_questions"`
	To               string    `json:"to,omitempty"` // the resolved session name
	MessageID        string    `json:"message_id,omitempty"`
	Queued           bool      `json:"queued,omitempty"` // the target is attached
}

// selfRecord is the session a connection says it runs in.
func (m *Manager) selfRecord(req serve.Request) (*Record, error) {
	if req.Caller.Session == "" {
		return nil, &protocol.Error{
			Code: protocol.CodeBadParams, Message: req.Method + " acts on the session that runs it, and this connection names none",
			Hint: "run op " + req.Method + " from a session op started",
		}
	}
	rec, _, err := m.Lookup(req.Caller.Session)
	return rec, err
}

// claimRefused is nil when the node can tie the caller to rec; else a forbidden error (exit 13).
func claimRefused(c protocol.Caller, rec *Record, verb string) error {
	owns := c.Carrier != protocol.CarrierTailnet &&
		(c.Node != protocol.NodeUnknown || (c.GUID != "" && c.GUID == rec.Meta().GUID))
	if owns {
		return nil
	}
	return &protocol.Error{
		Code:    protocol.CodeForbidden,
		Message: fmt.Sprintf("%s of local/%s needs that session; this caller is not tied to it", verb, rec.Name()),
		Hint:    "run it from the session itself",
	}
}

func (m *Manager) note(_ context.Context, req serve.Request) (any, error) {
	var p NoteParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, badParams(`note params are {"text"}, and the text is not empty`)
	}
	note := firstLine(p.Text, noteRunes)
	if strings.TrimSpace(note) == "" {
		return nil, badParams(`note params are {"text"}, and the text is not empty`)
	}
	rec, err := m.selfRecord(req)
	if err != nil {
		return nil, err
	}
	if err := claimRefused(req.Caller, rec, "note"); err != nil {
		return nil, err
	}
	if err := rec.Update(Event{Kind: EventNote, Note: note, Trace: req.Trace}, func(s *Status) { s.Note = note }); err != nil {
		return nil, failed(err)
	}
	m.logLeadNote(rec, note)
	return NoteResult{Name: rec.Name(), Note: note}, nil
}

// renameTarget is the session a rename acts on. A worker may name only its own.
func (m *Manager) renameTarget(req serve.Request, name string) (*Record, error) {
	if name == "" {
		rec, err := m.selfRecord(req)
		if err != nil {
			return nil, err
		}
		if err := claimRefused(req.Caller, rec, "rename"); err != nil {
			return nil, err
		}
		return rec, nil
	}
	if req.Caller.Role == protocol.RoleWorker && req.Caller.Session != name {
		return nil, &protocol.Error{
			Code:    protocol.CodeForbidden,
			Message: fmt.Sprintf("a worker may rename only its own session, not local/%s", name),
			Hint:    `to ask your operator: op ask "…"`,
		}
	}
	rec, _, err := m.Lookup(name)
	if err != nil {
		return nil, err
	}
	if req.Caller.Role == protocol.RoleWorker && req.Caller.Session == name {
		if err := claimRefused(req.Caller, rec, "rename"); err != nil {
			return nil, err
		}
	}
	return rec, nil
}

func (m *Manager) rename(_ context.Context, req serve.Request) (any, error) {
	var p RenameParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return nil, badParams(`rename params are {"title"}, and the title is not empty`)
	}
	return m.renameSession(req, p.Name, p.Title)
}

// renameSession is the body of rename, which /name shares. name "" is the caller's own session.
func (m *Manager) renameSession(req serve.Request, name, rawTitle string) (RenameResult, error) {
	title := titleOf(rawTitle)
	if strings.TrimSpace(title) == "" {
		return RenameResult{}, badParams(`rename params are {"title"}, and the title is not empty`)
	}
	rec, err := m.renameTarget(req, name)
	if err != nil {
		return RenameResult{}, err
	}
	if err := rec.Update(Event{Kind: EventRename, Title: title, Trace: req.Trace, Role: req.Caller.Role}, func(s *Status) { s.Title = title }); err != nil {
		return RenameResult{}, failed(err)
	}
	return RenameResult{Name: rec.Name(), Title: title}, nil
}

func (m *Manager) ask(ctx context.Context, req serve.Request) (any, error) {
	var p AskParams
	if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(p.Question) == "" {
		return nil, badParams(`ask params are {"question", "recommendation"}, and the question is not empty`)
	}
	if len(p.Question) > MaxQuestionBytes || len(p.Recommendation) > MaxQuestionBytes {
		return nil, badParams("a question and a recommendation are each at most %d bytes", MaxQuestionBytes)
	}
	rec, err := m.selfRecord(req)
	if err != nil {
		return nil, err
	}
	var target *Record
	var targetRun Running
	notify := false // the target is the chief: it gets a notice, not the asker's message
	if p.To != "" {
		if target, targetRun, err = m.resolveTarget(req.Caller, p.To, ""); err != nil {
			return nil, err
		}
		if target.Name() == rec.Name() {
			return nil, badParams("a session cannot ask itself")
		}
		notify = p.To == ChiefAlias
	} else if !p.NoForward && !(rec.Meta().Role == SessionRoleChief && rec.Meta().LeadOf == "") {
		target, targetRun, err = m.resolveTarget(req.Caller, ChiefAlias, "")
		if err != nil {
			if _, topicErr := m.chiefFor(req.Caller, ""); topicErr != nil {
				return nil, topicErr
			}
			target = nil
		}
		notify = true
	}
	to := ""
	if target != nil {
		to = target.Name()
	}
	q, err := rec.Ask(p.Question, p.Recommendation, to, req.Trace)
	if errors.Is(err, ErrTooManyQuestions) {
		return nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: fmt.Sprintf("session local/%s has %d questions pending", rec.Name(), maxPendingQuestions),
			Hint:    "answer or dismiss some first: op questions local/" + rec.Name(),
		}
	}
	if err != nil {
		return nil, failed(err)
	}
	m.log(rec.Name(), "session.ask", "info", fmt.Sprintf("session %s asked %s", rec.Name(), q.ID), req.Trace, nil)
	if meta := rec.Meta(); meta.LeadOf != "" {
		m.bumpTopic(meta.LeadOf, rec.Name())
	} else if meta.Topic != "" {
		m.bumpTopic(meta.Topic, rec.Name())
	}
	res := AskResult{
		Name: rec.Name(), QuestionID: q.ID, AskedAt: q.AskedAt,
		State: rec.Status().State, PendingQuestions: len(rec.Pending()),
	}
	if target == nil {
		return res, nil
	}
	if notify {
		id, queued, err := m.noticeTarget(target.Name(), NoticeQuestion, questionNotice(rec.Name(), q.ID, p.Question, p.Recommendation))
		if err != nil {
			return nil, failed(err)
		}
		res.To, res.MessageID, res.Queued = target.Name(), id, queued
		return res, nil
	}
	text := QuestionMessage("local", rec.Name(), q.ID, p.Question, p.Recommendation)
	topicID := ""
	if !isChiefRecord(target) || target.Meta().LeadOf != "" || rec.Meta().Topic != "" || rec.Meta().LeadOf != "" {
		topicID, err = m.stampTopic(target, req.Caller, &SendParams{Name: target.Name()})
		if err != nil {
			return nil, err
		}
	}
	sent, err := m.deliverMsg(ctx, target, targetRun, text, nil, req, "", topicID, false, false)
	if err != nil {
		return nil, err
	}
	m.afterDeliver(target, Message{ID: sent.MessageID, Text: text, From: req.Caller, Topic: topicID}, req.Caller, target.Name())
	res.To, res.MessageID, res.Queued = target.Name(), sent.MessageID, sent.Queued
	return res, nil
}

// questionNotice is the body of the notice a chief gets for a pending question; the question and the recommendation are agent text, cut to a line.
func questionNotice(asker, id, question, recommendation string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "local/%s asked %s: %q\n", asker, id, firstLine(question, 200))
	if recommendation != "" {
		fmt.Fprintf(&b, "recommended: %q\n", firstLine(recommendation, 200))
	}
	fmt.Fprintf(&b, "If your written rules settle it, answer it: op answer local/%s %s \"…\". Otherwise leave it to the owner, who sees it pinned in the page. Do not ask it again with op ask.\n", asker, id)
	return b.String()
}

// QuestionMessage is the text a question puts in the target's input; origin is the asker's node.
func QuestionMessage(origin, asker, id, question, recommendation string) string {
	text := fmt.Sprintf("question %s from %s/%s: %s\n", id, origin, asker, question)
	if recommendation != "" {
		text += "recommended: " + recommendation + "\n"
	}
	return text + fmt.Sprintf("answer with: op answer %s/%s %s \"…\"", origin, asker, id)
}
