package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var claudeWindows = []LimitWindow{{Name: "five_hour", Label: "5 hr"}, {Name: "seven_day", Label: "7 day"}}

func (claude) LimitsLabel() string { return "Claude" }

// ReadLimits: the rate_limit_event lines of the sessions the node already runs (obs) cost no token and no process.
// When they are incomplete or older than one read interval, `claude -p /usage` answers from the login with no token.
// Failing that, a window obs does not give live is taken from the file Claude Code's status line writes,
// ~/.claude/state/rate-limits.json; it exists only where that status line is set up and goes stale when no session runs.
func (claude) ReadLimits(ctx context.Context, obs Observed) ([]LimitWindow, int64, error) {
	now := time.Now()
	live := claudeObserved(obs, now)
	if len(live) == len(claudeWindows) && !obs.Stale {
		return live, obs.At.Unix(), nil
	}
	if obs.Passive {
		return nil, 0, ErrNoLimits
	}
	pwins, perr := probeClaude(ctx, now)
	if perr == nil {
		return pwins, now.Unix(), nil
	}
	if errors.Is(perr, ErrNoLimits) {
		perr = nil
	}
	fwins, at, err := readClaudeFile()
	if len(live) == 0 {
		if err != nil && perr != nil {
			return nil, 0, perr
		}
		if err != nil {
			return fwins, at, err
		}
		return fwins, at, &FallbackError{Source: "the claude rate-limits file", Err: perr}
	}
	var wins []LimitWindow
	missing := false
	for _, k := range claudeWindows {
		if w, ok := windowNamed(live, k.Name); ok {
			wins = append(wins, w)
		} else if w, ok := windowNamed(fwins, k.Name); ok && err == nil {
			wins, missing = append(wins, w), true
		}
	}
	if !missing {
		if obs.Stale {
			return live, obs.At.Unix(), &FallbackError{Source: "the last observed claude limits", Err: perr}
		}
		return live, obs.At.Unix(), nil
	}
	return wins, min(obs.At.Unix(), at), &FallbackError{Source: "the claude rate-limits file", Err: perr}
}

// probeClaude runs `claude -p /usage`, a local command: no turn, no token. A login with no subscription prints no window.
func probeClaude(ctx context.Context, now time.Time) ([]LimitWindow, error) {
	path, err := exec.LookPath("claude")
	if err != nil {
		return nil, ErrNoLimits
	}
	cmd := exec.CommandContext(ctx, path, "-p", "/usage", "--output-format", "json", "--no-session-persistence")
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("claude /usage: %w", err)
	}
	return parseClaudeUsage(out, now)
}

var (
	claudeUsageHeads = map[string]string{"five_hour": "Current session", "seven_day": "Current week (all models)"}
	claudeUsageLine  = regexp.MustCompile(`(?m)^(Current session|Current week \(all models\)): ([\d.]+)% used(?: · resets (.+) \(([^)]+)\))?\s*$`)
)

// parseClaudeUsage reads lines such as "Current session: 19% used · resets Dec 8, 12:59am (UTC)".
func parseClaudeUsage(b []byte, now time.Time) ([]LimitWindow, error) {
	var r struct {
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("parse claude /usage: %w", err)
	}
	if r.IsError {
		return nil, errors.New("claude /usage answered an error")
	}
	found := map[string][]string{}
	for _, m := range claudeUsageLine.FindAllStringSubmatch(r.Result, -1) {
		found[m[1]] = m
	}
	var wins []LimitWindow
	for _, k := range claudeWindows {
		if m, ok := found[claudeUsageHeads[k.Name]]; ok {
			used, _ := strconv.ParseFloat(m[2], 64)
			wins = append(wins, LimitWindow{Name: k.Name, Label: k.Label, Used: used, ResetsAt: claudeReset(m[3], m[4], now)})
		}
	}
	if len(wins) == 0 {
		return nil, ErrNoLimits
	}
	return wins, nil
}

// claudeReset reads "Dec 8, 12:59am" or "Dec 8 at 12am" in zone. The text has no year: a date more than a day behind
// now is next year's.
func claudeReset(spec, zone string, now time.Time) int64 {
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc = time.UTC
	}
	spec = strings.Replace(spec, " at ", ", ", 1)
	for _, layout := range []string{"Jan 2, 3:04pm", "Jan 2, 3pm"} {
		t, err := time.ParseInLocation(layout, spec, loc)
		if err != nil {
			continue
		}
		t = time.Date(now.In(loc).Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, loc)
		if t.Before(now.AddDate(0, 0, -1)) {
			t = t.AddDate(1, 0, 0)
		}
		return t.Unix()
	}
	return 0
}

func windowNamed(wins []LimitWindow, name string) (LimitWindow, bool) {
	for _, w := range wins {
		if w.Name == name {
			return w, true
		}
	}
	return LimitWindow{}, false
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
