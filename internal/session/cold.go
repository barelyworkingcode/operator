package session

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"

	"barelyworkingcode/operator/internal/chiefdir"
	"barelyworkingcode/operator/internal/telemetry"
)

const reasonColdRestart = "cold_restart"

// ColdBrief is the wire shape of the cold restart clock in stats. It is empty before any cache
// turn and with an unknown tier.
type ColdBrief struct {
	DueAt     *time.Time `json:"due_at,omitempty"`
	ClearedAt *time.Time `json:"cleared_at,omitempty"`
	// SkippedBelow is coldMinContext when the due rule holds but for the size.
	SkippedBelow int `json:"skipped_below,omitempty"`
}

// coldMinContext is the context fill (ContextFill.Used) below which a clear saves nothing: a fresh
// chief's start re-reads about that much.
const coldMinContext = 50000

// coldSmall is true when the last fill is known and below coldMinContext. A nil Context is not small.
func coldSmall(st Status) bool {
	return st.Context != nil && st.Context.Used < coldMinContext
}

// coldMargin puts the clear before the real lapse: the node's cache clock runs late by the last call.
func coldMargin(tier string) time.Duration {
	if tier == "1h" {
		return 5 * time.Minute
	}
	return 30 * time.Second
}

// coldDueAt is the time a cold-restart chief is cleared. It is false with no known tier, no cache
// turn, a clear that no cache turn has followed, or a small context.
func coldDueAt(st Status) (time.Time, bool) {
	if coldSmall(st) {
		return time.Time{}, false
	}
	return coldDueIgnoringSize(st)
}

func coldDueIgnoringSize(st Status) (time.Time, bool) {
	c := st.Cache
	if c == nil || c.At.IsZero() {
		return time.Time{}, false
	}
	ttl := tierTTL(c.Tier)
	if ttl == 0 || (st.ColdClearAt != nil && !st.ColdClearAt.Before(c.At)) {
		return time.Time{}, false
	}
	return c.At.Add(ttl - coldMargin(c.Tier)), true
}

func coldBrief(st Status) ColdBrief {
	var b ColdBrief
	if due, ok := coldDueAt(st); ok {
		b.DueAt = &due
	} else if _, would := coldDueIgnoringSize(st); would {
		b.SkippedBelow = coldMinContext
	}
	if st.ColdClearAt != nil {
		at := *st.ColdClearAt
		b.ClearedAt = &at
	}
	return b
}

// coldScope is true for the chief that op chief set recorded: role operator, a tool that reports
// a cache tier, and the recorded folder. A bad record clears nothing.
func coldScope(rec *Record, logger telemetry.Logger) bool {
	meta := rec.Meta()
	if !isRootChief(meta) || isTerminalSession(rec) || !reportsCache(meta.Adapter) {
		return false
	}
	// rec.Dir() is <stateDir>/sessions/<name>
	ok, err := chiefdir.IsChiefDir(filepath.Dir(filepath.Dir(rec.Dir())), meta.Dir)
	if err != nil {
		_ = logger.Log(telemetry.Entry{
			Time: time.Now(), Level: "warn", Msg: "session " + rec.Name() + " is not cleared: " + err.Error(),
			Op: "session.cold_restart", Status: "error", Trace: telemetry.NewTrace(), Error: err.Error(), Session: rec.Name(),
		})
	}
	return ok
}

// coldDueLocked is the due rule. The caller holds p.mu.
func (p *proc) coldDueLocked(now time.Time) bool {
	st := p.rec.Status()
	if st.State != Idle && st.State != NeedsYou {
		return false
	}
	if p.held || p.released || p.stopReason != "" {
		return false
	}
	select {
	case <-p.exited:
		return false
	default:
	}
	due, ok := coldDueAt(st)
	return ok && !now.Before(due) && coldScope(p.rec, p.logger)
}

