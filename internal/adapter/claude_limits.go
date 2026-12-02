package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

var claudeWindows = []LimitWindow{{Name: "five_hour", Label: "5 hr"}, {Name: "seven_day", Label: "7 day"}}

func (claude) LimitsLabel() string { return "Claude" }

// ReadLimits: the rate_limit_event lines of the sessions the node already runs (obs) cost no token and no process. With
// no live observed window, the file Claude Code's status line writes, ~/.claude/state/rate-limits.json, answers
// instead; it exists only where that status line is set up and goes stale when no session runs.
func (claude) ReadLimits(_ context.Context, obs Observed) ([]LimitWindow, int64, error) {
	if wins := claudeObserved(obs, time.Now()); len(wins) > 0 {
		return wins, obs.At.Unix(), nil
	}
	wins, at, err := readClaudeFile()
	if err != nil {
		return wins, at, err
	}
	return wins, at, &FallbackError{Source: "the claude rate-limits file"}
}

// claudeObserved returns the observed windows whose reset is ahead of now, five_hour first.
func claudeObserved(obs Observed, now time.Time) []LimitWindow {
	var wins []LimitWindow
	for _, k := range claudeWindows {
		for _, rl := range obs.Windows {
			if rl.Window == k.Name && rl.ResetsAt > now.Unix() {
				wins = append(wins, LimitWindow{Name: k.Name, Label: k.Label, Used: rl.Used, ResetsAt: rl.ResetsAt})
			}
		}
	}
	return wins
}

func readClaudeFile() ([]LimitWindow, int64, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, 0, ErrNoLimits
	}
	b, err := os.ReadFile(filepath.Join(home, ".claude", "state", "rate-limits.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, ErrNoLimits
	}
	if err != nil {
		return nil, 0, fmt.Errorf("read the claude rate-limits file: %w", err)
	}
	return parseClaude(b)
}

func parseClaude(b []byte) ([]LimitWindow, int64, error) {
	var f struct {
		CapturedAt int64 `json:"captured_at"`
		Limits     map[string]struct {
			Used     *float64 `json:"used_percentage"`
			ResetsAt int64    `json:"resets_at"`
		} `json:"rate_limits"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, 0, fmt.Errorf("parse the claude rate-limits file: %w", err)
	}
	var wins []LimitWindow
	for _, k := range claudeWindows {
		if l, ok := f.Limits[k.Name]; ok && l.Used != nil {
			wins = append(wins, LimitWindow{Name: k.Name, Label: k.Label, Used: *l.Used, ResetsAt: l.ResetsAt})
		}
	}
	if len(wins) == 0 {
		return nil, 0, ErrNoLimits
	}
	return wins, f.CapturedAt, nil
}
