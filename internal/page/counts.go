package page

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/protocol"
)

const (
	countsFile = "counts.json"
	countsDays = 90 // days a row is kept, today included
)

// countNames are the only names a client may count.
var countNames = map[string]bool{
	"screen.pulse": true, "screen.workspace": true, "screen.triage": true, "screen.mesh": true,
	"open.session": true, "report": true, "search": true, "capture": true,
	"screen.nodes": true, "screen.review": true, "screen.thread": true, "screen.inspector": true, "screen.post": true,
	"screen.activity": true, "screen.mockup": true, "screen.posting": true, "screen.terminal": true,
}

var countsMu sync.Mutex

type CountRow struct {
	Day    string `json:"day"` // 2026-12-24, the node's own zone
	Client string `json:"client"`
	Name   string `json:"name"`
	N      int    `json:"n"`
}

type CountsResult struct {
	Counts []CountRow `json:"counts"` // never null
}

// ReadCounts returns the rows of the last days days, today included; a missing file is no rows.
func ReadCounts(stateDir string, days int, now time.Time) (CountsResult, error) {
	res := CountsResult{Counts: []CountRow{}}
	path := filepath.Join(stateDir, countsFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	var file CountsResult
	if err := json.Unmarshal(b, &file); err != nil {
		return res, fmt.Errorf("read %s: %w", path, err)
	}
	first := now.AddDate(0, 0, 1-min(days, countsDays)).Format(time.DateOnly)
	for _, row := range file.Counts {
		if row.Day >= first {
			res.Counts = append(res.Counts, row)
		}
	}
	return res, nil
}

func addCount(stateDir, client, name string, now time.Time) error {
	countsMu.Lock()
	defer countsMu.Unlock()
	res, err := ReadCounts(stateDir, countsDays, now)
	if err != nil {
		return err
	}
	day := now.Format(time.DateOnly)
	i := slices.IndexFunc(res.Counts, func(r CountRow) bool { return r.Day == day && r.Client == client && r.Name == name })
	if i < 0 {
		i = len(res.Counts)
		res.Counts = append(res.Counts, CountRow{Day: day, Client: client, Name: name})
	}
	res.Counts[i].N++
	return atomicfile.WriteJSON(filepath.Join(stateDir, countsFile), res, 0o600)
}

// countFrame answers the page-local count frame: one more use of a named screen or feature today.
func (r *relay) countFrame(req request) {
	var p struct{ Client, Name string }
	if json.Unmarshal(req.Params, &p) != nil || (p.Client != "web" && p.Client != "ios") || !countNames[p.Name] {
		r.fail(req.ID, protocol.CodeBadParams, `count params are {"client": "web" or "ios", "name": "<a listed name>"}`, "")
		return
	}
	if err := addCount(r.svc.opts.StateDir, p.Client, p.Name, r.svc.now()); err != nil {
		r.fail(req.ID, protocol.CodeFailed, "the count was not saved", "run: op page counts")
		return
	}
	r.reply(answer{ID: req.ID, Result: json.RawMessage("{}")})
}
