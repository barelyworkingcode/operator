package session

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/telemetry"
)

const lastLineRunes = 120

var mdLink = regexp.MustCompile(`\[([^\]\n]*)\]\([^)\s]*\)`)

// plainLinks shows each Markdown link [label](url) as its label, so a preview keeps the text.
func plainLinks(s string) string {
	return mdLink.ReplaceAllString(s, "$1")
}

// unknownModelNoteRunes holds the harness's whole refusal of a model, name included.
const unknownModelNoteRunes = 200

// noteFirstOutput answers a start that waits on the harness's first output (FirstOutput).
func (p *proc) noteFirstOutput(rec adapter.Record) {
	if rec.UnknownModel == "" && !rec.Assistant && rec.Kind != adapter.KindTurnEnd {
		return
	}
	p.probeMu.Lock()
	defer p.probeMu.Unlock()
	if p.probed || p.firstOut == nil {
		return
	}
	p.probed = true
	p.firstOut <- rec.UnknownModel
}

// FirstOutput starts the wait for the first output of the harness. Call it before the first
// message is delivered.
func (p *proc) FirstOutput() <-chan string {
	p.probeMu.Lock()
	defer p.probeMu.Unlock()
	p.firstOut = make(chan string, 1)
	return p.firstOut
}

// handle records one line of harness output and applies what it means for the state.
func (p *proc) handle(line []byte) {
	if f, ok := p.a.(adapter.Forker); ok {
		if out, side := f.Side(line); side {
			if out != nil {
				go p.writeSide(out)
			}
			return
		}
	}
	p.mu.Lock()
	drop := p.stopReason != "" && !p.inTurn
	if !drop {
		p.flushEchoLocked()
	}
	p.mu.Unlock()
	if drop {
		return
	}
	if err := p.rec.AppendOut(line); err != nil {
		p.logError("session.transcript", err)
	}
	rec := p.a.Parse(line)
	if len(rec.RateLimit) > 0 {
		if h := p.rec.rateLimit.Load(); h != nil {
			h.fn(p.a.Name(), rec.RateLimit, time.Now())
		}
	}
	if rec.Conversation != "" {
		if err := p.rec.setConversation(rec.Conversation); err != nil {
			p.logError("session.meta", err)
		}
	}
	if rec.Init != nil {
		if err := p.rec.followConversation(rec.Init.SessionID); err != nil {
			p.logError("session.meta", err)
		}
		if cmds := rec.Init.Commands; !slices.Equal(cmds, p.rec.Status().SlashCommands) {
			p.update(Event{}, func(s *Status) { s.SlashCommands = cmds })
		}
	}
	if rec.UnknownModel != "" {
		text := rec.Reply
		if text == "" && len(rec.Lines) > 0 {
			text = rec.Lines[0]
		}
		if note := cut(firstLine(text, unknownModelNoteRunes), unknownModelNoteRunes); note != p.rec.Status().Note {
			p.update(Event{Kind: EventNote, Note: note}, func(s *Status) { s.Note = note })
		}
	}
	if rec.Model != "" && rec.Model != p.rec.Status().Model {
		p.update(Event{}, func(s *Status) { s.Model = rec.Model })
	}

	if rec.Effort != "" && rec.Effort != p.rec.Status().Effort {
		p.update(Event{}, func(s *Status) { s.Effort = rec.Effort })
	}

	p.noteFirstOutput(rec)

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.held {
		return
	}
	if rec.Heartbeat && len(p.calls) > 0 {
		return
	}
	p.resumeIfStalled()
	p.trackCalls(rec)
	p.noteOpenCall()
	if rec.Assistant && rec.Kind == adapter.KindText && len(rec.Lines) > 0 && len(rec.ToolStarts) == 0 {
		p.turnText = true
		p.noteStreamed(rec.Lines)
	}
	defer p.refreshStall()
	defer p.syncCold()
	lastLine := func(s *Status) {
		if len(rec.Lines) > 0 {
			s.LastLine = cut(plainLinks(rec.Lines[len(rec.Lines)-1]), lastLineRunes)
		}
		if rec.Assistant && len(rec.Lines) > 0 {
			t := time.Now().UTC()
			s.LastMessageAt = &t
		}
	}
	queued := rec.Input != "" && p.a.Caps().ReplaysInput && p.takeInput(rec.Input, true)
	var err error
	switch {
	case (rec.Assistant || rec.TurnActive || queued) && !p.inTurn:
		// A turn began that no receipt began, such as one a finished background tool call or a queued message started.
		p.inTurn = true
		p.endCancel()
		err = p.rec.Update(Event{Kind: EventState, State: Busy, Reason: "turn_start"}, func(s *Status) {
			s.State, s.Reason = Busy, "turn_start"
			lastLine(s)
		})
	case len(rec.Lines) > 0:
		err = p.rec.Update(Event{}, lastLine)
	}
	if err != nil {
		p.logError("session.state", err)
	}
	// A slash command settles here, at its result line, and never at an init line: the harness
	// writes init first for /clear, /model and /compact, and the result follows (PROTOCOL.md, slash).
	if rec.Kind == adapter.KindTurnEnd {
		reply := p.turnReply(rec)
		p.rec.setReply(reply)
		p.afterTurn(rec.Usage, rec.Context, rec.Cache, rec.Interrupted)
		if h := p.rec.turnWatch.Load(); h != nil {
			h.turnEnd(p.rec, p.rec.Status().Turns, reply)
		}
	}
}

