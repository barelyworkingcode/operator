package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/protocol"
)

type (
	State       = protocol.State
	Meta        = protocol.Meta
	Status      = protocol.Status
	Event       = protocol.Event
	CacheState  = protocol.CacheState
	StallLimits = protocol.StallLimits
	ContextFill = protocol.ContextFill
)

// State machine of Status.State. Every write goes through updateLocked, under Record.mu, with the event;
// Since resets when the state changes. The writers sit in many files; this is the whole table
// (reason in brackets, file where the write is).
//
//	none -> starting [start]                      record.go (create)
//	starting -> idle (headless) / running (terminal) [ready]   service.go
//	any -> busy [message] deliver.go; [turn_start] turn.go
//	idle -> busy [command] slash.go
//	idle, needs-you -> busy [cold_restart] cold.go
//	busy -> stalled [tool_running, no_output] stall.go; stalled -> busy [resumed_output] stall.go
//	busy, stalled -> idle or needs-you [turn_end, cancelled] turn.go via settle, only with an empty inbox
//	busy -> idle or needs-you [command_failed] slash.go, cold.go
//	idle, running -> needs-you [ask]; needs-you -> idle or running [answer, dismiss]   questions.go
//	idle, needs-you -> attached [attach] deliver.go (Hold)
//	attached -> idle or needs-you [attach_failed, detach, terminal_exit] deliver.go, attach.go
//	attached -> exited [resume_failed] attach.go; ended -> attached [attach] attach.go
//	ended -> starting [resume] resume.go; starting -> idle [ready], or back to the ended state [resume_failed]
//	any live -> exited or dead [stop reason, tool_exit, tool_died] launch.go (proc.finish), terminal.go
//	live at node start -> dead [node_restart] recover.go
//
// proc.inTurn is true exactly while the state is busy or stalled; each writer sits beside its state write.
const (
	Starting     = protocol.Starting
	Idle         = protocol.Idle
	Busy         = protocol.Busy
	Exited       = protocol.Exited
	Dead         = protocol.Dead
	NeedsYou     = protocol.NeedsYou
	Stalled      = protocol.Stalled
	Attached     = protocol.Attached
	StateRunning = protocol.StateRunning

	EventState    = protocol.EventState
	EventMessage  = protocol.EventMessage
	EventTurn     = protocol.EventTurn
	EventSwitch   = protocol.EventSwitch
	EventViewer   = protocol.EventViewer
	EventNote     = protocol.EventNote
	EventRename   = protocol.EventRename
	EventQuestion = protocol.EventQuestion
	EventAnswer   = protocol.EventAnswer
)

// SessionEnv names the session in the environment of its harness and its terminal.
const SessionEnv = "OP_SESSION"

// TokenEnv carries the launch's token in the environment of its harness and its terminal. The node holds the
// token in memory only and names a caller from it, never from OP_SESSION.
const TokenEnv = "OP_TOKEN"

// RoleEnv carries the session's role, operator or worker, in the same environments. It is a marker; authorization never reads it.
const RoleEnv = "OP_ROLE"

const (
	ModeTerminal = "terminal"
	ModeHeadless = "headless"
)

const (
	reasonAttach       = "attach"
	reasonAttachFailed = "attach_failed"
	reasonDetach       = "detach"
	reasonTerminalExit = "terminal_exit"
	reasonToolExit     = "tool_exit"
	reasonResumeFailed = "resume_failed"
	reasonUpgrade      = "upgrade"
	reasonRestart      = "restart"
	reasonAsk          = "ask"
	reasonDismiss      = "dismiss"
	reasonAnswer       = "answer"
)

const (
	metaFile   = "meta.json"
	stateFile  = "state.json"
	inboxDir   = "inbox"
	sentDir    = "sent"
	outFile    = "out.jsonl"
	timesFile  = "out.times"
	eventsFile = "events.jsonl"
	errLogFile = "err.log"

	dirMode  = 0o700
	fileMode = 0o600
)

var ErrExists = errors.New("the session already exists")

// isTerminalSession is true for a session whose adapter has only a terminal.
func isTerminalSession(rec *Record) bool { return rec.Meta().Adapter == "terminal" }

