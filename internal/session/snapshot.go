package session

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/topic"
)

// SnapshotResult is the chief's status at a glance, built from this node's state alone: it asks no peer.
type SnapshotResult struct {
	Goals     []Goal             `json:"goals"`
	Sessions  []SnapshotSession  `json:"sessions"`
	Topics    []SnapshotTopic    `json:"topics"`
	Questions []SnapshotQuestion `json:"questions"`
	ElapsedMS int64              `json:"elapsed_ms"`
}

type SnapshotSession struct {
	Name     string    `json:"name"`
	State    State     `json:"state"`
	Since    time.Time `json:"since"`
	OpenCall string    `json:"open_call,omitempty"`
	Topic    string    `json:"topic"`
	Inbox    int       `json:"inbox"`
}

type SnapshotTopic struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	PM           string   `json:"pm"`
	Participants []string `json:"participants"`
}

type SnapshotQuestion struct {
	Session  string    `json:"session"`
	ID       string    `json:"id"`
	Question string    `json:"question"`
	AskedAt  time.Time `json:"asked_at"`
}

// snapshot skips chiefNodeRefusal on purpose: that check may ask every peer, and a node that is not the chief
// node holds no goals file, so it answers an empty list.
func (m *Manager) snapshot(_ context.Context, req serve.Request) (any, error) {
	start := time.Now()
	if len(bytes.TrimSpace(req.Params)) > 0 {
		var empty struct{}
		if err := decodeStrictParams(req.Params, &empty); err != nil {
			return nil, badParams("snapshot takes no parameters")
		}
	}
	res := SnapshotResult{Sessions: []SnapshotSession{}, Topics: []SnapshotTopic{}, Questions: []SnapshotQuestion{}}
	goals, err := m.loadActiveGoals()
	if err != nil {
		return nil, failed(err)
	}
	res.Goals = goals
	recs, err := m.List()
	if err != nil {
		return nil, failed(err)
	}
	for _, rec := range recs {
		st, meta := rec.Status(), rec.Meta()
		row := SnapshotSession{Name: meta.Name, State: st.State, Since: st.Since, Topic: meta.Topic, Inbox: inboxCount(rec.Dir())}
		if st.State == Busy || st.State == Stalled {
			row.OpenCall = st.OpenCall
		}
		res.Sessions = append(res.Sessions, row)
		for _, q := range rec.Pending() {
			res.Questions = append(res.Questions, SnapshotQuestion{Session: meta.Name, ID: q.ID, Question: q.Question, AskedAt: q.AskedAt})
		}
	}
	s, err := m.topicStore()
	if err != nil {
		return nil, err
	}
	tops, err := s.List()
	if err != nil {
		return nil, topicFailed(err)
	}
	for _, t := range tops {
		if t.Status != topic.StatusOpen {
			continue
		}
		parts := make([]string, 0, len(t.Participants))
		for _, p := range t.Participants {
			parts = append(parts, p.Session)
		}
		res.Topics = append(res.Topics, SnapshotTopic{ID: t.ID, Title: t.Title, PM: t.Lead, Participants: parts})
	}
	res.ElapsedMS = time.Since(start).Milliseconds()
	return res, nil
}

// inboxCount counts the messages waiting in a session folder's inbox; a half-written (dot) file does not count.
func inboxCount(dir string) int {
	entries, err := os.ReadDir(filepath.Join(dir, inboxDir))
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			n++
		}
	}
	return n
}
