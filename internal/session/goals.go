package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const (
	goalsFile    = "goals.json"
	maxGoalRunes = 240
	maxGoals     = 50
)

// Goal is one active goal held for the root chief in <stateDir>/goals.json.
type Goal struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

type goalsFileData struct {
	Next  int    `json:"next"`
	Goals []Goal `json:"goals"`
}

type GoalAddParams struct {
	Text string `json:"text"`
}

type GoalIDParams struct {
	ID string `json:"id"`
}

type GoalResult struct {
	Goal Goal `json:"goal"`
}

type GoalsResult struct {
	Goals []Goal `json:"goals"`
}

func decodeStrictParams(raw json.RawMessage, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return fmt.Errorf("unexpected trailing data")
	}
	return nil
}

func (m *Manager) goalsPath() string { return filepath.Join(m.stateDir(), goalsFile) }

func (m *Manager) loadGoalsLocked() (goalsFileData, error) {
	data := goalsFileData{Next: 1, Goals: []Goal{}}
	err := readJSON(m.goalsPath(), &data)
	if errors.Is(err, fs.ErrNotExist) {
		return goalsFileData{Next: 1, Goals: []Goal{}}, nil
	}
	if err != nil {
		return goalsFileData{}, err
	}
	if data.Next < 1 {
		data.Next = 1
	}
	if data.Goals == nil {
		data.Goals = []Goal{}
	}
	return data, nil
}

func (m *Manager) saveGoalsLocked(data goalsFileData) error {
	if data.Goals == nil {
		data.Goals = []Goal{}
	}
	return writeJSON(m.goalsPath(), data)
}

func (m *Manager) loadActiveGoals() ([]Goal, error) {
	m.goalsMu.Lock()
	defer m.goalsMu.Unlock()
	data, err := m.loadGoalsLocked()
	if err != nil {
		return nil, err
	}
	return data.Goals, nil
}

func (m *Manager) goalAdd(ctx context.Context, req serve.Request) (any, error) {
	if perr := m.chiefNodeRefusal(ctx); perr != nil {
		return nil, perr
	}
	var p GoalAddParams
	if err := decodeStrictParams(req.Params, &p); err != nil {
		return nil, badParams(`goal.add params are {"text"}`)
	}
	text := strings.TrimSpace(p.Text)
	switch {
	case !utf8.ValidString(text):
		return nil, badParams("goal text must be valid UTF-8")
	case text == "":
		return nil, badParams("goal text must not be empty")
	case strings.ContainsAny(text, "\r\n"):
		return nil, badParams("goal text must be a single line")
	case utf8.RuneCountInString(text) > maxGoalRunes:
		return nil, badParams("goal text must be at most %d characters", maxGoalRunes)
	}
	m.goalsMu.Lock()
	data, err := m.loadGoalsLocked()
	if err != nil {
		m.goalsMu.Unlock()
		return nil, failed(err)
	}
	if len(data.Goals) >= maxGoals {
		m.goalsMu.Unlock()
		return nil, &protocol.Error{
			Code:    protocol.CodeBadParams,
			Message: fmt.Sprintf("at most %d active goals are allowed", maxGoals),
			Hint:    "run: op goal ls",
		}
	}
	g := Goal{
		ID:        fmt.Sprintf("g-%d", data.Next),
		Text:      text,
		CreatedAt: time.Now().UTC(),
	}
	data.Next++
	data.Goals = append(data.Goals, g)
	err = m.saveGoalsLocked(data)
	m.goalsMu.Unlock()
	if err != nil {
		return nil, failed(err)
	}
	m.log("", "goal.add", "info", "goal "+g.ID+" added", req.Trace, nil)
	return GoalResult{Goal: g}, nil
}

func (m *Manager) goalLs(ctx context.Context, req serve.Request) (any, error) {
	if perr := m.chiefNodeRefusal(ctx); perr != nil {
		return nil, perr
	}
	if len(bytes.TrimSpace(req.Params)) > 0 {
		var empty struct{}
		if err := decodeStrictParams(req.Params, &empty); err != nil {
			return nil, badParams("goal.ls takes no parameters")
		}
	}
	m.goalsMu.Lock()
	data, err := m.loadGoalsLocked()
	m.goalsMu.Unlock()
	if err != nil {
		return nil, failed(err)
	}
	return GoalsResult{Goals: data.Goals}, nil
}

func (m *Manager) goalDone(ctx context.Context, req serve.Request) (any, error) {
	return m.goalRemove(ctx, req, "goal.done", "done")
}

func (m *Manager) goalRm(ctx context.Context, req serve.Request) (any, error) {
	return m.goalRemove(ctx, req, "goal.rm", "removed")
}

func (m *Manager) goalRemove(ctx context.Context, req serve.Request, op, verb string) (any, error) {
	if perr := m.chiefNodeRefusal(ctx); perr != nil {
		return nil, perr
	}
	var p GoalIDParams
	if err := decodeStrictParams(req.Params, &p); err != nil || strings.TrimSpace(p.ID) == "" {
		return nil, badParams(`%s params are {"id"}`, op)
	}
	m.goalsMu.Lock()
	data, err := m.loadGoalsLocked()
	if err != nil {
		m.goalsMu.Unlock()
		return nil, failed(err)
	}
	idx := -1
	for i, g := range data.Goals {
		if g.ID == p.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		m.goalsMu.Unlock()
		return nil, &protocol.Error{
			Code:    protocol.CodeNotFound,
			Message: fmt.Sprintf("no active goal %q", p.ID),
			Hint:    "run: op goal ls",
		}
	}
	removed := data.Goals[idx]
	data.Goals = append(data.Goals[:idx], data.Goals[idx+1:]...)
	err = m.saveGoalsLocked(data)
	m.goalsMu.Unlock()
	if err != nil {
		return nil, failed(err)
	}
	m.log("", op, "info", fmt.Sprintf("goal %s %s", removed.ID, verb), req.Trace, nil)
	return GoalResult{Goal: removed}, nil
}
