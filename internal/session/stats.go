package session

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"path/filepath"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/serve"
)

// MaxStatsTurns is how many turns one stats answer lists; the totals count every turn.
const MaxStatsTurns = 2000

// MaxStatsSwitches is how many switches one stats answer lists.
const MaxStatsSwitches = 2000

type StatsParams struct {
	Name string `json:"name"`
}

type TurnStats struct {
	Turn  int           `json:"turn"`
	Time  time.Time     `json:"time"`
	Usage adapter.Usage `json:"usage"`
}

// SwitchStats is one mode switch; AfterTurn counts the turn events before it in events.jsonl.
type SwitchStats struct {
	Time      time.Time `json:"time"`
	Mode      string    `json:"mode"`
	Reason    string    `json:"reason"`
	AfterTurn int       `json:"after_turn"`
}

// MaxStatsStalls is how many stalls one stats answer lists.
const MaxStatsStalls = 2000

// StallStats is one stalled event; it lasts until the session's next state event, else until now.
type StallStats struct {
	Time       time.Time `json:"time"`
	Reason     string    `json:"reason"`
	ToolCall   string    `json:"tool_call,omitempty"`
	LimitMS    int64     `json:"limit_ms"`
	DurationMS int64     `json:"duration_ms"`
	Ongoing    bool      `json:"ongoing"`
	AfterTurn  int       `json:"after_turn"`
}

func (st *StallStats) end(at time.Time) {
	st.DurationMS, st.Ongoing = at.Sub(st.Time).Milliseconds(), false
}

type StatsTotals struct {
	Turns        int           `json:"turns"`
	Usage        adapter.Usage `json:"usage"`
	CacheReadPct float64       `json:"cache_read_pct"`
	Stalls       int           `json:"stalls"`
	StalledMS    int64         `json:"stalled_ms"`
}

type StatsResult struct {
	Name     string        `json:"name"`
	State    State         `json:"state"`
	Model    string        `json:"model,omitempty"` // the model the harness reports; omitted until it does
	Turns    []TurnStats   `json:"turns"`
	Switches []SwitchStats `json:"switches"`
	Stalls   []StallStats  `json:"stalls"`
	Totals   StatsTotals   `json:"totals"`

	// Context is the fill after the last turn that reported one. It is a gauge, apart from Totals,
	// which sum every turn.
	Context *ContextBrief `json:"context,omitempty"`

	// Cache is the prompt cache's clock, an estimate; absent for a terminal session and a tool that reports no tier.
	Cache *CacheBrief `json:"cache,omitempty"`

	// ColdRestart is present for a cold-restart chief only.
	ColdRestart *ColdBrief `json:"cold_restart,omitempty"`
}

// stats sums the turn events, and lists the switch events, of a session's events.jsonl. It writes nothing.
func (m *Manager) stats(_ context.Context, req serve.Request) (any, error) {
	var p StatsParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, badParams(`stats params are {"name"}`)
	}
	rec, _, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	raw, _, err := readLines(filepath.Join(rec.Dir(), eventsFile), 0)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, readFailed(rec, err)
	}
	res := StatsResult{Name: p.Name, State: rec.Status().State, Model: rec.Status().Model, Turns: []TurnStats{}, Switches: []SwitchStats{}, Stalls: []StallStats{}}
	if st := rec.Status(); st.Context != nil && !isTerminalSession(rec) {
		b := briefOf(st.Context)
		res.Context = &b
	}
	if !isTerminalSession(rec) && reportsCache(rec.Meta().Adapter) {
		cb := briefOfCache(rec.Status().Cache)
		res.Cache = &cb
	}
	if coldScope(rec, m.logger) {
		cb := coldBrief(rec.Status())
		res.ColdRestart = &cb
	}
	for _, line := range raw {
		var ev Event
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		if ev.Kind == EventState {
			if open := len(res.Stalls) - 1; open >= 0 && res.Stalls[open].Ongoing {
				res.Stalls[open].end(ev.Time)
				res.Totals.StalledMS += res.Stalls[open].DurationMS
			}
			if ev.State == Stalled {
				res.Stalls = append(res.Stalls, StallStats{
					Time: ev.Time, Reason: ev.Reason, ToolCall: ev.ToolCall, LimitMS: ev.LimitMS,
					Ongoing: true, AfterTurn: res.Totals.Turns,
				})
				res.Totals.Stalls++
			}
			continue
		}
		if ev.Kind == EventSwitch {
			res.Switches = append(res.Switches, SwitchStats{Time: ev.Time, Mode: ev.Mode, Reason: ev.Reason, AfterTurn: res.Totals.Turns})
			continue
		}
		if ev.Kind != EventTurn {
			continue
		}
		t := TurnStats{Turn: ev.Turn, Time: ev.Time}
		if ev.Usage != nil {
			t.Usage = *ev.Usage
		}
		res.Turns = append(res.Turns, t)
		res.Totals.Turns++
		u := &res.Totals.Usage
		u.InputTokens += t.Usage.InputTokens
		u.OutputTokens += t.Usage.OutputTokens
		u.CacheReadInputTokens += t.Usage.CacheReadInputTokens
		u.CacheCreationInputTokens += t.Usage.CacheCreationInputTokens
	}
	if all := res.Totals.Usage.InputTokens + res.Totals.Usage.CacheReadInputTokens + res.Totals.Usage.CacheCreationInputTokens; all > 0 {
		res.Totals.CacheReadPct = math.Round(1000*float64(res.Totals.Usage.CacheReadInputTokens)/float64(all)) / 10
	}
	if open := len(res.Stalls) - 1; open >= 0 && res.Stalls[open].Ongoing {
		res.Stalls[open].DurationMS = time.Since(res.Stalls[open].Time).Milliseconds()
		res.Totals.StalledMS += res.Stalls[open].DurationMS
	}
	if len(res.Stalls) > MaxStatsStalls {
		res.Stalls = res.Stalls[len(res.Stalls)-MaxStatsStalls:]
	}
	if len(res.Turns) > MaxStatsTurns {
		res.Turns = res.Turns[len(res.Turns)-MaxStatsTurns:]
	}
	if len(res.Switches) > MaxStatsSwitches {
		res.Switches = res.Switches[len(res.Switches)-MaxStatsSwitches:]
	}
	return res, nil
}