// afterTurn is the rest rule (DESIGN section 6): a turn ended, so the session rests when the
// inbox is empty and stays busy otherwise. It counts no messages, because one reply can answer several.
// The turn event goes first, in the Update that counts the turn, so it precedes any idle event.
// The fill and the cache clock are written in that Update too, so a caller woken by the turn reads them.
// The caller holds p.mu.
//
// A cancel in flight settles here: the session rests with the reason cancelled, and the outcome marker
// goes into the transcript before the turn is counted. The group is never signalled.
func (p *proc) afterTurn(u adapter.Usage, c adapter.Context, cache adapter.Cache, interrupted bool) {
	p.finishClear()
	restReason := p.settleCancel(interrupted, "turn_end")
	p.turnText, p.noticeTurn = false, ""
	empty, err := p.rec.InboxEmpty()
	if err != nil {
		p.logError("session.inbox", err)
		empty = true
	}
	turns := p.rec.Status().Turns + 1
	if !p.a.Caps().ReplaysInput {
		// A harness that folded messages into one turn leaves the count too high; each later turn end drains it.
		p.rec.backlog.Store(max(p.rec.backlog.Load()-1, 0) + p.turnJoined)
		p.turnJoined = 0
	} else {
		p.takenOpen = false
		p.storeBacklog()
	}
	if err = p.rec.Update(Event{Kind: EventTurn, Turn: turns, Usage: &u}, func(s *Status) {
		s.Turns = turns
		s.OpenCall, s.CancelAt = "", nil
		if c.Used > 0 {
			s.Context = &ContextFill{Used: c.Used, Window: cappedWindow(windowOf(c, s.Model, p.a), p.rec.Meta().Dir), Model: s.Model}
		}
		if cache.Touched {
			tier := cache.Tier
			if tier == "" && s.Cache != nil {
				tier = s.Cache.Tier
			}
			s.Cache = &CacheState{Tier: tier, At: time.Now().UTC(), ReadPct: readPct(u)}
		}
	}); err != nil {
		p.logError("session.state", err)
	}
	if empty {
		p.inTurn = false
		_, err = p.rec.settle(nil, restReason, "", turns, func(s *Status) { s.Turns, s.Unanswered = turns, 0 })
		if text := p.resend; text != "" && p.stopReason == "" && !p.held && !p.released {
			p.resend = ""
			go p.sendAgain(text)
		}
	} else if p.a.Caps().SequentialTurns && p.stopReason == "" && !p.held && !p.released {
		go p.drainNext()
	}
	if err != nil {
		p.logError("session.state", err)
	}
}

// noteOpenCall writes the newest open tool call to the status when it changed, so ps shows what the
// busy session is running. The caller holds p.mu.
func (p *proc) noteOpenCall() {
	open := ""
	if n := len(p.calls); n > 0 {
		open = p.calls[n-1].Line
	}
	if open == p.rec.Status().OpenCall {
		return
	}
	p.update(Event{}, func(s *Status) { s.OpenCall = open })
}

// update writes a status change; the pump and the timers have no caller to tell, so a failure is logged.
func (p *proc) update(ev Event, fn func(*Status)) {
	if err := p.rec.Update(ev, fn); err != nil {
		p.logError("session.state", err)
	}
}

func (p *proc) logError(op string, err error) {
	_ = p.logger.Log(telemetry.Entry{
		Time: time.Now(), Level: "error", Msg: "session " + p.rec.Name() + " failed", Op: op,
		Status: "error", Trace: telemetry.NewTrace(), Error: err.Error(), Session: p.rec.Name(),
	})
}

// cut keeps the first n code points of s.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// noteStreamed keeps the assistant text of the open turn for an interrupted turn's reply. The caller holds p.mu.
func (p *proc) noteStreamed(lines []string) {
	for _, l := range lines {
		if p.streamedLen > MaxReplyBytes {
			return
		}
		p.streamed = append(p.streamed, l)
		p.streamedLen += len(l) + 1
	}
}

// turnReply is the reply of the turn that ended at rec, and it starts the next turn's text. The caller holds p.mu.
func (p *proc) turnReply(rec adapter.Record) string {
	reply := rec.Reply
	if reply == "" && rec.Interrupted {
		reply = strings.Join(p.streamed, "\n")
	}
	p.streamed, p.streamedLen = nil, 0
	return reply
}
