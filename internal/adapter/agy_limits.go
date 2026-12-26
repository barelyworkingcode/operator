package adapter

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

func (*agy) LimitsLabel() string { return "Antigravity" }
func (*agy) OmitWhenEmpty() bool { return true }

type agyUsageError string

func (e agyUsageError) Error() string { return "agy usage: " + string(e) }

// runAgy runs cmd (built by the caller on runCtx) and returns its stdout. authRequired is true when stderr said "authentication required"; the run is cancelled at once and nothing of stderr is kept.
func runAgy(cmd *exec.Cmd, cancel context.CancelFunc) (stdout []byte, authRequired bool, waitErr error, startErr error) {
	cmd.Stdin = nil
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, false, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, nil, err
	}

	var auth atomic.Bool
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
		for sc.Scan() {
			if strings.Contains(strings.ToLower(sc.Text()), "authentication required") {
				auth.Store(true)
				cancel()
			}
		}
		_, _ = io.Copy(io.Discard, stderr)
	}()

	<-stderrDone
	waitErr = cmd.Wait()
	return out.Bytes(), auth.Load(), waitErr, nil
}

// ReadLimits runs `agy -p /usage --output-format json`, which reads quota from agy's cached login
// without spending tokens. When agy is not signed in it writes "Authentication required..." to stderr
// and waits for an auth code; scanning stderr lets us kill it at once without keeping or logging stderr.
func (*agy) ReadLimits(ctx context.Context, _ Observed) ([]LimitWindow, int64, error) {
	path, err := exec.LookPath("agy")
	if err != nil {
		return nil, 0, ErrNoLimits
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(runCtx, path, "-p", "/usage", "--output-format", "json")
	stdout, authRequired, waitErr, startErr := runAgy(cmd, cancel)
	if startErr != nil {
		return nil, 0, fmt.Errorf("start agy /usage: %w", startErr)
	}
	if authRequired {
		return nil, 0, ErrNoLimits
	}

	wins, at, err := parseAgyLimits(stdout, time.Now())
	if err == nil || errors.Is(err, ErrNoLimits) {
		return wins, at, err
	}
	var uerr agyUsageError
	if errors.As(err, &uerr) {
		return nil, 0, err
	}
	if waitErr != nil {
		return nil, 0, fmt.Errorf("run agy /usage: %w", waitErr)
	}
	return nil, 0, err
}

func parseAgyLimits(b []byte, now time.Time) ([]LimitWindow, int64, error) {
	var env struct {
		Status  string `json:"status"`
		Error   string `json:"error"`
		Command struct {
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						ID                string   `json:"id"`
						Window            string   `json:"window"`
						RemainingFraction *float64 `json:"remaining_fraction"`
						ResetTime         string   `json:"reset_time"`
						Disabled          bool     `json:"disabled"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, 0, fmt.Errorf("parse agy /usage: %w", err)
	}
	if strings.EqualFold(env.Status, "ERROR") {
		low := strings.ToLower(env.Error)
		if strings.Contains(low, "authentication") || strings.Contains(low, "not available with a gemini api key") {
			return nil, 0, ErrNoLimits
		}
		return nil, 0, agyUsageError(env.Error)
	}
	var wins []LimitWindow
	for _, g := range env.Command.Data.Groups {
		for _, bk := range g.Buckets {
			if bk.Disabled || bk.RemainingFraction == nil {
				continue
			}
			name := bk.ID
			if name == "" {
				name = bk.Window
			}
			if name == "" {
				continue
			}
			rem := *bk.RemainingFraction
			if rem < 0 {
				rem = 0
			} else if rem > 1 {
				rem = 1
			}
			used := math.Round((1-rem)*10000) / 100
			var resetsAt int64
			if t, err := time.Parse(time.RFC3339, bk.ResetTime); err == nil && t.Unix() > 0 {
				resetsAt = t.Unix()
			}
			wins = append(wins, LimitWindow{
				Name:     name,
				Label:    agyLimitLabel(bk.ID, g.Name, bk.Window),
				Used:     used,
				ResetsAt: resetsAt,
				Mins:     agyWindowMins[bk.Window],
				Pool:     g.Name,
			})
		}
	}
	if len(wins) == 0 {
		return nil, 0, ErrNoLimits
	}
	return wins, now.Unix(), nil
}

var agyWindowMins = map[string]int{"5h": 300, "weekly": 10080}

func agyLimitLabel(id, group, window string) string {
	switch id {
	case "gemini-5h":
		return "Gemini 5 hr"
	case "gemini-weekly":
		return "Gemini 7 day"
	case "3p-5h":
		return "3p 5 hr"
	case "3p-weekly":
		return "3p 7 day"
	}
	if group != "" && window != "" {
		if window == "5h" {
			return group + " 5 hr"
		}
		return group + " " + window
	}
	if id != "" {
		return id
	}
	return window
}
