package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/term"
)

const (
	DefaultAttachTimeout = 60 * time.Second

	maxTermDim     = 65535
	defaultCols    = 80
	defaultRows    = 24
	readChunk      = 32 << 10
	outputFlushMax = time.Second
)

const (
	controlWaiting  = "waiting"
	controlAttached = "attached"
	controlResize   = "resize"
	controlDetach   = "detach"
)

type AttachParams struct {
	Name      string `json:"name"`
	Cols      int    `json:"cols"`       // 0 to 65535; 0 means 80
	Rows      int    `json:"rows"`       // 0 to 65535; 0 means 24
	Term      string `json:"term"`       // the caller's $TERM; "" means xterm-256color
	TimeoutMS int    `json:"timeout_ms"` // 0 means DefaultAttachTimeout; negative is bad_params
	// Follow joins as a follower: read-only until a take control, and it sizes the pty only after a resize control.
	// The page's Terminal toggle uses it; Cols, Rows and Term still start the switch.
	Follow bool `json:"follow,omitempty"`
	// Trace labels this viewer's events, as FollowParams.Trace does.
	Trace string `json:"trace,omitempty"`
}

type AttachControl struct {
	Kind      string `json:"kind"`                 // node: waiting, attached; caller: resize, detach
	State     State  `json:"state,omitempty"`      // waiting
	Reason    string `json:"reason,omitempty"`     // waiting
	TimeoutMS int    `json:"timeout_ms,omitempty"` // waiting
	SessionID string `json:"session_id,omitempty"` // attached
	Cols      int    `json:"cols,omitempty"`       // attached, resize
	Rows      int    `json:"rows,omitempty"`       // attached, resize
}

type AttachResult struct {
	Name    string   `json:"name"`
	State   State    `json:"state"`    // idle, or busy when held messages were delivered
	Reason  string   `json:"reason"`   // detach or terminal_exit; for a terminal session, detach or tool_exit
	HeldIDs []string `json:"held_ids"` // delivered after the switch back, oldest first; [] when none

	ExitCode *int `json:"exit_code,omitempty"` // a terminal session whose tool exited
	Terminal bool `json:"terminal,omitempty"`  // the session is a terminal session
}