// hasConversation is true once the tool may hold a conversation to resume: a message reached its
// harness, or its terminal ran.
func hasConversation(s Status) bool { return s.Received > 0 || s.TerminalRan }

// resumable is true when a start should resume the recorded conversation. A conversation a
// command such as /clear began has no message yet, and the tool refuses to resume it.
func (r *Record) resumable() bool {
	return hasConversation(r.Status()) && !r.Meta().ConversationEmpty
}

// Quote is a verbatim passage of message row N in topic Post's log. The node sets From from that row.
type Quote struct {
	Post string `json:"post"`
	N    int    `json:"n"`
	From string `json:"from,omitempty"`
	Text string `json:"text"`
}

// Message is one inbox/ or sent/ file.
type Message struct {
	ID       string          `json:"id"`
	Text     string          `json:"text"`
	From     protocol.Caller `json:"from"`
	Trace    string          `json:"trace,omitempty"`
	QueuedAt time.Time       `json:"queued_at"`
	Images   []ImageRef      `json:"images,omitempty"`
	// Authority is what the node proved about the sender when it admitted the message. Only the node
	// writes it, never a credential; a record without it never becomes a chief directive.
	Authority *authz.MessageAuthority `json:"authority,omitempty"`
	Re        string                  `json:"re,omitempty"`    // the owner's thread; wrapMessage writes it only for the operator
	Topic     string                  `json:"topic,omitempty"` // the topic the node stamped; kept so a resume replays it
	// RawSlash marks a slash line from the send RPC: the harness gets Text as typed, with no wrapper.
	RawSlash bool `json:"raw_slash,omitempty"`
	// NoTurnNote marks deliveries (such as op answer) that must not note chief turn topic input.
	NoTurnNote bool `json:"no_turn_note,omitempty"`
	// Voice marks an operator page send that was dictated; wrapMessage reads it only for that caller, never authz.
	Voice bool `json:"voice,omitempty"`
	// Quote is written by wrapMessage as a background-data block after Text; it adds no authority.
	Quote *Quote `json:"quote,omitempty"`
}

// turnWatchHook reports to the status listener which turn each delivered message joined and what
// each turn answered. Both funcs run under the session's lock and must never block.
type turnWatchHook struct {
	message func(rec *Record, id string, turn int, opensTurn bool)
	forget  func(rec *Record, id string, turn int)
	turnEnd func(rec *Record, turn int, reply string)
}

// Record is one session folder. It is safe for concurrent use.
type Record struct {
	dir       string
	metaMu    sync.Mutex // guards meta.Conversation, the one field that changes
	meta      Meta
	seq       *Sequencer
	feed      atomic.Pointer[changeFeed]    // atomic: Viewers announces under its own lock, never Record.mu
	rateLimit atomic.Pointer[rateLimitHook] // the manager's taker of a harness rate-limit report; nil on a record no manager owns
	coldClear atomic.Pointer[coldClearHook] // the manager's cold clear for a harness that clears by restart; nil on a record no manager owns
	turnWatch atomic.Pointer[turnWatchHook] // the status listener's watch of joined turns and turn ends; nil except on the root chief after its first waited send
	backlog   atomic.Int32                  // messages the harness may still run as later turns: with ReplaysInput those not yet replayed, else those written mid-turn less one per turn end

	answerMu sync.Mutex // one answer or dismissal at a time, from lookup to close

	mu      sync.Mutex
	status  Status
	changed chan struct{}
	nextMsg int
	token   atomic.Pointer[string] // the live launch's token, in memory only; launchOf puts it in the environment
	trash   string                 // set once the folder has moved to the trash; the record then writes nothing
	reply   atomic.Pointer[string] // the reply of the last turn that ended since the node started; nil before one

	transcript transcriptIndex // what the transcript verb has read of out.jsonl
}

