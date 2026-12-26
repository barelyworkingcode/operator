package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/topic"
)

const (
	logInputRunes  = 200
	logResultBytes = 4 << 10
	logDefaultPage = 200
	logMaxPage     = 1000
)

// TopicLogParams are the params of topic.log.
type TopicLogParams struct {
	ID    string `json:"id"`
	After int    `json:"after,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// TopicLogResult is the answer of topic.log. Last is the number of the last line returned, or After when none.
type TopicLogResult struct {
	ID    string       `json:"id"`
	Lines []topic.Line `json:"lines"`
	Last  int          `json:"last"`
	More  bool         `json:"more,omitempty"` // lines were left out to fit one frame; ask again after Last
}

// stateHook is the one call Record.updateLocked makes before it writes a state event. It is nil until a
// node registers the topic methods, and every hook body returns at once with the setting off.
var stateHook atomic.Pointer[func(r *Record, ev Event, prev, next Status)]

func (m *Manager) registerTopicLog(srv *serve.Server) {
	srv.Handle("topic.log", m.topicLog)
	srv.Handle("topic.record", m.topicRecord)
	srv.Handle("topic.summary", m.topicSummary)
	h := func(r *Record, ev Event, prev, next Status) {
		if ev.Kind == EventTurn {
			if r.Meta().LeadOf != "" {
				m.logTurn(r, ev.Turn) // a lead logs every turn: one that ends with input queued never rests
			}
			m.logReply(r, ev.Turn)
			return
		}
		if r.Meta().LeadOf != "" && (next.State == Idle || next.State == NeedsYou) {
			markLeadCursor(r)
		}
		if prev.State == Starting && prev.Reason == "start" {
			replyLast.LoadOrStore(r.Dir(), 0)
		}
		if next.State == Busy && prev.State != Busy && !isChiefRecord(r) {
			replyTopics.Store(r.Dir(), r.Meta().Topic)
		}
		m.logState(r, prev, next)
	}
	stateHook.Store(&h)
	hib := m.hibernate
	hibernateHook.Store(&hib)
	m.followReplies()
}

func (m *Manager) topicLog(_ context.Context, req serve.Request) (any, error) {
	p := TopicLogParams{Limit: logDefaultPage}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" || p.After < 0 {
		return nil, badParams(`topic.log params are {"id", "after", "limit"}`)
	}
	if p.Limit == 0 {
		p.Limit = logDefaultPage
	}
	if p.Limit < 1 || p.Limit > logMaxPage {
		return nil, badParams("limit is 1 to %d", logMaxPage)
	}
	if _, err := m.topicStore(); err != nil {
		return nil, err
	}
	if p.ID != topic.GeneralID && !topic.ValidID(p.ID) {
		return nil, noTopic(p.ID)
	}
	lines, err := topic.OpenLog(m.stateDir()).Read(p.ID, p.After, p.Limit)
	if errors.Is(err, topic.ErrNotFound) {
		return nil, noTopic(p.ID)
	}
	if err != nil {
		return nil, topicFailed(err)
	}
	lines, more := fitFrame(lines)
	res := TopicLogResult{ID: p.ID, Lines: lines, Last: p.After, More: more}
	if len(lines) > 0 {
		res.Last = lines[len(lines)-1].N
	}
	return res, nil
}

// fitFrame keeps the leading lines whose encoding fits one frame, and at least one; more says some were left out.
func fitFrame(lines []topic.Line) ([]topic.Line, bool) {
	size := FrameHeadroom
	for i, ln := range lines {
		b, err := json.Marshal(ln)
		if err != nil {
			continue
		}
		size += len(b) + 1
		if size > protocol.MaxFrameBytes && i > 0 {
			return lines[:i], true
		}
	}
	return lines, false
}

// appendLog writes one line; a log that cannot be written is logged and never fails the send or the turn.
func (m *Manager) appendLog(id string, ln topic.Line, session string) {
	if _, err := topic.OpenLog(m.stateDir()).Append(id, ln); err != nil {
		m.log(session, "topic.log", "error", "cannot write the topic log", "", err)
	}
}

// logMessage is the line of one delivered message, in the topic the node stamped, else General.
func (m *Manager) logMessage(rec *Record, msg Message, c protocol.Caller, to string) {
	node := m.nodeName()
	ln := topic.Line{Kind: "message", Time: time.Now().UTC(), ID: msg.ID, Text: msg.Text, To: to, ToSession: node + "/" + rec.Name()}
	if to != ChiefAlias {
		ln.To = ln.ToSession
	}
	switch {
	case c.Carrier == protocol.CarrierTailnet:
		ln.From = tailnetSender(c)
		ln.FromSession = ln.From
	case c.Role == protocol.RoleChief || c.Role == protocol.RoleWorker:
		ln.FromSession = node + "/" + c.Session
		ln.From = ln.FromSession
	default:
		ln.From = "operator"
	}
	m.appendLog(msg.Topic, ln, rec.Name())
}

// afterDeliver runs once a send has been taken: the message goes in its topic's log, a worker with no topic
// joins the topic an operator or chief message carries, and a chief notes the input for its turn.
func (m *Manager) afterDeliver(rec *Record, msg Message, c protocol.Caller, to string) {
	m.logQueued(rec, msg, c, to)
	m.afterTaken(rec, msg, c)
}

// logQueued logs a message once it is queued, before the harness gets it, so a lead's reply never comes before it in the log.
func (m *Manager) logQueued(rec *Record, msg Message, c protocol.Caller, to string) {
	if _, on := m.topics(); on {
		m.logMessage(rec, msg, c, to)
	}
}

// afterTaken is afterDeliver without the log row, for a message logQueued logged.
func (m *Manager) afterTaken(rec *Record, msg Message, c protocol.Caller) {
	s, on := m.topics()
	if !on {
		return
	}
	if c.Role != protocol.RoleWorker { // a worker's message never binds its target into the sender's topic
		m.joinTopic(rec, msg.Topic)
	}
	if isChiefRecord(rec) && msg.Topic != "" && c.Human && c.Carrier != protocol.CarrierTailnet {
		if _, err := s.Update(msg.Topic, func(t *topic.Record) { t.WaitingOnOwner = false }); err != nil {
			m.log(rec.Name(), "topic.wait", "error", "cannot clear owner wait for topic "+msg.Topic, "", err)
		}
	}
}

// joinTopic binds a worker with no topic to the topic a message to it carries.
func (m *Manager) joinTopic(rec *Record, id string) {
	if id == "" || isChiefRecord(rec) || rec.Meta().Topic != "" || m.workerLeads(rec, id) {
		return
	}
	if err := m.bind(rec, id); err != nil {
		m.log(rec.Name(), "topic.bind", "error", "cannot bind "+rec.Name()+" to "+id, "", err)
	}
}

// chiefTurn is what the node knows of one chief's turn in progress.
type chiefTurn struct {
	mu      sync.Mutex
	turn    topic.Turn
	noted   bool
	cursor  int64  // byte offset of the journal already handled
	known   bool   // cursor is set
	replied int    // the last turn of a lead whose reply was logged
	post    string // a post's text on its way to its lead, which is not the owner's input
}

var chiefTurns sync.Map // record folder -> *chiefTurn

func chiefTurnOf(rec *Record) *chiefTurn {
	v, _ := chiefTurns.LoadOrStore(rec.Dir(), &chiefTurn{})
	return v.(*chiefTurn)
}

// noteChiefInput is Turn.Note for a message about to be written to a chief's harness. Running before
// stdin.Write ensures fast output cannot advance out.jsonl past the initial cursor and a turn that
// settles inside Deliver cannot run logTurn before noted is set.
func noteChiefInput(rec *Record, id string) {
	ct := chiefTurnOf(rec)
	ct.mu.Lock()
	defer ct.mu.Unlock()
	if !ct.known {
		if fi, err := os.Stat(filepath.Join(rec.Dir(), outFile)); err == nil {
			ct.cursor, ct.known = fi.Size(), true
		}
	}
	ct.turn.Note(id)
	ct.noted = true
}

// logState is the hook of a state event: a chief's turn end, a bound worker's start, resume and stop. The
// record's lock is held, so it reads files and never the record's status.
func (m *Manager) logState(r *Record, prev, next Status) {
	if next.State.Ended() && !prev.State.Ended() {
		m.retainOwnerWait(r)
	}
	switch {
	case prev.State == Busy && (next.State == Idle || next.State == NeedsYou) && isChiefRecord(r):
		if r.Meta().LeadOf == "" {
			m.logTurn(r, next.Turns)
		}
	case r.Meta().Topic == "":
	case next.Reason == "resume" && next.State == Starting:
		m.logEvent(r, "resume", "resume")
	case prev.State == Starting && prev.Reason == "start" && next.State != Starting:
		m.logEvent(r, "start", "start")
	case next.State.Ended() && !prev.State.Ended() && next.Reason == "stopped":
		m.logEvent(r, "stop", next.Reason)
	}
}

// logEvent is one line for a session bound to a topic.
func (m *Manager) logEvent(r *Record, event, reason string) {
	m.appendLog(r.Meta().Topic, topic.Line{Kind: "event", Time: time.Now().UTC(), Session: m.nodeName() + "/" + r.Name(), Event: event, Reason: reason}, r.Name())
}

// logTurn writes one line for each tool call the chief made in the turn that is ending, into the topic every
// input of the turn shares, else General. It runs before the session settles, so a wait that returns finds
// the lines on disk. A root chief's turn no send reached (typed in the terminal) logs nothing yet; its calls are
// logged with the next turn that a send reached. A lead logs every turn, its calls in its own topic when no send
// reached it, then its reply.
func (m *Manager) logTurn(r *Record, turn int) {
	ct := chiefTurnOf(r)
	ct.mu.Lock()
	defer ct.mu.Unlock()
	lead, owner := r.Meta().LeadOf, false
	if lead != "" {
		defer func() { m.logLeadReply(r, ct, turn, owner) }()
	}
	if !ct.known || (!ct.noted && lead == "") {
		return
	}
	a, err := adapterOf(r)
	if err != nil {
		m.log(r.Name(), "topic.log", "error", "cannot read the journal of "+r.Name()+" to log its calls", "", err)
		return
	}
	path := filepath.Join(r.Dir(), outFile)
	if fi, err := os.Stat(path); err == nil && fi.Size() < ct.cursor {
		ct.cursor = fi.Size()
		ct.turn.Reset()
		ct.noted = false
		return
	}
	var lines []offLine
	var raw [][]byte
	end, err := eachLine(path, ct.cursor, func(off int64, line []byte) error {
		cp := bytes.Clone(line)
		lines = append(lines, offLine{off: off, text: cp})
		raw = append(raw, cp)
		return nil
	})
	if err != nil {
		m.log(r.Name(), "topic.log", "error", "cannot read the journal of "+r.Name()+" to log its calls", "", err)
		return
	}
	entries := entriesOf(a, lines, m.nodeName(), r.Dir())
	id := ct.turn.Topic()
	if lead != "" {
		owner = ownerInput(entries, &ct.post)
		if id == "" {
			id = lead
		}
	}
	session := m.nodeName() + "/" + r.Name()
	for _, e := range entries {
		if e.Kind != "tool" || e.Parent != "" {
			continue
		}
		ln := topic.Line{Kind: "tool", Time: time.Now().UTC(), Session: session, Tool: e.Tool, Input: firstLine(e.Text, logInputRunes)}
		if cr, ok := a.(adapter.CallReader); ok && e.ID != "" {
			from := raw
			for i, l := range lines {
				if l.off >= e.off {
					from = raw[i:]
					break
				}
			}
			if d, found := cr.Call(from, e.ID); found {
				ln.Input = firstLine(d.Input, logInputRunes)
				ln.Result, ln.Truncated = capBytes(d.Output, logResultBytes)
				ln.Failed = d.Failed
			}
		}
		m.appendLog(id, ln, r.Name())
	}
	ct.cursor = end
	ct.turn.Reset()
	ct.noted = false
}

// markLeadCursor starts a resting lead's journal cursor, so its next turn reads only its own lines. The record's
// lock is held, so it reads the file, never the record.
func markLeadCursor(r *Record) {
	ct := chiefTurnOf(r)
	ct.mu.Lock()
	defer ct.mu.Unlock()
	if ct.known {
		return
	}
	if fi, err := os.Stat(filepath.Join(r.Dir(), outFile)); err == nil {
		ct.cursor, ct.known = fi.Size(), true
	}
}

// ownerInput is true when the turn took a local operator message, a send or an answer: a user entry whose wrapper
// the node wrote for the operator; no other sender gets it. The post on its way to a new lead is the post's, not the owner's input.
func ownerInput(entries []TranscriptEntry, post *string) bool {
	owner := false
	for _, e := range entries {
		if e.Kind != "user" || e.Role != protocol.RoleOperator {
			continue
		}
		if *post != "" && strings.TrimSpace(e.Text) == strings.TrimSpace(*post) {
			*post = ""
			continue
		}
		owner = true
	}
	return owner
}

// notePost marks the post text about to reach a lead, so its turn is not taken for the owner's.
func notePost(rec *Record, text string) {
	ct := chiefTurnOf(rec)
	ct.mu.Lock()
	ct.post = text
	ct.mu.Unlock()
}

// logLeadReply logs a lead's reply to the owner after the turn's tool rows, and bumps the topic when an owner
// message reached the turn. A root chief's turn logs no reply, and a turn is logged once. The caller holds ct.mu.
func (m *Manager) logLeadReply(r *Record, ct *chiefTurn, turn int, owner bool) {
	meta := r.Meta()
	reply, _ := r.lastReplyHeld()
	if meta.LeadOf == "" || reply == "" || turn <= ct.replied {
		return
	}
	ct.replied = turn
	m.appendLog(meta.LeadOf, topic.Line{Kind: "message", Time: time.Now().UTC(), ID: fmt.Sprintf("reply/%s/%d", meta.GUID, turn),
		From: m.nodeName() + "/" + r.Name(), FromSession: r.Name(), To: "operator", ToSession: "operator", Text: cutText(reply, MaxReplyBytes)}, r.Name())
	if owner {
		m.bumpTopic(meta.LeadOf, r.Name())
	}
}

// bumpTopic moves an open topic of this node to the top of the posts.
func (m *Manager) bumpTopic(id, session string) {
	s, on := m.topics()
	if !on {
		return
	}
	if _, err := s.Update(id, func(t *topic.Record) {
		if t.Status == topic.StatusOpen {
			t.BumpedAt = time.Now().UTC()
		}
	}); err != nil && !errors.Is(err, topic.ErrNotFound) {
		m.log(session, "topic.bump", "error", "cannot bump topic "+id, "", err)
	}
}

// capBytes cuts s to at most max bytes on a rune boundary.
func capBytes(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.ToValidUTF8(s[:cut], ""), true
}

// TopicRecordParams are the params of topic.record: a message this node's caller sent to a worker on
// another node, which only that node saw.
type TopicRecordParams struct {
	Reply     *TopicReplyRecord `json:"reply,omitempty"`
	To        string            `json:"to"` // "<node>/<name>", the worker as the caller addressed it
	MessageID string            `json:"id,omitempty"`
	Text      string            `json:"text"`
}

// TopicRecordResult says whether a topic listed the worker and took the line.
type TopicRecordResult struct {
	Logged bool   `json:"logged"`
	Topic  string `json:"topic,omitempty"`
}

// topicRecord logs a local caller's send to a worker on another node in the open topic that lists the worker,
// as a send to a local worker is. No such topic: nothing is logged and the answer says so.
func (m *Manager) topicRecord(_ context.Context, req serve.Request) (any, error) {
	var p TopicRecordParams
	if err := json.Unmarshal(req.Params, &p); err != nil || !utf8.Valid(req.Params) {
		return nil, badParams("invalid topic.record params")
	}
	if p.Reply != nil {
		if p.To != "" || p.MessageID != "" || p.Text != "" {
			return nil, badParams("reply and send fields are mutually exclusive")
		}
		return m.recordReply(req.Caller, *p.Reply, "")
	}
	if p.To == "" || strings.TrimSpace(p.Text) == "" {
		return nil, badParams(`topic.record params are {"to", "id", "text"}`)
	}
	c := req.Caller
	if !localOperatorOrChief(c) {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "only the operator or a chief on this node may record a send", Hint: "ask your operator: op ask \"…\""}
	}
	s, err := m.topicStore()
	if err != nil {
		return nil, err
	}
	recs, err := s.List()
	if err != nil {
		return nil, topicFailed(err)
	}
	own := m.leadTopicOf(c) // a lead records in its own topic only
	var id string           // List is oldest first, so the last match is the newest
	for _, t := range recs {
		if t.Status != topic.StatusOpen || (own != "" && t.ID != own) {
			continue
		}
		for _, part := range t.Participants {
			if part.Session == p.To {
				id = t.ID
			}
		}
	}
	if id == "" {
		return TopicRecordResult{}, nil
	}
	ln := topic.Line{Kind: "message", Time: time.Now().UTC(), ID: p.MessageID, Text: p.Text, To: p.To, ToSession: p.To, From: "operator"}
	if c.Role == protocol.RoleChief {
		ln.FromSession = m.nodeName() + "/" + c.Session
		ln.From = ln.FromSession
	}
	m.appendLog(id, ln, "")
	m.touchTopic(s, id, nil)
	return TopicRecordResult{Logged: true, Topic: id}, nil
}

// TopicReplyRecord identifies one ordinary completed worker turn. Topic names the topic the sending node
// bound the worker to; empty on older peers and on the local path.
type TopicReplyRecord struct {
	Session string         `json:"session"`
	GUID    string         `json:"guid"`
	Turn    int            `json:"turn"`
	Time    time.Time      `json:"time"`
	Text    string         `json:"text"`
	Topic   string         `json:"topic,omitempty"`
	Entries *topic.Entries `json:"entries,omitempty"`
}

type topicReplyRecorder interface {
	RecordTopicReply(context.Context, string, TopicRecordParams) (TopicRecordResult, error)
}

type pendingTopicReply struct {
	Node  string           `json:"node"`
	Reply TopicReplyRecord `json:"reply"`
}

type pendingList[T any] struct {
	Pending []T `json:"pending"`
}

// pendingQueue persists per-session items waiting to reach a coordinator node and drains them on retry.
type pendingQueue[T any] struct {
	mu       sync.Mutex
	file     string
	useTrash bool
	same     func(a, b T) bool
}

func (q *pendingQueue[T]) append(dir string, item T) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	path := filepath.Join(dir, q.file)
	var list pendingList[T]
	if err := readJSON(path, &list); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	list.Pending = append(list.Pending, item)
	return writeJSON(path, list)
}

func (q *pendingQueue[T]) drain(m *Manager, op string, send func(r *Record, item T) (drop bool, err error)) {
	m.mu.Lock()
	records := append([]*Record(nil), m.records...)
	m.mu.Unlock()
	for _, r := range records {
		dir := r.Dir()
		if q.useTrash {
			if trash := r.Trash(); trash != "" {
				dir = trash
			}
		}
		path := filepath.Join(dir, q.file)
		q.mu.Lock()
		var list pendingList[T]
		err := readJSON(path, &list)
		q.mu.Unlock()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			m.log(r.Name(), op, "error", "cannot read "+q.file, "", err)
			continue
		}
		for _, item := range list.Pending {
			drop, err := send(r, item)
			if !drop {
				m.log(r.Name(), op, "error", "queued item was not delivered", "", err)
				continue
			}
			q.mu.Lock()
			var cur pendingList[T]
			err = readJSON(path, &cur)
			if err == nil {
				kept := cur.Pending[:0]
				for _, p := range cur.Pending {
					if !q.same(p, item) {
						kept = append(kept, p)
					}
				}
				cur.Pending = kept
				err = writeJSON(path, cur)
			}
			q.mu.Unlock()
			if err != nil {
				m.log(r.Name(), op, "error", "cannot update "+q.file, "", err)
			}
		}
	}
}

var replyPending = pendingQueue[pendingTopicReply]{
	file: "topic-replies.json",
	same: func(a, b pendingTopicReply) bool {
		return a.Node == b.Node && a.Reply.GUID == b.Reply.GUID && a.Reply.Turn == b.Reply.Turn
	},
}

// This lock orders reply identity checks and their durable writes, and pending-file replacements.
// Transport never holds it or a record lock.
var replyTopics sync.Map

// replyLast is the transcript entry count at each session's last logged reply, for sessions started since this
// node started.
var replyLast sync.Map
var topicReplyMu sync.Mutex
var replyGUID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (m *Manager) recordReply(c protocol.Caller, p TopicReplyRecord, bound string) (TopicRecordResult, error) {
	_, offset := p.Time.Zone()
	if !protocol.ValidSessionName(p.Session) || !replyGUID.MatchString(p.GUID) || p.Turn < 1 || p.Time.IsZero() || offset != 0 || p.Text == "" || len(p.Text) > MaxReplyBytes || !utf8.ValidString(p.Text) {
		return TopicRecordResult{}, badParams("invalid topic reply session, guid, turn, time or text")
	}
	node := m.nodeName()
	if c.Remote() {
		if !(c.Privileged() || c.WorkerNode() || c.HostNode()) || c.Node == "" {
			return TopicRecordResult{}, replyForbidden()
		}
		node = c.Node
	} else if !localOperatorOrChief(c) {
		return TopicRecordResult{}, replyForbidden()
	}
	if p.Topic != "" && !topic.ValidID(p.Topic) {
		return TopicRecordResult{}, badParams("invalid topic id")
	}
	worker, id := node+"/"+p.Session, fmt.Sprintf("reply/%s/%d", p.GUID, p.Turn)
	s, err := m.topicStore()
	if err != nil {
		return TopicRecordResult{}, err
	}
	topicReplyMu.Lock()
	defer topicReplyMu.Unlock()
	recs, err := s.List()
	if err != nil {
		return TopicRecordResult{}, topicFailed(err)
	}
	var open, closed string
	for _, t := range recs {
		listed := false
		for _, part := range t.Participants {
			listed = listed || part.Session == worker
		}
		for after := 0; ; {
			lines, err := topic.OpenLog(m.stateDir()).Read(t.ID, after, logMaxPage)
			if err != nil {
				return TopicRecordResult{}, topicFailed(err)
			}
			for _, ln := range lines {
				if ln.FromSession == worker && ln.ID == id {
					if ln.Text != p.Text {
						return TopicRecordResult{}, badParams("conflicting reply for %s %s", worker, id)
					}
					return TopicRecordResult{Logged: true, Topic: t.ID}, nil
				}
			}
			if len(lines) < logMaxPage {
				break
			}
			after = lines[len(lines)-1].N
		}
		if !listed {
			continue
		}
		if t.Status == topic.StatusOpen {
			open = t.ID
		} else {
			closed = t.ID
		}
	}
	target := open
	if target == "" {
		target = closed
	}
	if bound != "" {
		for _, t := range recs {
			if t.ID == bound {
				for _, part := range t.Participants {
					if part.Session == worker {
						target = bound
					}
				}
			}
		}
	}
	if p.Topic != "" {
		for _, t := range recs {
			if t.ID == p.Topic {
				target = p.Topic
			}
		}
	}
	if target == "" {
		return TopicRecordResult{}, replyForbidden()
	}
	ln := topic.Line{Kind: "message", ID: id, Time: p.Time, From: worker, FromSession: worker, To: "operator", ToSession: "operator", Text: p.Text}
	if e := p.Entries; e != nil && 1 <= e.First && e.First <= e.Last {
		ln.Entries = e
	}
	if _, err := topic.OpenLog(m.stateDir()).Append(target, ln); err != nil {
		return TopicRecordResult{}, topicFailed(err)
	}
	m.touchTopic(s, target, nil)
	return TopicRecordResult{Logged: true, Topic: target}, nil
}

func replyForbidden() error {
	return &protocol.Error{Code: protocol.CodeForbidden, Message: "reply worker is not a listed participant for this caller"}
}

func (m *Manager) logReply(r *Record, turn int) {
	if isChiefRecord(r) {
		return
	}
	meta := r.Meta()
	bound := meta.Topic
	if saved, ok := replyTopics.LoadAndDelete(r.Dir()); ok {
		bound = saved.(string)
	}
	if bound == "" && meta.TopicReplyNode == "" {
		return
	}
	a, err := adapterOf(r)
	var text string
	if err == nil {
		text, err = lastReply(r, a)
	}
	if err != nil {
		m.log(r.Name(), "topic.reply", "error", "cannot read completed reply", "", err)
		return
	}
	if text == "" {
		return
	}
	p := TopicReplyRecord{Session: r.Name(), GUID: meta.GUID, Turn: turn, Time: time.Now().UTC(), Text: cutText(text, MaxReplyBytes), Entries: m.turnEntries(r)}
	if meta.TopicReplyNode == "" {
		_, err = m.recordReply(protocol.Caller{Role: protocol.RoleChief, Internal: true}, p, bound)
	} else {
		p.Topic = bound
		err = replyPending.append(r.Dir(), pendingTopicReply{Node: meta.TopicReplyNode, Reply: p})
	}
	if err != nil {
		m.log(r.Name(), "topic.reply", "error", "cannot persist completed reply", "", err)
	}
}

// turnEntries is the range of r's transcript since its last logged reply, or nil when this node does not
// know where that reply ended.
func (m *Manager) turnEntries(r *Record) *topic.Entries {
	x := &r.transcript
	x.mu.Lock()
	err := x.catchUp(r, m.nodeName())
	last := 0
	if x.b != nil {
		last = len(x.b.all)
	}
	x.mu.Unlock()
	if err != nil || last == 0 {
		return nil
	}
	prev, ok := replyLast.Swap(r.Dir(), last)
	if !ok {
		return nil
	}
	first := prev.(int) + 1
	if first > last {
		first = 1
	}
	return &topic.Entries{First: first, Last: last}
}

func (m *Manager) retryReplies(ctx context.Context) {
	m.notices.mu.Lock()
	recorder, ok := m.notices.peers.(topicReplyRecorder)
	m.notices.mu.Unlock()
	if !ok {
		return
	}
	replyPending.drain(m, "topic.reply", func(r *Record, item pendingTopicReply) (bool, error) {
		result, err := recorder.RecordTopicReply(ctx, item.Node, TopicRecordParams{Reply: &item.Reply})
		if err != nil && permanentRefusal(err) {
			m.log(r.Name(), "topic.reply", "error", "pending reply refused by "+item.Node+"; dropped", "", err)
			return true, nil
		}
		return err == nil && result.Logged, err
	})
}

// permanentRefusal reports an answer the receiver will give again on every retry.
func permanentRefusal(err error) bool {
	var pe *protocol.Error
	return errors.As(err, &pe) && (pe.Code == protocol.CodeForbidden || pe.Code == protocol.CodeBadParams)
}

// followReplies asks the scheduler for a replies run each time a reply is queued, until the manager closes.
func (m *Manager) followReplies() {
	w := m.feed.follow()
	stop := m.stopSignal()
	go func() {
		defer w.close()
		for {
			select {
			case <-stop:
				return
			case <-w.wake():
				w.take()
				m.wakeJob("replies")
			}
		}
	}()
}