// attach waits until the session is idle with an empty inbox, moves it to the tool's terminal,
// streams that terminal, and moves it back when the last viewer detaches or the tool exits. An
// attach to an attached session joins its terminal at once. The wait holds no lock and writes nothing.
func (m *Manager) attach(ctx context.Context, req serve.Request, b *serve.Bytes) (any, error) {
	var p AttachParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`attach params are {"name", "cols", "rows", "term", "timeout_ms"}`)
	}
	if p.Cols < 0 || p.Cols > maxTermDim || p.Rows < 0 || p.Rows > maxTermDim || p.TimeoutMS < 0 {
		return nil, badParams("cols and rows are 0 to %d, and timeout_ms is not negative", maxTermDim)
	}
	size := term.Size{Cols: defaultCols, Rows: defaultRows}
	if p.Cols > 0 {
		size.Cols = uint16(p.Cols)
	}
	if p.Rows > 0 {
		size.Rows = uint16(p.Rows)
	}
	timeout := DefaultAttachTimeout
	if p.TimeoutMS > 0 {
		timeout = time.Duration(p.TimeoutMS) * time.Millisecond
	}

	if validTrace(p.Trace) {
		req.Trace = p.Trace
	}
	rec, err := m.attachable(p.Name)
	if err != nil {
		return nil, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	waiting := false
	joinTerm := func(tp Terminal, nudge bool) (*Viewer, bool) {
		if p.Follow {
			return tp.Viewers().JoinFollower(req.Trace)
		}
		return tp.Viewers().Join(size, req.Trace, nudge)
	}
	joinNamed := func() (Terminal, *Viewer) {
		return m.joinWith(p.Name, func(tp Terminal, e *entry) (*Viewer, bool) {
			// A terminal session replays its ring; only a headless harness's terminal needs the tool to redraw.
			return joinTerm(tp, !isTerminalSession(e.rec))
		})
	}
	for {
		changed := rec.Changed()
		st := rec.Status()
		switch {
		case isTerminalSession(rec):
			if st.State == StateRunning || st.State == NeedsYou {
				if tp, v := joinNamed(); v != nil {
					return m.serveViewer(ctx, req, b, rec, tp, v)
				}
			}
		default:
			switch st.State {
			case Idle, NeedsYou:
				tp, switched, err := m.toTerminal(ctx, p.Name, TerminalSpec{Term: p.Term, Size: size}, req.Trace)
				if err != nil {
					return nil, err
				}
				if switched {
					if v, ok := joinTerm(tp, false); ok {
						return m.serveViewer(ctx, req, b, rec, tp, v)
					}
					continue
				}
			case Attached:
				if tp, v := joinNamed(); v != nil {
					return m.serveViewer(ctx, req, b, rec, tp, v)
				}
			}
		}
		if !waiting {
			waiting = true
			if err := b.Control(AttachControl{Kind: controlWaiting, State: st.State, Reason: st.Reason, TimeoutMS: int(timeout / time.Millisecond)}); err != nil {
				return nil, err
			}
		}
		select {
		case <-changed:
		case f, open := <-b.Recv():
			if !open {
				return nil, nil // the caller left; nothing changed
			}
			var c AttachControl
			if f.Type == protocol.TypeControl && json.Unmarshal(f.Control, &c) == nil && c.Kind == controlDetach {
				return nil, nil // a viewer that stops waiting does not switch the session when it goes idle
			}
		case <-timer.C:
			return nil, &protocol.Error{
				Code:    protocol.CodeTimedOut,
				Message: fmt.Sprintf("session local/%s is %s (%s) after %s, so it was not attached", p.Name, st.State, st.Reason, timeout),
				Hint:    fmt.Sprintf("run: op wait local/%s, then op attach local/%s again", p.Name, p.Name),
			}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if _, err := m.attachable(p.Name); err != nil {
			return nil, err
		}
	}
}

// attachable refuses in the order: unknown, ended, no running harness.
func (m *Manager) attachable(name string) (*Record, error) {
	rec, run, err := m.Lookup(name)
	if err != nil {
		return nil, err
	}
	st := rec.Status()
	switch {
	case st.State.Ended():
		return nil, endedDuringAttach(rec, ", so it was not attached")
	case run == nil:
		return nil, &protocol.Error{
			Code: protocol.CodeFailed, Message: fmt.Sprintf("session local/%s has no running harness", name), Hint: "run: op ps",
		}
	}
	return rec, nil
}

// startNewHint is what an ended terminal session offers in place of a resume.
const startNewHint = "start a new one: op start <host> <tool> --dir <dir>"

func endedDuringAttach(rec *Record, outcome string) *protocol.Error {
	st := rec.Status()
	code := protocol.CodeSessionExited
	if st.State == Dead {
		code = protocol.CodeSessionDead
	}
	hint := "run: op resume local/" + rec.Name()
	if isTerminalSession(rec) {
		hint = startNewHint
	}
	return &protocol.Error{
		Code:    code,
		Message: fmt.Sprintf("session local/%s is %s (%s)%s", rec.Name(), st.State, st.Reason, outcome),
		Hint:    hint,
	}
}

// toTerminal moves an idle session from its headless harness to the terminal, under the Manager
// lock as resume does. It reports false, and changes nothing, when the session is not idle
// with an empty inbox any more.
func (m *Manager) toTerminal(ctx context.Context, name string, spec TerminalSpec, trace string) (Terminal, bool, error) {
	ctx = context.WithoutCancel(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closing {
		return nil, false, &protocol.Error{Code: protocol.CodeFailed, Message: "the node is shutting down", Hint: "run the command again"}
	}
	e, err := m.entry(name)
	if err != nil {
		return nil, false, err
	}
	if e.run == nil {
		return nil, false, nil
	}
	a, err := adapterOf(e.rec)
	if err != nil {
		return nil, false, err
	}
	held, err := e.run.Hold(trace)
	if err != nil {
		return nil, false, failed(err)
	}
	if !held {
		return nil, false, nil
	}
	// The harness stops before the terminal starts, and writes no ended state: the session is attached.
	if err := e.run.Release(ctx); err != nil {
		return nil, false, failed(err)
	}
	e.termCursor, e.termConv = terminalLogCursor(e.rec, a), logConversation(e.rec.Meta())
	tp, err := m.runner.StartTerminal(ctx, e.rec, a, spec, append(slices.Clone(e.secrets), e.configSecrets...))
	if err != nil {
		m.log(name, "session.attach", "error", "session "+name+" terminal did not start", trace, err)
		if herr := m.restartHeadless(ctx, e, a, false, false); herr != nil {
			return nil, false, herr
		}
		_, _ = e.rec.settle(func(s Status) bool { return s.State == Attached }, reasonAttachFailed, trace, 0, nil)
		rested(e.run)
		return nil, false, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: fmt.Sprintf("cannot start the terminal of local/%s: %v", name, err),
			Hint:    "the session is headless again",
		}
	}
	e.run = tp
	if err := e.rec.Update(Event{Kind: EventSwitch, Mode: ModeTerminal, Reason: reasonAttach, Trace: trace}, func(s *Status) { s.TerminalRan = true }); err != nil {
		m.log(name, "session.attach", "error", "cannot record the switch of "+name, trace, err)
	}
	if err := e.rec.markConversationUsed(); err != nil {
		m.log(name, "session.attach", "error", "cannot record the conversation of "+name, trace, err)
	}
	go m.exitWatch(e.rec, tp, trace)
	return tp, true, nil
}

// terminalLogCursor is the last step the tool's own log holds before its terminal starts: those steps came
// through the headless harness and are in out.jsonl already. -1 when there is no log yet.
func terminalLogCursor(rec *Record, a adapter.Adapter) int {
	tl, ok := a.(adapter.TerminalLogger)
	if !ok {
		return -1
	}
	b, err := os.ReadFile(tl.TerminalLog(os.Environ(), logConversation(rec.Meta())))
	if err != nil {
		return -1
	}
	_, last := tl.TerminalLines(b, -1)
	return last
}

// logConversation is the id the tool's own log is kept under: a tool the node names the conversation of
// (claude) keeps no conversation in meta until it changes, and runs under the session id.
func logConversation(mt Meta) string {
	if mt.Conversation != "" {
		return mt.Conversation
	}
	return mt.SessionID
}

// copyTerminalLog appends to out.jsonl the turns the tool's own log gained after step after. The
// terminal has stopped, so the log is complete.
func copyTerminalLog(rec *Record, a adapter.Adapter, after int) error {
	tl, ok := a.(adapter.TerminalLogger)
	if !ok {
		return nil
	}
	path := tl.TerminalLog(os.Environ(), logConversation(rec.Meta()))
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	lines, _ := tl.TerminalLines(b, after)
	for _, l := range lines {
		if err := rec.AppendOut(l); err != nil {
			return err
		}
	}
	return nil
}

// restartHeadless starts the harness again on the conversation. When it cannot, the session is
// exited (resume_failed) and the held messages stay in the inbox. The caller holds m.mu. With
// unlocked, m.mu is released while the start watches for the tool's refusal, and the entry is
// checked again after; the session stays attached meanwhile, so a send queues in the inbox.
func (m *Manager) restartHeadless(ctx context.Context, e *entry, a adapter.Adapter, untouched, unlocked bool) error {
	rec := e.rec
	secrets := append(slices.Clone(e.secrets), e.configSecrets...)
	run, before, watch, err := m.beginAfterTerminal(ctx, rec, a, secrets, untouched)
	if err == nil && watch {
		if unlocked {
			m.mu.Unlock()
		}
		run, err = m.finishAfterTerminal(ctx, rec, a, secrets, run, before)
		if unlocked {
			m.mu.Lock()
			if err == nil && (m.closing || e.killing || m.entries[rec.Name()] != e) {
				_ = run.Stop(ctx, "stopped")
				return endedDuringAttach(rec, ": the attach ended")
			}
		}
	}
	if err != nil {
		m.log(rec.Name(), "session.attach", "error", "session "+rec.Name()+" did not start headless again", "", err)
		_, _ = rec.UpdateIf(func(s Status) bool { return s.State == Attached },
			Event{Kind: EventState, State: Exited, Reason: reasonResumeFailed},
			func(s *Status) { s.State, s.Reason = Exited, reasonResumeFailed })
		return &protocol.Error{
			Code:    protocol.CodeSessionExited,
			Message: fmt.Sprintf("session local/%s is exited (%s): cannot start %s: %v", rec.Name(), reasonResumeFailed, rec.Meta().Path, err),
			Hint:    "run: op resume local/" + rec.Name(),
		}
	}
	e.run = run
	return nil
}

// noConversationWait bounds how long a start after an untouched terminal watches for the tool's refusal.
const noConversationWait = 5 * time.Second

// beginAfterTerminal starts the headless harness after a terminal. A terminal where no viewer
// submitted a line leaves no conversation, and the node cannot know the tool holds none, so a resume the
// tool refuses with "No conversation found" is started again with the new-session flag. Only a
// session that received no message and had no line submitted can be in that case; any other pays no wait.
// A tool whose conversation file the node can read has its start flag chosen at launch instead, and pays no wait.
// watch reports that finishAfterTerminal must run; before is the error log size to read from.
func (m *Manager) beginAfterTerminal(ctx context.Context, rec *Record, a adapter.Adapter, secrets []Secret, untouched bool) (run Running, before int64, watch bool, err error) {
	st := rec.Status()
	resume := rec.resumable()
	_, keeper := a.(adapter.ConversationKeeper)
	if !resume || !untouched || st.Received > 0 || a.Caps().ReportsConversation || keeper {
		run, err = m.runner.Start(ctx, rec, a, resume, secrets)
		return run, 0, false, err
	}
	before = fileSize(rec.ErrLogPath())
	run, err = m.runner.Start(ctx, rec, a, true, secrets)
	return run, before, err == nil, err
}

// finishAfterTerminal waits up to noConversationWait for the resume to end, and starts again
// with the new-session flag when the tool refused it.
func (m *Manager) finishAfterTerminal(ctx context.Context, rec *Record, a adapter.Adapter, secrets []Secret, run Running, before int64) (Running, error) {
	select {
	case <-run.Done():
	case <-time.After(noConversationWait):
		return run, nil
	}
	if !refusedNoConversation(rec.ErrLogPath(), before) {
		return run, nil
	}
	_, _ = rec.UpdateIf(func(s Status) bool { return s.State.Ended() }, Event{Kind: EventState, State: Attached, Reason: reasonAttach}, func(s *Status) {
		s.State, s.Reason, s.ExitCode = Attached, reasonAttach, nil
	})
	return m.runner.Start(ctx, rec, a, false, secrets)
}

func fileSize(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return fi.Size()
}

// refusedNoConversation is true when the stderr written since offset holds the tool's refusal.
func refusedNoConversation(path string, offset int64) bool {
	b, err := os.ReadFile(path)
	if err != nil || int64(len(b)) < offset {
		return false
	}
	return strings.Contains(string(b[offset:]), "No conversation found")
}

// joinWith holds the Manager lock, so a join never meets a switch back or a stop half done.
func (m *Manager) joinWith(name string, join func(tp Terminal, e *entry) (*Viewer, bool)) (Terminal, *Viewer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[name]
	if !ok || m.closing || e.killing || e.switching != nil {
		return nil, nil
	}
	tp, ok := e.run.(Terminal)
	if !ok || tp.Stopped() {
		return nil, nil
	}
	v, ok := join(tp, e)
	if !ok {
		return nil, nil
	}
	return tp, v
}

// exitWatch switches the session back when the tool exits, also when no viewer is attached.
func (m *Manager) exitWatch(rec *Record, tp Terminal, trace string) {
	<-tp.Exited()
	select {
	case <-tp.Viewers().Drained():
	case <-time.After(outputFlushMax):
	}
	_, _ = m.terminalExit(rec, tp, trace)
}

func (m *Manager) terminalExit(rec *Record, tp Terminal, trace string) (any, error) {
	return tp.Viewers().ExitSwitch(func() (any, error) {
		if isTerminalSession(rec) {
			return m.toolEnded(rec, tp, trace)
		}
		return m.toHeadless(context.Background(), rec, tp, reasonTerminalExit, trace)
	})
}

// toolEnded ends a terminal session whose tool exited: exited (tool_exit) with its code. A stop or a node
// that closes decides the end first, and the attach then ends with that state as an error.
func (m *Manager) toolEnded(rec *Record, tp Terminal, trace string) (any, error) {
	if err := tp.Finish(context.Background(), reasonToolExit); err != nil {
		m.log(rec.Name(), "session.exit", "error", "cannot end the terminal of "+rec.Name(), trace, err)
	}
	if st := rec.Status(); st.State != Exited || st.Reason != reasonToolExit {
		return nil, endedDuringAttach(rec, ": the attach ended")
	}
	code := tp.ExitCode()
	return AttachResult{Name: rec.Name(), State: Exited, Reason: reasonToolExit, ExitCode: &code, HeldIDs: []string{}, Terminal: true}, nil
}

// Ways a viewer's stream ends.
const (
	endDetach = "detach"
	endLeft   = "left"
	endWrite  = "write"
	endSlow   = "slow"
	endTool   = "tool"
)

// serveViewer sends the initial attach frame and replay, pumps the stream until it ends, and maps how it ended.
func (m *Manager) serveViewer(ctx context.Context, req serve.Request, b *serve.Bytes, rec *Record, tp Terminal, v *Viewer) (any, error) {
	var hello any
	noun, slowHint := "attach stream", "run: op attach local/"+rec.Name()
	if v.follow {
		hello = map[string]any{"kind": controlAttached, "cols": v.joinSize.Cols, "rows": v.joinSize.Rows, "input": false}
		noun, slowHint = "terminal stream", "reopen the pane"
	} else {
		size := tp.Viewers().Size()
		hello = AttachControl{Kind: controlAttached, SessionID: rec.Meta().SessionID, Cols: int(size.Cols), Rows: int(size.Rows)}
	}
	views := tp.Viewers()
	if err := b.Control(hello); err != nil {
		views.Leave(v, reasonDrop)
		return nil, err
	}
	for _, chunk := range v.Replay {
		if err := b.Data(chunk); err != nil {
			views.Leave(v, reasonDrop)
			return nil, err
		}
	}
	switch m.pumpViewer(b, rec, tp, v, req.Trace) {
	case endDetach:
		return m.detach(ctx, rec, tp, v, req.Trace)
	case endLeft:
		// The caller's end (or cancel) ends the exchange: the host answers `end`, not a response.
		views.Leave(v, reasonDrop)
		return nil, nil
	case endWrite:
		views.Leave(v, reasonDrop)
		return nil, fmt.Errorf("the %s of local/%s ended", noun, rec.Name())
	case endSlow:
		return nil, &protocol.Error{
			Code:    protocol.CodeFailed,
			Message: fmt.Sprintf("this terminal read too slowly, so it was dropped from local/%s", rec.Name()),
			Hint:    slowHint,
		}
	}
	return m.terminalExit(rec, tp, req.Trace)
}

// detach leaves the viewers. The last viewer to leave moves the session back to headless.
func (m *Manager) detach(ctx context.Context, rec *Record, tp Terminal, v *Viewer, trace string) (any, error) {
	if isTerminalSession(rec) {
		tp.Viewers().Leave(v, reasonDetach) // the tool keeps running with no viewer
		return AttachResult{Name: rec.Name(), State: rec.Status().State, Reason: reasonDetach, HeldIDs: []string{}, Terminal: true}, nil
	}
	if tp.Viewers().Leave(v, reasonDetach) > 0 {
		return stillAttached(rec), nil
	}
	return m.toHeadless(ctx, rec, tp, reasonDetach, trace)
}

func stillAttached(rec *Record) AttachResult {
	return AttachResult{Name: rec.Name(), State: Attached, Reason: reasonDetach, HeldIDs: []string{}, Terminal: isTerminalSession(rec)}
}

// pumpViewer moves screen bytes (and follower size notices) out and viewer frames in until the stream ends,
// the viewer is dropped, or the terminal ends. Keys a follower sends while its input is off are dropped, with one warning per stream.
func (m *Manager) pumpViewer(b *serve.Bytes, rec *Record, tp Terminal, v *Viewer, trace string) string {
	pty := tp.Pty()
	warned := false
	for {
		select {
		case chunk, open := <-v.out:
			if !open {
				<-tp.Exited()
				return endTool
			}
			v.queued.Add(-int64(len(chunk)))
			if b.Data(chunk) != nil {
				return endWrite
			}
		case size := <-v.sizes:
			if b.Control(map[string]any{"kind": controlSize, "cols": size.Cols, "rows": size.Rows}) != nil {
				return endWrite
			}
		case <-v.dropped:
			return endSlow
		case f, ok := <-b.Recv():
			if !ok {
				return endLeft
			}
			switch f.Type {
			case protocol.TypeData:
				if v.input.Load() {
					if bytes.IndexByte(f.Data, '\r') >= 0 {
						tp.Viewers().typed.Store(true)
					}
					_, _ = pty.Write(f.Data)
				} else if v.follow && !warned {
					warned = true
					m.log(rec.Name(), "session.follow", "warn", fmt.Sprintf("keys from a follower of %s were dropped: its input is off", rec.Name()), trace, nil)
				}
			case protocol.TypeControl:
				var c AttachControl
				if json.Unmarshal(f.Control, &c) != nil {
					continue
				}
				switch c.Kind {
				case controlDetach:
					return endDetach
				case controlTake, controlRelease:
					if v.follow {
						tp.Viewers().SetInput(v, c.Kind == controlTake)
						if b.Control(map[string]any{"kind": controlInput, "on": c.Kind == controlTake}) != nil {
							return endWrite
						}
					}
				case controlResize:
					if c.Cols > 0 && c.Cols <= maxTermDim && c.Rows > 0 && c.Rows <= maxTermDim {
						sz := term.Size{Cols: uint16(c.Cols), Rows: uint16(c.Rows)}
						if v.follow {
							tp.Viewers().SizeFollower(v, sz)
						} else {
							tp.Viewers().Resize(v, sz)
						}
					}
				case controlUnsize:
					if v.follow {
						tp.Viewers().UnsizeFollower(v)
					}
				}
			}
		case <-tp.Exited():
			return flush(b, v)
		}
	}
}

// flush sends what the tool drew before it exited, then reports the end.
func flush(b *serve.Bytes, v *Viewer) string {
	timer := time.NewTimer(outputFlushMax)
	defer timer.Stop()
	for {
		select {
		case chunk, open := <-v.out:
			if !open {
				return endTool
			}
			v.queued.Add(-int64(len(chunk)))
			if b.Data(chunk) != nil {
				return endWrite
			}
		case <-timer.C:
			return endTool
		}
	}
}

// toHeadless moves the session back to its headless harness under the Manager lock, then delivers
// the inbox oldest first under the same lock, so a later send queues behind those messages.
// A node that closes, a stop or a kill that has the terminal decides the end instead.
func (m *Manager) toHeadless(ctx context.Context, rec *Record, tp Terminal, reason, trace string) (any, error) {
	name := rec.Name()
	m.mu.Lock()
	e, ok := m.entries[name]
	if m.closing || tp.Stopped() || !ok || e.killing || e.switching != nil || e.run != Running(tp) {
		m.mu.Unlock()
		select {
		case <-tp.Done():
		case <-ctx.Done():
		}
		return nil, endedDuringAttach(rec, ": the attach ended")
	}
	defer m.mu.Unlock()
	if reason == reasonDetach && tp.Viewers().Count() > 0 {
		return stillAttached(rec), nil // a viewer joined after the last one left
	}
	e.switching = tp
	defer func() { e.switching = nil }()
	ctx = context.WithoutCancel(ctx)

	if err := tp.Release(ctx); err != nil {
		m.log(name, "session.attach", "error", "cannot end the terminal of "+name, trace, err)
	}
	a, err := adapterOf(rec)
	if err != nil {
		return nil, err
	}
	taken := func(id string) bool {
		for n, o := range m.entries {
			if n != name && o.rec.Meta().Conversation == id {
				return true
			}
		}
		return false
	}
	if st := rec.Status(); st.StartedAt != nil {
		if err := adoptTerminalConversation(rec, a, *st.StartedAt, taken); err != nil {
			m.log(name, "session.attach", "error", "cannot record the conversation the terminal of "+name+" made", trace, err)
		}
	}
	// The cursor counts the log of the conversation it was read on. A terminal that made or adopted another
	// one, or that the session started in, has a log that is new here as a whole.
	after := e.termCursor
	if logConversation(rec.Meta()) != e.termConv {
		after = -1
	}
	if err := copyTerminalLog(rec, a, after); err != nil {
		m.log(name, "session.attach", "error", "cannot copy the turns the terminal of "+name+" logged", trace, err)
	}
	if err := m.restartHeadless(ctx, e, a, !tp.Viewers().Typed(), true); err != nil {
		return nil, err
	}
	ev := Event{Kind: EventSwitch, Mode: ModeHeadless, Reason: reason, Trace: trace}
	if reason == reasonTerminalExit {
		code := tp.ExitCode()
		ev.ExitCode = &code
	}
	if err := rec.Update(ev, nil); err != nil {
		m.log(name, "session.attach", "error", "cannot record the switch of "+name, trace, err)
	}
	held := m.drainInbox(ctx, rec, e.run, trace)
	_, _ = rec.settle(func(s Status) bool { return s.State == Attached }, reason, trace, 0, nil)
	rested(e.run)
	state := rec.Status().State
	if len(held) > 0 {
		state = Busy
	}
	return AttachResult{Name: name, State: state, Reason: reason, HeldIDs: held}, nil
}

// drainInbox delivers each message in inbox/ to run, oldest first, and returns their ids. A
// message that a failed write dropped, or a harness that ended, stops the drain; what is left stays in inbox/.
func (m *Manager) drainInbox(ctx context.Context, rec *Record, run Running, trace string) []string {
	ids := []string{}
	entries, err := os.ReadDir(filepath.Join(rec.Dir(), inboxDir))
	if err != nil {
		m.log(rec.Name(), "session.drain", "error", "cannot read the inbox of "+rec.Name(), trace, err)
		return ids
	}
	for _, de := range entries {
		if de.IsDir() || strings.HasPrefix(de.Name(), ".") {
			continue
		}
		var msg Message
		if err := readJSON(filepath.Join(rec.Dir(), inboxDir, de.Name()), &msg); err != nil {
			m.log(rec.Name(), "session.drain", "error", "cannot read a held message of "+rec.Name(), trace, err)
			return ids
		}
		if _, err := run.Deliver(ctx, msg); errors.Is(err, ErrAttached) {
			continue // a send took it while the drain ran
		} else if err != nil {
			m.log(rec.Name(), "session.drain", "error", fmt.Sprintf("held message %s of %s was not delivered", msg.ID, rec.Name()), trace, err)
			return ids
		}
		m.logSend(rec.Name(), msg.ID, msg.Trace)
		ids = append(ids, msg.ID)
	}
	return ids
}