// createRecord makes the folder with its six entries; ErrExists when the name is taken.
func createRecord(root string, meta Meta, now time.Time, q *Sequencer) (*Record, error) {
	if err := os.MkdirAll(root, dirMode); err != nil {
		return nil, fmt.Errorf("create %s: %w", root, err)
	}
	dir := filepath.Join(root, meta.Name)
	if err := os.Mkdir(dir, dirMode); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, ErrExists
		}
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	r := &Record{dir: dir, meta: meta, seq: q, changed: make(chan struct{}), nextMsg: 1}
	r.status = Status{State: Starting, Reason: "start", Since: now}
	err := r.writeNew(now)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, err
	}
	return r, nil
}

func (r *Record) writeNew(now time.Time) error {
	for _, d := range []string{inboxDir, sentDir} {
		if err := os.Mkdir(filepath.Join(r.dir, d), dirMode); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Join(r.dir, d), err)
		}
	}
	for _, f := range []string{outFile, eventsFile} {
		if err := os.WriteFile(filepath.Join(r.dir, f), nil, fileMode); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Join(r.dir, f), err)
		}
	}
	if err := writeJSON(filepath.Join(r.dir, metaFile), r.meta); err != nil {
		return err
	}
	ev := Event{Time: now, Kind: EventState, State: Starting, Reason: "start"}
	return r.seq.append(&ev, func(seq int) error {
		r.status.Seq = seq
		if err := writeJSON(filepath.Join(r.dir, stateFile), r.status); err != nil {
			return err
		}
		return r.appendEvent(ev)
	})
}

// openRecord reads a session folder a node did not create in this run.
func openRecord(root, name string, q *Sequencer) (*Record, error) {
	dir := filepath.Join(root, name)
	r := &Record{dir: dir, seq: q, changed: make(chan struct{})}
	if err := readJSON(filepath.Join(dir, metaFile), &r.meta); err != nil {
		return nil, err
	}
	if err := readJSON(filepath.Join(dir, stateFile), &r.status); err != nil {
		return nil, err
	}
	r.meta.Role = NormalizeRole(r.meta.Role)
	r.nextMsg = 1
	for _, d := range []string{inboxDir, sentDir} {
		entries, _ := os.ReadDir(filepath.Join(dir, d))
		for _, e := range entries {
			var n int
			if _, err := fmt.Sscanf(e.Name(), "m-%d.json", &n); err == nil && n >= r.nextMsg {
				r.nextMsg = n + 1
			}
		}
	}
	return r, nil
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode %s: %w", path, err)
	}
	return atomicfile.Write(path, append(b, '\n'), fileMode)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	return nil
}

func (r *Record) Name() string { return r.meta.Name }
func (r *Record) Meta() Meta {
	r.metaMu.Lock()
	defer r.metaMu.Unlock()
	return r.meta
}
func (r *Record) Dir() string { return r.dir }

// updateMeta applies fn to a copy of the record's meta and writes meta.json.
func (r *Record) updateMeta(fn func(*Meta)) error {
	return r.updateMetaIf(func(mt *Meta) bool { fn(mt); return true })
}

// updateMetaIf applies fn to a copy of the record's meta and writes meta.json when fn reports a change.
func (r *Record) updateMetaIf(fn func(*Meta) bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.metaMu.Lock()
	defer r.metaMu.Unlock()
	if r.trash != "" {
		return nil
	}
	next := r.meta
	if !fn(&next) {
		return nil
	}
	if err := writeJSON(filepath.Join(r.dir, metaFile), next); err != nil {
		return err
	}
	r.meta = next
	return nil
}

// setConversation records the id of the tool's conversation; empty forgets it.
func (r *Record) setConversation(id string) error {
	return r.updateMetaIf(func(mt *Meta) bool {
		if id == mt.Conversation {
			return false
		}
		mt.Conversation, mt.ConversationEmpty = id, false
		return true
	})
}

// markConversationUsed records that a message or a terminal reached the conversation.
func (r *Record) markConversationUsed() error {
	return r.updateMetaIf(func(mt *Meta) bool {
		if !mt.ConversationEmpty {
			return false
		}
		mt.ConversationEmpty = false
		return true
	})
}

