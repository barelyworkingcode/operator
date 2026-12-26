package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

type SendParams struct {
	Name   string        `json:"name"`
	Text   string        `json:"text"`
	Images []ImageParams `json:"images,omitempty"`
	Re     string        `json:"re,omitempty"`    // the thread an operator's reply belongs to; a label, never read by authz
	Topic  string        `json:"topic,omitempty"` // move the worker target into this topic; a label, never read by authz
	// Signed is set by the page relay when the owner is signed in with the passkey. The node honours it only from
	// the page channel.
	Signed bool `json:"signed,omitempty"`
	Voice  bool `json:"voice,omitempty"` // dictated and read aloud; honoured only from the operator's page, never read by authz
}

// reForm is a session as <node>/<session>. Its charset has no quote, space, newline, < > or =, so the value
// cannot close or add an attribute of the block it is written into.
var reForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,79}$`)

// CheckRe is the one rule for a reply link: the CLI, the node and the transcript reader all use it.
func CheckRe(re string) error {
	if !reForm.MatchString(re) {
		return errors.New("re must be a session as <node>/<session>: letters, digits, . _ - and /, at most 80 characters")
	}
	return nil
}

type SendResult struct {
	Name        string      `json:"name"`
	MessageID   string      `json:"message_id"`
	ReceivedAt  time.Time   `json:"received_at,omitzero"`
	StateBefore State       `json:"state_before"`
	StateAfter  State       `json:"state_after"`
	Unanswered  int         `json:"unanswered"`
	Queued      bool        `json:"queued,omitempty"`
	Images      []ImageInfo `json:"images,omitempty"` // what the node stored, in order
	Topic       string      `json:"topic,omitempty"`  // the topic the node stamped on the message; none when it has none
	Btw         string      `json:"btw,omitempty"`    // a /btw send: the answer of the fork
}

// NotRunningHint names the state of a session that cannot take a message and the next command.
func NotRunningHint(name, _ string, state State, reason string) string {
	target := "local/" + name
	switch {
	case state == Dead && reason == "node_restart":
		return fmt.Sprintf("session %s is dead (node_restart): the node restarted while it ran; op resume %s", target, target)
	case state == Dead:
		return fmt.Sprintf("session %s is dead (%s); see ~/.op/sessions/%s/err.log, then op resume %s", target, reason, name, target)
	}
	return fmt.Sprintf("session %s is %s (%s); resume it with: op resume %s", target, state, reason, target)
}

// ended is the state of a session that has ended. Recover has made the disk true, so the state
// file alone says whether anything runs.
func ended(rec *Record) (State, string, bool) {
	st := rec.Status()
	return st.State, st.Reason, st.State.Ended()
}

func notRunning(rec *Record, state State, reason string) *protocol.Error {
	code := protocol.CodeSessionExited
	if state == Dead {
		code = protocol.CodeSessionDead
	}
	hint := NotRunningHint(rec.Name(), rec.Meta().Tool, state, reason)
	if isTerminalSession(rec) {
		hint = StartNewHint
	}
	return &protocol.Error{
		Code:    code,
		Message: fmt.Sprintf("session local/%s is %s, so the message was not delivered", rec.Name(), state),
		Hint:    hint,
	}
}

func (m *Manager) send(ctx context.Context, req serve.Request) (any, error) {
	var p SendParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`send params are {"name", "text", "images", "re"}`)
	}
	if len(p.Images) == 0 && strings.TrimSpace(p.Text) == "" {
		return nil, badParams("the message is empty")
	}
	if p.Re != "" {
		if err := CheckRe(p.Re); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: err.Error(), Hint: "use the sender as the message shows it, for example local/w1"}
		}
	}
	tooLarge := func(err error) error {
		return &protocol.Error{Code: protocol.CodeBadParams, Message: err.Error(), Hint: "put the rest in a file the session can read"}
	}
	if len(p.Images) == 0 {
		if err := CheckSend(p); err != nil {
			return nil, tooLarge(err)
		}
	}
	rec, run, err := m.resolveTarget(req.Caller, p.Name, p.Topic)
	if err != nil {
		return nil, err
	}
	var imgs []checkedImage
	if len(p.Images) > 0 {
		if isTerminalSession(rec) {
			return nil, refuseTerminalImages(rec.Name(), req)
		}
		var perr *protocol.Error
		if imgs, perr = checkImages(p.Images); perr != nil {
			return nil, perr
		}
		if err := CheckSend(p); err != nil {
			return nil, tooLarge(err)
		}
		if strings.TrimSpace(p.Text) == "" {
			p.Text = ""
		}
	}
	// A send the harness will refuse leaves no topic state behind, so the refusal comes before the stamp.
	if !isTerminalSession(rec) {
		if state, reason, gone := ended(rec); gone {
			return nil, notRunning(rec, state, reason)
		}
	}
	if isBtw(rec, p.Text) {
		return m.btw(ctx, rec, run, p, req, len(imgs) > 0)
	}
	if perr := checkRawSlash(rec, p, len(imgs) > 0); perr != nil {
		return nil, perr
	}
	if isRawSlash(rec, p.Text) && strings.Fields(p.Text)[0] == "/clear" && clearsByRestart(rec) {
		before, err := m.clearByRestart(ctx, rec.Name(), req.Trace, false)
		if err != nil {
			return nil, err
		}
		return SendResult{
			Name: rec.Name(), MessageID: rec.nextMessageID(), ReceivedAt: time.Now().UTC(),
			StateBefore: before, StateAfter: rec.Status().State,
		}, nil
	}
	topicID, err := m.stampTopic(rec, req.Caller, &p)
	if err != nil {
		return nil, err
	}
	res, err := m.deliverWith(ctx, rec, run, p.Text, imgs, req, p.Re, topicID, isRawSlash(rec, p.Text), false, p.Voice, p.Name)
	if err != nil {
		return nil, err
	}
	res.Topic = topicID
	msg := Message{ID: res.MessageID, Text: p.Text, From: req.Caller, Re: p.Re, Topic: topicID, Voice: p.Voice}
	if isTerminalSession(rec) { // typed keys are never queued, so deliverWith logged no row
		m.afterDeliver(rec, msg, req.Caller, p.Name)
	} else {
		m.afterTaken(rec, msg, req.Caller)
	}
	return res, nil
}

// refuseTerminalImages is check 1. A caller outside operator class gets the typing refusal first, as for any send to a terminal session.
func refuseTerminalImages(name string, req serve.Request) *protocol.Error {
	if perr := refuseTyping(name, req); perr != nil {
		return perr
	}
	return &protocol.Error{
		Code:    protocol.CodeBadParams,
		Message: fmt.Sprintf("session local/%s runs a tool that cannot read images, so the message was not delivered", name),
		Hint:    "send the text alone, or put the image in a file the tool can open",
	}
}

// deliver queues a text for a session and writes it to the harness: the part of send that answer shares.
func (m *Manager) deliver(ctx context.Context, rec *Record, run Running, text string, req serve.Request) (SendResult, error) {
	return m.deliverWith(ctx, rec, run, text, nil, req, "", "", false, true, false, "")
}

// deliverMsg queues text, with a reply link and the topic the node stamped, and writes it to the harness; raw sends it as typed, with no wrapper. A terminal session types the text and ignores both.
func (m *Manager) deliverMsg(ctx context.Context, rec *Record, run Running, text string, imgs []checkedImage, req serve.Request, re, topicID string, raw, voice bool) (SendResult, error) {
	return m.deliverWith(ctx, rec, run, text, imgs, req, re, topicID, raw, false, voice, "")
}

func (m *Manager) deliverWith(ctx context.Context, rec *Record, run Running, text string, imgs []checkedImage, req serve.Request, re, topicID string, raw, noNote, voice bool, logTo string) (SendResult, error) {
	p := SendParams{Name: rec.Name(), Text: text}
	if isTerminalSession(rec) {
		if len(imgs) > 0 {
			return SendResult{}, refuseTerminalImages(rec.Name(), req)
		}
		return m.typeKeys(ctx, rec, run, text, req)
	}
	if state, reason, gone := ended(rec); gone {
		return SendResult{}, notRunning(rec, state, reason)
	}
	if run == nil {
		return SendResult{}, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("session local/%s has no running harness", p.Name), Hint: "run: op ps",
		}
	}
	if err := ctx.Err(); err != nil {
		return SendResult{}, err // the caller left before the message was queued
	}
	msg, err := rec.enqueueRaw(p.Text, imgs, req.Caller, m.authorityOf(req.Caller), req.Trace, re, topicID, raw, noNote, voice)
	if err != nil {
		return SendResult{}, failed(err)
	}
	if logTo != "" {
		m.logQueued(rec, msg, req.Caller, logTo)
	}
	receipt, err := run.Deliver(ctx, msg)
	if errors.Is(err, ErrAttached) {
		m.log(p.Name, "session.send", "info", fmt.Sprintf("message %s queued for %s (attached)", msg.ID, p.Name), req.Trace, nil)
		return SendResult{
			Name: p.Name, MessageID: msg.ID, StateBefore: Attached, StateAfter: Attached,
			Unanswered: rec.Status().Unanswered, Queued: true, Images: imageInfos(msg.Images),
		}, nil
	}
	if errors.Is(err, ErrNotRunning) {
		if rec.Trash() != "" {
			return SendResult{}, notFound(p.Name) // killed while this send waited: the session is gone
		}
		st := rec.Status()
		return SendResult{}, notRunning(rec, st.State, st.Reason)
	}
	if err != nil {
		return SendResult{}, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("session local/%s did not take the message: %v", p.Name, err),
			Hint: "run: op ps",
		}
	}
	m.logSend(p.Name, receipt.ID, req.Trace)
	return SendResult{
		Name: p.Name, MessageID: receipt.ID, ReceivedAt: receipt.ReceivedAt,
		StateBefore: receipt.Before, StateAfter: receipt.After, Unanswered: receipt.Unanswered,
		Images: imageInfos(msg.Images),
	}, nil
}

// authorityOf is what the node proved about a caller, for the queued message. A tailnet caller's
// authority comes from its peer's rating.
func (m *Manager) authorityOf(c protocol.Caller) *authz.MessageAuthority {
	if m.pairs == nil {
		return nil
	}
	a := m.pairs.AuthorityOf(c)
	return &a
}

// isRawSlash is true for a send to a headless session whose text starts with / at byte zero.
func isRawSlash(rec *Record, text string) bool {
	return strings.HasPrefix(text, "/") && !isTerminalSession(rec)
}

func clearsByRestart(rec *Record) bool {
	a, ok := adapter.Lookup(rec.Meta().Adapter)
	return ok && a.Caps().ClearByRestart
}

// checkRawSlash refuses a slash line the session's harness cannot take as a command, so it is never sent as chat.
func checkRawSlash(rec *Record, p SendParams, hasImages bool) *protocol.Error {
	if !isRawSlash(rec, p.Text) {
		return nil
	}
	name := rec.Meta().Adapter
	if a, ok := adapter.Lookup(name); ok {
		caps := a.Caps()
		if !caps.RawSlash {
			return &protocol.Error{
				Code:    protocol.CodeFailed,
				Message: name + " does not support slash commands",
				Hint:    "type in it: op attach local/" + rec.Name(),
			}
		}
		if word := strings.Fields(p.Text)[0]; caps.SlashRefusal != nil {
			if h := caps.SlashRefusal(word); h != "" {
				return &protocol.Error{Code: protocol.CodeFailed, Message: word + " cannot run in an " + name + " session", Hint: h}
			}
		}
	}
	if hasImages {
		return &protocol.Error{
			Code:    protocol.CodeBadParams,
			Message: "a slash command takes text alone, so the images were not sent",
			Hint:    "send the slash line without --image, or send the images in a plain message",
		}
	}
	return nil
}