// Rested arms the cold restart timer for a session that came to rest outside the pump: the ready
// of a start or resume, the end of an attach.
func (p *proc) Rested() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.syncCold()
}

type rester interface{ Rested() }

func rested(run Running) {
	if r, ok := run.(rester); ok {
		r.Rested()
	}
}

// syncCold keeps one timer at the due time while the session rests, and none otherwise.
// Every rest goes through it. The caller holds p.mu.
func (p *proc) syncCold() {
	st := p.rec.Status()
	due, ok := coldDueAt(st)
	if !ok || (st.State != Idle && st.State != NeedsYou) || p.held || p.released || p.stopReason != "" {
		p.stopCold()
		return
	}
	if p.coldTimer != nil && p.coldDue.Equal(due) {
		return
	}
	p.stopCold()
	if !coldScope(p.rec, p.logger) {
		return
	}
	gen := p.coldGen
	p.coldDue = due
	p.coldTimer = time.AfterFunc(max(0, time.Until(due)), func() { p.coldFired(gen) })
}

// stopCold cancels the timer, and a firing already waiting for a lock. The caller holds p.mu.
func (p *proc) stopCold() {
	p.coldGen++
	if p.coldTimer != nil {
		p.coldTimer.Stop()
		p.coldTimer = nil
	}
	p.coldDue = time.Time{}
}

func (p *proc) coldFired(gen int) {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	_, _ = p.coldClear(context.Background(), gen)
}

// finishClear wakes the clear that waits for its result line. The caller holds p.mu.
func (p *proc) finishClear() {
	if p.clearDone != nil {
		close(p.clearDone)
		p.clearDone = nil
	}
}

// coldClear writes /clear when the due rule holds, and waits for its result, so what the caller
// writes next reaches the new conversation and the result cannot be taken for that write's turn.
// The caller holds sendMu. gen is the generation of the timer that fired, or -1 for a gate.
func (p *proc) coldClear(ctx context.Context, gen int) (bool, error) {
	p.mu.Lock()
	now := time.Now()
	if (gen >= 0 && gen != p.coldGen) || !p.coldDueLocked(now) {
		p.mu.Unlock()
		return false, nil
	}
	tier := p.rec.Status().Cache.Tier
	at := now.UTC()
	err := p.rec.Update(Event{Kind: EventState, State: Busy, Reason: reasonColdRestart}, func(s *Status) {
		s.State, s.Reason, s.ColdClearAt = Busy, reasonColdRestart, &at
	})
	if err != nil {
		p.mu.Unlock()
		p.logError("session.cold_restart", err)
		return false, err
	}
	p.inTurn = true
	done := make(chan struct{})
	p.clearDone = done
	p.refreshStall()
	p.mu.Unlock()

	marker, _ := json.Marshal(map[string]string{"type": markerType, "command": "/clear", "at": at.Format(time.RFC3339Nano)})
	err = p.rec.AppendOut(marker)
	if err == nil {
		_, err = p.stdin.Write(p.a.Message("/clear"))
	}
	if err != nil {
		p.mu.Lock()
		p.inTurn = false
		p.clearDone = nil
		_, _ = p.rec.settle(func(s Status) bool { return s.State == Busy && s.Reason == reasonColdRestart }, "command_failed", "", 0, nil)
		p.refreshStall()
		p.mu.Unlock()
		p.logError("session.cold_restart", err)
		return false, fmt.Errorf("write to the harness of %s: %w", p.rec.Name(), err)
	}
	_ = p.logger.Log(telemetry.Entry{
		Time: time.Now(), Level: "info", Op: "session.cold_restart", Status: "ok", Trace: telemetry.NewTrace(), Session: p.rec.Name(),
		Msg: fmt.Sprintf("session %s cleared: idle past its prompt cache (%s tier)", p.rec.Name(), tier),
	})
	select {
	case <-done:
	case <-p.exited:
	case <-ctx.Done():
	}
	return true, nil
}
