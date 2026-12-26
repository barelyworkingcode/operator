package adapter

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"time"
)

func (*codex) LimitsLabel() string { return "Codex" }

// ReadLimits asks the app-server's account/rateLimits/read, which uses the login codex already holds. Every window it
// reports is kept, primary then secondary.
func (*codex) ReadLimits(ctx context.Context, _ Observed) ([]LimitWindow, int64, error) {
	path, err := exec.LookPath("codex")
	if err != nil {
		return nil, 0, ErrNoLimits
	}
	cmd := exec.CommandContext(ctx, path, "app-server")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, 0, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, err
	}
	if err := cmd.Start(); err != nil {
		return nil, 0, fmt.Errorf("start codex app-server: %w", err)
	}
	defer func() { _ = in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	for _, line := range []string{
		`{"id":1,"method":"initialize","params":{"clientInfo":{"name":"op","version":"0"}}}`,
		`{"method":"initialized"}`,
		`{"id":2,"method":"account/rateLimits/read"}`,
	} {
		if _, err := io.WriteString(in, line+"\n"); err != nil {
			return nil, 0, fmt.Errorf("write to codex app-server: %w", err)
		}
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		var m struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID != 2 {
			continue
		}
		if m.Error != nil {
			return nil, 0, fmt.Errorf("codex rate limits: %s", m.Error.Message)
		}
		return parseCodexLimits(m.Result)
	}
	if ctx.Err() != nil {
		return nil, 0, fmt.Errorf("codex rate limits: %w", ctx.Err())
	}
	return nil, 0, errors.New("codex app-server ended without a rate-limits answer")
}

func parseCodexLimits(b []byte) ([]LimitWindow, int64, error) {
	var r struct {
		RateLimits struct {
			Primary   *codexLimit `json:"primary"`
			Secondary *codexLimit `json:"secondary"`
		} `json:"rateLimits"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, 0, fmt.Errorf("parse codex rate limits: %w", err)
	}
	var wins []LimitWindow
	for _, w := range []*codexLimit{r.RateLimits.Primary, r.RateLimits.Secondary} {
		if w == nil {
			continue
		}
		wins = append(wins, LimitWindow{Name: codexLimitName(w.Mins), Label: codexLimitLabel(w.Mins), Used: w.Used, ResetsAt: w.ResetsAt, Mins: w.Mins})
	}
	if len(wins) == 0 {
		return nil, 0, ErrNoLimits
	}
	return wins, time.Now().Unix(), nil
}

type codexLimit struct {
	Used     float64 `json:"usedPercent"`
	Mins     int     `json:"windowDurationMins"`
	ResetsAt int64   `json:"resetsAt"`
}

// codexLimitName: 300 minutes is five_hour and 10080 is seven_day, as claude names them; any other length is <mins>_min.
func codexLimitName(mins int) string {
	switch mins {
	case 300:
		return "five_hour"
	case 10080:
		return "seven_day"
	}
	return strconv.Itoa(mins) + "_min"
}

func codexLimitLabel(mins int) string {
	switch {
	case mins > 0 && mins%1440 == 0:
		return strconv.Itoa(mins/1440) + " day"
	case mins > 0 && mins%60 == 0:
		return strconv.Itoa(mins/60) + " hr"
	}
	return strconv.Itoa(mins) + " min"
}
