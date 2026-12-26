package session

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/service"
	"barelyworkingcode/operator/internal/topic"
)

const (
	summaryInterface = "summary/1"
	summaryFile      = "summary.json"
)

// The states of a topic's summary, in the order topic.summary checks them.
const (
	summaryOff  = "off"  // the topic's project has summaries off
	summaryNone = "none" // this node has no summary/1
	summaryDown = "down" // this call's service call failed
	summaryOK   = "ok"
)

// noteLines are the notes of a lead that op logs as events, each with its fixed summary line.
var noteLines = map[string]string{"merged": "Merged.", "testflight": "On TestFlight."}

type TopicSummaryParams struct {
	ID   string `json:"id"`
	Redo bool   `json:"redo,omitempty"`
}

type TopicSummaryResult struct {
	State string        `json:"state"`
	Lines []SummaryLine `json:"lines"`
}

// SummaryLine is one line of a topic's summary. N is a row number of the topic's log.
type SummaryLine struct {
	N    int    `json:"n"`
	From string `json:"from,omitempty"` // the message's sender; empty on a fixed line
	Text string `json:"text"`           // empty while the line is not made
}

// summarizer makes the lines. Its mutex covers a whole call, so two readers never pay for the same line.
type summarizer struct {
	mu     sync.Mutex
	engine *service.Engine
}

// SetSummarizer gives topic.summary the node's service engine. It is called once, before Register.
func (m *Manager) SetSummarizer(e *service.Engine) { m.summary.engine = e }

func (m *Manager) topicSummary(ctx context.Context, req serve.Request) (any, error) {
	var p TopicSummaryParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" {
		return nil, badParams(`topic.summary params are {"id", "redo"}`)
	}
	s, err := m.topicStore()
	if err != nil {
		return nil, err
	}
	m.summary.mu.Lock()
	defer m.summary.mu.Unlock()
	rec, err := s.Get(p.ID)
	if errors.Is(err, topic.ErrNotFound) {
		return nil, noTopic(p.ID)
	}
	if err != nil {
		return nil, topicFailed(err)
	}
	path := filepath.Join(m.stateDir(), "topics", rec.ID, summaryFile)
	if p.Redo {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, topicFailed(err)
		}
	}
	res := TopicSummaryResult{Lines: []SummaryLine{}}
	projects, err := project.Load(m.stateDir())
	if err != nil {
		return nil, projectErr(err)
	}
	if proj, ok := projects.Find(rec.Project); ok && proj.NoSummary {
		res.State = summaryOff
		return res, nil
	}
	if _, ok, err := service.NewStore(m.stateDir()).Find(summaryInterface); err != nil {
		return nil, failed(err)
	} else if !ok {
		res.State = summaryNone
		return res, nil
	}
	made := map[int]string{}
	if err := readJSON(path, &made); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, topicFailed(err)
	}
	res.State = summaryOK
	missing, report, last := -1, "", 0
	rows, err := topic.OpenLog(m.stateDir()).Read(rec.ID, 0, math.MaxInt)
	if err != nil {
		return nil, topicFailed(err)
	}
	for _, ln := range rows {
		last = ln.N
		if text := noteLines[ln.Event]; text != "" {
			res.Lines = append(res.Lines, SummaryLine{N: ln.N, Text: text})
		}
		if !m.isReport(rec, ln) {
			continue
		}
		if made[ln.N] == "" && missing < 0 {
			missing, report = len(res.Lines), ln.Text
		}
		res.Lines = append(res.Lines, SummaryLine{N: ln.N, From: ln.From, Text: made[ln.N]})
	}
	if missing >= 0 {
		line := &res.Lines[missing]
		input, _ := capBytes(report, service.ChunkBytes)
		out, err := m.summary.engine.RunText(ctx, summaryInterface, input)
		if ctx.Err() != nil {
			return nil, failed(ctx.Err())
		}
		if err != nil {
			m.log(rec.Lead, "topic.summary", "error", "cannot summarize a report of topic "+rec.ID, req.Trace, err)
			res.State = summaryDown
		} else {
			if line.Text = firstTextLine(out); line.Text == "" {
				line.Text = firstTextLine(report)
			}
			made[line.N] = line.Text
			if err := writeJSON(path, made); err != nil {
				return nil, topicFailed(err)
			}
		}
	}
	if rec.WaitingOnOwner || m.leadAsks(rec.Lead) {
		res.Lines = append(res.Lines, SummaryLine{N: last + 1, Text: "Needs your check."})
	}
	return res, nil
}

// isReport is true for a message between the topic's lead and a participant, either way. A message with no text, only
// images, has nothing to summarize.
func (m *Manager) isReport(rec topic.Record, ln topic.Line) bool {
	lead := func(v string) bool { return v == rec.Lead || v == m.nodeName()+"/"+rec.Lead }
	worker := ln.From
	if lead(ln.From) {
		worker = ln.ToSession
	}
	return ln.Kind == "message" && (lead(ln.From) || lead(ln.ToSession)) && !lead(worker) && strings.TrimSpace(ln.Text) != "" &&
		slices.ContainsFunc(rec.Participants, func(p topic.Participant) bool { return p.Session == worker })
}

// leadAsks is true while the lead, a session of this node, has an open question.
func (m *Manager) leadAsks(lead string) bool {
	rec, _, err := m.Lookup(lead)
	return err == nil && len(rec.Pending()) > 0
}

// firstTextLine is the first line of s that holds text, trimmed, or "".
func firstTextLine(s string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(first)
}

// logLeadNote logs a lead's note of a merge or an upload in its topic.
func (m *Manager) logLeadNote(rec *Record, note string) {
	lead := rec.Meta().LeadOf
	if lead == "" || noteLines[note] == "" {
		return
	}
	m.appendLog(lead, topic.Line{Kind: "event", Session: m.nodeName() + "/" + rec.Name(), Event: note}, rec.Name())
}