// followConversation takes the id an init line reports. A different id means a command started a
// new conversation, so resume must continue that one; the one it left is kept.
func (r *Record) followConversation(id string) error {
	return r.updateMetaIf(func(mt *Meta) bool {
		known := mt.Conversation
		if known == "" {
			known = mt.SessionID
		}
		if id == "" || id == known {
			return false
		}
		mt.PreviousConversation, mt.Conversation, mt.ConversationEmpty = known, id, true
		return true
	})
}

func (r *Record) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

// Update applies fn, writes state.json by temp-and-rename, appends ev with the node's next
// number and wakes Changed. An ev with no Kind writes the state only.
func (r *Record) Update(ev Event, fn func(*Status)) error {
	_, err := r.UpdateIf(nil, ev, fn)
	return err
}

// UpdateIf is Update that does nothing, and reports false, unless cond holds for the current status.
// It reports true when state.json was written, even if the event line then failed to append: the
// number is then a gap.
func (r *Record) UpdateIf(cond func(Status) bool, ev Event, fn func(*Status)) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.updateLocked(cond, ev, fn)
}

// updateLocked is UpdateIf for a caller that holds r.mu.
func (r *Record) updateLocked(cond func(Status) bool, ev Event, fn func(*Status)) (bool, error) {
	if r.trash != "" {
		return false, ErrNotRunning
	}
	if cond != nil && !cond(r.status) {
		return false, nil
	}
	now := time.Now().UTC()
	next := r.status
	if fn != nil {
		fn(&next)
	}
	if next.State != r.status.State {
		next.Since = now
	}
	if next.State != Stalled {
		next.ToolCall, next.StallLimitMS = "", 0
	}
	if h := stateHook.Load(); h != nil && (ev.Kind == EventState || ev.Kind == EventTurn) {
		(*h)(r, ev, r.status, next)
	}
	statePath := filepath.Join(r.dir, stateFile)
	if ev.Kind == "" {
		if err := writeJSON(statePath, next); err != nil {
			return false, err
		}
		r.status = next
		r.wake()
		r.announce(changeStatus)
		return true, nil
	}
	if ev.Time.IsZero() {
		ev.Time = now
	}
	applied := false
	err := r.seq.append(&ev, func(seq int) error {
		next.Seq = seq
		if err := writeJSON(statePath, next); err != nil {
			return err
		}
		r.status, applied = next, true
		return r.appendEvent(ev)
	})
	if applied {
		r.wake()
		r.announce(changeStatus)
	}
	return applied, err
}

func (r *Record) appendEvent(ev Event) error {
	b, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("encode an event of %s: %w", r.meta.Name, err)
	}
	return appendLine(filepath.Join(r.dir, eventsFile), b)
}

// appendLine writes one whole line in one call, so a reader never sees a line cut by a later one.
func appendLine(path string, line []byte) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, fileMode)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	_, werr := f.Write(append(append(make([]byte, 0, len(line)+1), line...), '\n'))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("append to %s: %w", path, werr)
	}
	return nil
}

func (r *Record) wake() {
	close(r.changed)
	r.changed = make(chan struct{})
}

// Changed is closed at the next Update or AppendOut. Take a new channel after each wake.
func (r *Record) Changed() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changed
}

// AppendOut adds one harness output line to out.jsonl.
func (r *Record) AppendOut(line []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.trash != "" {
		return ErrNotRunning
	}
	outPath := filepath.Join(r.dir, outFile)
	var off int64
	if st, serr := os.Stat(outPath); serr == nil {
		off = st.Size()
	}
	// The time row goes first so a line is never in the journal without its row; a failed row costs only the time.
	if terr := appendLine(filepath.Join(r.dir, timesFile), []byte(fmt.Sprintf("%d %d", off, time.Now().UnixMilli()))); terr != nil {
		log.Printf("session %s: record the time of an out line: %v", r.meta.Name, terr)
	}
	err := appendLine(outPath, []byte(strings.TrimRight(string(line), "\r\n")))
	r.wake()
	r.announce(changeTranscript)
	return err
}

// ErrLogPath is where the harness's stderr goes.
func (r *Record) ErrLogPath() string { return filepath.Join(r.dir, errLogFile) }

