package session

import (
	"fmt"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/telemetry"
)

const (
	OutcomeStalled = "stalled"

	reasonToolRunning   = "tool_running"
	reasonNoOutput      = "no_output"
	reasonResumedOutput = "resumed_output"

	DefaultToolRunningLimit = 15 * time.Minute
	DefaultNoOutputLimit    = 5 * time.Minute
	MinStall                = time.Second
	// ChiefStallLimit is both limits of a root chief started without --stall: it runs short commands, never builds.
	ChiefStallLimit = 3 * time.Minute
)

// stallLimits is the limits the session was started with, else the defaults.
func stallLimits(m Meta) (toolRunning, noOutput time.Duration) {
	if m.Stall == nil && isRootChief(m) {
		return ChiefStallLimit, ChiefStallLimit
	}
	if m.Stall == nil {
		return DefaultToolRunningLimit, DefaultNoOutputLimit
	}
	return time.Duration(m.Stall.ToolRunningMS) * time.Millisecond, time.Duration(m.Stall.NoOutputMS) * time.Millisecond
}

// trackCalls opens and closes the tool calls a line names; a turn end closes them all.
// The caller holds p.mu.
func (p *proc) trackCalls(rec adapter.Record) {
	p.calls = append(p.calls, rec.ToolStarts...)
	for _, id := range rec.ToolEnds {
		p.calls = slices.DeleteFunc(p.calls, func(c adapter.ToolCall) bool { return c.ID == id })
	}
	if rec.Kind == adapter.KindTurnEnd {
		p.calls = nil
	}
}

// resumeIfStalled is the first thing a line of output does to a stalled session. The caller holds p.mu.
func (p *proc) resumeIfStalled() {
	_, err := p.rec.UpdateIf(func(s Status) bool { return s.State == Stalled },
		Event{Kind: EventState, State: Busy, Reason: reasonResumedOutput},
		func(s *Status) { s.State, s.Reason = Busy, reasonResumedOutput })
	if err != nil {
		p.logError("session.state", err)
	}
}

// stallClock is the reason a silence would be reported with, and how long it takes. The caller holds p.mu.
func (p *proc) stallClock() (reason string, limit time.Duration) {
	toolLimit, outputLimit := stallLimits(p.rec.Meta())
	if len(p.calls) > 0 {
		return reasonToolRunning, toolLimit
	}
	return reasonNoOutput, outputLimit
}

// refreshStall times the silence of a busy session and stops the clock of any other. The caller holds p.mu.
func (p *proc) refreshStall() {
	p.stopStall()
	if p.held || p.released || p.stopReason != "" || p.rec.Status().State != Busy {
		return
	}
	_, limit := p.stallClock()
	gen := p.stallGen
	p.stallTimer = time.AfterFunc(limit, func() { p.stallFired(gen) })
}

// stopStall cancels the timer, and a firing already waiting for p.mu. The caller holds p.mu.
func (p *proc) stopStall() {
	p.stallGen++
	if p.stallTimer != nil {
		p.stallTimer.Stop()
		p.stallTimer = nil
	}
}

func (p *proc) stallFired(gen int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if gen != p.stallGen || p.held || p.released || p.stopReason != "" {
		return
	}
	select {
	case <-p.exited:
		return
	default:
	}
	reason, limit := p.stallClock()
	call := ""
	if reason == reasonToolRunning {
		call = p.calls[len(p.calls)-1].Line
	}
	limitMS := limit.Milliseconds()
	ok, err := p.rec.UpdateIf(func(s Status) bool { return s.State == Busy },
		Event{Kind: EventState, State: Stalled, Reason: reason, ToolCall: call, LimitMS: limitMS},
		func(s *Status) { s.State, s.Reason, s.ToolCall, s.StallLimitMS = Stalled, reason, call, limitMS })
	if err != nil {
		p.logError("session.state", err)
	}
	if ok {
		_ = p.logger.Log(telemetry.Entry{
			Time: time.Now(), Level: "warn", Op: "session.stall", Status: "ok", Trace: telemetry.NewTrace(), Session: p.rec.Name(),
			Msg: fmt.Sprintf("session %s stalled reason=%s limit_ms=%d", p.rec.Name(), reason, limitMS),
		})
	}
}