// enqueue writes a message with images. The files are written first and removed again when the inbox
// file cannot be written, so a message that was not queued leaves nothing behind.
func (r *Record) enqueue(text string, imgs []checkedImage, from protocol.Caller, trace string) (Message, error) {
	return r.enqueueAs(text, imgs, from, nil, trace, "", "", nil)
}

// enqueueAs is enqueue with a reply link, the authority the node proved for the sender, the topic the node stamped
// and the quote the node checked.
func (r *Record) enqueueAs(text string, imgs []checkedImage, from protocol.Caller, auth *authz.MessageAuthority, trace, re, topicID string, quote *Quote) (Message, error) {
	return r.enqueueMsg(Message{Text: text, From: from, Authority: auth, Trace: trace, Re: re, Topic: topicID, Quote: quote}, imgs)
}

// enqueueRaw is enqueueAs that also stores whether the text goes to the harness unwrapped, whether it skips chief turn noting, and whether it was spoken.
func (r *Record) enqueueRaw(text string, imgs []checkedImage, from protocol.Caller, auth *authz.MessageAuthority, trace, re, topicID string, raw, noNote, voice bool) (Message, error) {
	return r.enqueueMsg(Message{Text: text, From: from, Authority: auth, Trace: trace, Re: re, Topic: topicID, RawSlash: raw, NoTurnNote: noNote, Voice: voice}, imgs)
}

// enqueueMsg gives m its id and queue time and writes it, with its images, to the inbox.
func (r *Record) enqueueMsg(m Message, imgs []checkedImage) (Message, error) {
	// The lock stays held across the write, so a folder moved to the trash is never written into.
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.trash != "" {
		return Message{}, ErrNotRunning
	}
	id := fmt.Sprintf("m-%06d", r.nextMsg)
	r.nextMsg++
	m.ID, m.QueuedAt = id, time.Now().UTC()
	if len(imgs) > 0 {
		refs, err := r.storeImages(id, imgs)
		if err != nil {
			return Message{}, err
		}
		m.Images = refs
	}
	if err := writeJSON(filepath.Join(r.dir, inboxDir, id+".json"), m); err != nil {
		removeImageFiles(r.dir, m.Images)
		return Message{}, err
	}
	return m, nil
}

// markSent moves a message from inbox/ to sent/: the receipt.
func (r *Record) markSent(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.trash != "" {
		return ErrNotRunning
	}
	from := filepath.Join(r.dir, inboxDir, id+".json")
	to := filepath.Join(r.dir, sentDir, id+".json")
	if err := os.Rename(from, to); err != nil {
		return fmt.Errorf("move %s to sent: %w", id, err)
	}
	return nil
}

// InboxEmpty is true when no message waits in inbox/. A half-written file does not count.
func (r *Record) InboxEmpty() (bool, error) {
	entries, err := os.ReadDir(filepath.Join(r.dir, inboxDir))
	if err != nil {
		return false, fmt.Errorf("read the inbox of %s: %w", r.meta.Name, err)
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			return false, nil
		}
	}
	return true, nil
}

// Trash is the folder the session was moved to by kill; "" before.
func (r *Record) Trash() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.trash
}

// markRemoved records the move. The caller holds r.mu and has renamed the folder to trash.
func (r *Record) markRemoved(trash string) {
	r.trash = trash
	r.announce(changeStatus)
}

// ensureGUID gives a folder from a node older than the guid one; a folder that has one is left alone.
func (r *Record) ensureGUID() error {
	var genErr error
	err := r.updateMetaIf(func(mt *Meta) bool {
		if mt.GUID != "" {
			return false
		}
		mt.GUID, genErr = authz.NewGUID()
		return genErr == nil
	})
	if genErr != nil {
		return genErr
	}
	return err
}

// setReply keeps the reply of the turn that just ended, so a reader of it need not read the journal.
func (r *Record) setReply(s string) { r.reply.Store(&s) }

// lastReplyHeld is the reply setReply kept; ok is false before a turn ended in this node run.
func (r *Record) lastReplyHeld() (string, bool) {
	if p := r.reply.Load(); p != nil {
		return *p, true
	}
	return "", false
}
