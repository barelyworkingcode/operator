package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/topic"
)

const (
	DefaultTranscriptEntries = 200
	MaxTranscriptEntries     = 1000
	maxSubagentSummaryBytes  = 64 << 10
	subagentLastToolRunes    = 120
	terminalSender           = "terminal"
	roleUnverified           = "unverified" // an echo with no wrapper: the node cannot say who sent it
)

type TranscriptParams struct {
	Name          string `json:"name"`
	After         int    `json:"after"`
	Before        int    `json:"before"`
	Limit         int    `json:"limit"`
	Call          *int   `json:"call"`
	Raw           bool   `json:"raw"` // add Raw to each wrapped user entry; the page asks for it
	FoldSubagents bool   `json:"fold_subagents,omitempty"`
	Parent        string `json:"parent,omitempty"`
}

// SubagentSummary is the folded metadata for one subagent tool call.
type SubagentSummary struct {
	Type       string `json:"type,omitempty"`
	Calls      int    `json:"calls"`                 // direct child tool entries (e.Parent == id)
	TotalCalls int    `json:"total_calls,omitempty"` // all descendant tool entries when > Calls
	Entries    int    `json:"entries"`               // direct child entries (e.Parent == id)
	Bytes      int    `json:"bytes"`                 // UTF-8 byte sum of direct child assistant Text
	Running    bool   `json:"running,omitempty"`
	Last       int    `json:"last,omitempty"`        // highest global N across all descendants (direct or nested)
	LastTool   string `json:"last_tool,omitempty"`   // newest tool entry line (<=120 runes) in subtree
	LastToolN  int    `json:"last_tool_n,omitempty"` // global N of LastTool
}

// CallFields are the four fields a call answer adds to its entry.
type CallFields struct {
	Input   string `json:"input"`
	Output  string `json:"output"`
	Failed  bool   `json:"failed"`
	Pending bool   `json:"pending"`
}

// TranscriptEntry is an adapter.Entry with its number in the session's conversation.
type TranscriptEntry struct {
	N int `json:"n"`
	adapter.Entry
	At     string      `json:"at,omitempty"`     // RFC 3339 UTC time the node wrote the journal line; none for a session from before out.times
	Marker *MarkerInfo `json:"marker,omitempty"` // a cancel or cancelled marker only; a slash marker has none
	Raw    string      `json:"raw,omitempty"`    // a wrapped user entry only, when asked: the text as the model got it, wrapper included
	Images []ImageInfo `json:"images,omitempty"` // a user entry only; no path
	Quote  *Quote      `json:"quote,omitempty"`  // a wrapped user entry only, when its wrapper held a quote block with its own suffix
	Re     string      `json:"re,omitempty"`     // a wrapped user entry only, when its wrapper carried a valid re
	Topic  string      `json:"topic,omitempty"`  // a wrapped user entry only, when its wrapper carried a topic id
	Assets []AssetRef  `json:"assets,omitempty"` // no path; the entry's own assets are Entry.Assets
	*CallFields

	line []byte // the journal line of an entry that has assets
	off  int64  // where that line starts
}

type TranscriptResult struct {
	Name       string                     `json:"name"`
	State      State                      `json:"state"`
	Entries    []TranscriptEntry          `json:"entries"`
	First      int                        `json:"first"`
	Last       int                        `json:"last"`
	Total      int                        `json:"total"`
	Folded     bool                       `json:"folded,omitempty"`      // positive marker on fold_subagents: true
	Gap        bool                       `json:"gap,omitempty"`         // after > 0 and >=1 eligible entry > after was dropped by limit/budget
	HasEarlier bool                       `json:"has_earlier,omitempty"` // >=1 eligible entry exists with N < First
	Subagents  map[string]SubagentSummary `json:"subagents,omitempty"`
	Streaming  string                     `json:"streaming,omitempty"` // in-flight assistant text buffered at tail while busy/stalled
}

func (m *Manager) transcript(_ context.Context, req serve.Request) (any, error) {
	var p TranscriptParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" || p.After < 0 || p.Before < 0 {
		return nil, badParams(`transcript params are {"name", "after", "before", "limit", "call", "raw", "fold_subagents", "parent"}`)
	}
	if p.Call != nil && (p.After != 0 || p.Before != 0 || p.Limit != 0 || p.FoldSubagents || p.Parent != "" || *p.Call < 1) {
		return nil, badParams("call is an entry number and excludes after, before, limit, fold_subagents and parent")
	}
	if p.FoldSubagents && p.Parent != "" {
		return nil, badParams("parent and fold_subagents exclude each other")
	}
	if p.Limit == 0 {
		p.Limit = DefaultTranscriptEntries
	}
	if p.Limit < 1 || p.Limit > MaxTranscriptEntries {
		return nil, badParams("limit is 1 to %d", MaxTranscriptEntries)
	}
	rec, _, err := m.Lookup(p.Name)
	if err != nil {
		return nil, err
	}
	// Read before taking x.mu: a state update holds rec.mu and then takes x.mu (turnEntries).
	state := rec.Status().State
	x := &rec.transcript
	x.mu.Lock()
	defer x.mu.Unlock()
	if err := x.catchUp(rec, m.nodeName()); err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) {
			return nil, perr
		}
		return nil, readFailed(rec, err)
	}
	a, track, all := x.a, x.track, x.b.all
	path := filepath.Join(rec.Dir(), outFile)
	total := len(all)
	if p.Call != nil {
		return callAnswer(a, path, all, p, state)
	}

	toolIDs := map[string]bool{}
	for _, e := range all {
		if e.Kind == "tool" && e.ID != "" {
			toolIDs[e.ID] = true
		}
	}

	var eligible []TranscriptEntry
	switch {
	case p.FoldSubagents:
		eligible = make([]TranscriptEntry, 0, len(all))
		for _, e := range all {
			if e.Parent == "" || !toolIDs[e.Parent] {
				eligible = append(eligible, e)
			}
		}
	case p.Parent != "":
		for _, e := range all {
			if e.Parent == p.Parent {
				eligible = append(eligible, e)
			}
		}
		if !toolIDs[p.Parent] && len(eligible) == 0 {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("session %s has no subagent %s", p.Name, p.Parent)}
		}
	default:
		eligible = all
	}

	inRange := rangeEntries(eligible, p.After, p.Before)
	limited := inRange
	if len(limited) > p.Limit {
		limited = limited[len(limited)-p.Limit:]
	}
	// The window is a copy: the entries belong to the session's transcript index.
	limited = slices.Clone(limited)
	if !p.Raw {
		for i := range limited {
			limited[i].Raw = ""
		}
	}

	var subs map[string]SubagentSummary
	subBytes := 0
	if p.FoldSubagents || p.Parent != "" {
		summaries, parentN := buildSubagentSummaries(a, track, all, toolIDs, p.Parent, state)
		subs, subBytes = selectSubagentSummaries(summaries, parentN, limited, p)
	}

	var streaming string
	if p.Before == 0 && p.Parent == "" && (state == Busy || state == Stalled) {
		if st, ok := a.(adapter.StreamingTranscriber); ok {
			if pending := st.PendingText(); pending != "" {
				streaming = cutText(pending, MaxLineBytes)
			}
		}
	}

	entryBudget := max(MaxLinesFrameBytes-subBytes, 0)
	if streaming != "" {
		entryBudget = max(entryBudget-encodedLen(streaming)-len(`,"streaming":`), 0)
	}
	picked := fitEntries(limited, entryBudget)
	res := TranscriptResult{
		Name:      p.Name,
		State:     state,
		Entries:   picked,
		Total:     total,
		Folded:    p.FoldSubagents,
		Subagents: subs,
		Streaming: streaming,
	}
	if len(picked) > 0 {
		res.First, res.Last = picked[0].N, picked[len(picked)-1].N
		if p.FoldSubagents || p.Parent != "" {
			res.Gap = p.Before == 0 && p.After > 0 && len(picked) < len(inRange)
			res.HasEarlier = len(eligible) > 0 && eligible[0].N < picked[0].N
		}
	}
	return res, nil
}

// rangeEntries slices eligible (sorted by N ascending) for Before or After.
func rangeEntries(eligible []TranscriptEntry, after, before int) []TranscriptEntry {
	switch {
	case before > 0:
		hi := 0
		for hi < len(eligible) && eligible[hi].N < before {
			hi++
		}
		return eligible[:hi]
	case after > 0:
		lo := 0
		for lo < len(eligible) && eligible[lo].N <= after {
			lo++
		}
		return eligible[lo:]
	default:
		return eligible
	}
}

// buildSubagentSummaries computes direct and recursive subtree stats for every subagent parent.
func buildSubagentSummaries(a adapter.Adapter, track adapter.SubagentTrack, all []TranscriptEntry, toolIDs map[string]bool, wantParent string, state State) (map[string]SubagentSummary, map[string]int) {
	summaries := map[string]SubagentSummary{}
	parentN := map[string]int{}
	toolName := map[string]string{}
	for _, e := range all {
		if e.Kind == "tool" && e.ID != "" {
			parentN[e.ID] = e.N
			toolName[e.ID] = e.Tool
			if e.Subagent != "" {
				summaries[e.ID] = SubagentSummary{Type: e.Subagent}
			}
		}
	}
	for _, e := range all {
		if e.Parent == "" {
			continue
		}
		if _, ok := summaries[e.Parent]; !ok {
			if toolIDs[e.Parent] {
				summaries[e.Parent] = SubagentSummary{Type: toolName[e.Parent]}
			} else if e.Parent == wantParent {
				summaries[e.Parent] = SubagentSummary{}
			}
		}
	}
	if len(summaries) == 0 {
		return nil, parentN
	}

	childSubs := map[string][]string{}
	for _, e := range all {
		if e.Parent == "" {
			continue
		}
		s, ok := summaries[e.Parent]
		if !ok {
			continue
		}
		s.Entries++
		if e.N > s.Last {
			s.Last = e.N
		}
		switch e.Kind {
		case "tool":
			s.Calls++
			if e.N > s.LastToolN {
				s.LastToolN = e.N
				s.LastTool = cutEntryRunes(e.Text, subagentLastToolRunes)
			}
			if e.ID != "" {
				if _, isSub := summaries[e.ID]; isSub {
					childSubs[e.Parent] = append(childSubs[e.Parent], e.ID)
				}
			}
		case "assistant":
			s.Bytes += len(e.Text)
		}
		summaries[e.Parent] = s
	}

	// Propagate recursive subtree stats bottom-up, guarded against cycles.
	type subTotals struct {
		totalCalls int
		last       int
		lastTool   string
		lastToolN  int
	}
	done := map[string]subTotals{}
	visiting := map[string]bool{}
	var walk func(id string) subTotals
	walk = func(id string) subTotals {
		if t, ok := done[id]; ok {
			return t
		}
		s := summaries[id]
		t := subTotals{
			totalCalls: s.Calls,
			last:       s.Last,
			lastTool:   s.LastTool,
			lastToolN:  s.LastToolN,
		}
		visiting[id] = true
		for _, cid := range childSubs[id] {
			if visiting[cid] {
				continue
			}
			ct := walk(cid)
			t.totalCalls += ct.totalCalls
			if ct.last > t.last {
				t.last = ct.last
			}
			if ct.lastToolN > t.lastToolN {
				t.lastToolN = ct.lastToolN
				t.lastTool = ct.lastTool
			}
		}
		delete(visiting, id)
		if t.totalCalls > s.Calls {
			s.TotalCalls = t.totalCalls
		}
		s.Last = t.last
		s.LastTool = t.lastTool
		s.LastToolN = t.lastToolN
		summaries[id] = s
		done[id] = t
		return t
	}
	for id := range summaries {
		walk(id)
	}

	if track != nil {
		active := state == Busy || state == Stalled
		ended := state == Exited || state == Dead
		running := track.Running(active, ended)
		for id, s := range summaries {
			if running[id] {
				s.Running = true
				summaries[id] = s
			}
		}
	}
	return summaries, parentN
}

// selectSubagentSummaries picks and caps summaries for the response within maxSubagentSummaryBytes.
func selectSubagentSummaries(summaries map[string]SubagentSummary, parentN map[string]int, limited []TranscriptEntry, p TranscriptParams) (map[string]SubagentSummary, int) {
	if len(summaries) == 0 {
		return nil, 0
	}
	inLimited := map[string]bool{}
	for _, e := range limited {
		if e.Kind == "tool" && e.ID != "" {
			inLimited[e.ID] = true
		}
	}

	var candidates []string
	switch {
	case p.FoldSubagents:
		for id := range summaries {
			if inLimited[id] || p.After > 0 {
				candidates = append(candidates, id)
			}
		}
	case p.Parent != "":
		if _, ok := summaries[p.Parent]; ok {
			candidates = append(candidates, p.Parent)
		}
		for id := range inLimited {
			if id == p.Parent {
				continue
			}
			if _, ok := summaries[id]; ok {
				candidates = append(candidates, id)
			}
		}
	}
	if len(candidates) == 0 {
		return nil, 0
	}

	slices.SortFunc(candidates, func(a, b string) int {
		if p.Parent != "" && (a == p.Parent) != (b == p.Parent) {
			if a == p.Parent {
				return -1
			}
			return 1
		}
		if inLimited[a] != inLimited[b] {
			if inLimited[a] {
				return -1
			}
			return 1
		}
		if summaries[a].Running != summaries[b].Running {
			if summaries[a].Running {
				return -1
			}
			return 1
		}
		la, lb := max(summaries[a].Last, parentN[a]), max(summaries[b].Last, parentN[b])
		if la != lb {
			return lb - la
		}
		return strings.Compare(a, b)
	})

	selected := make(map[string]SubagentSummary, len(candidates))
	size := 2 // "{}"
	for _, id := range candidates {
		s := summaries[id]
		kb, _ := json.Marshal(id)
		vb, _ := json.Marshal(s)
		add := len(kb) + 1 + len(vb)
		if len(selected) > 0 {
			add++ // comma
		}
		if size+add > maxSubagentSummaryBytes {
			continue
		}
		selected[id] = s
		size += add
	}
	if len(selected) == 0 {
		return nil, 0
	}
	return selected, size
}

func cutEntryRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// callAnswer is the one entry p.Call, with the call's input and result when the adapter reads them.
func callAnswer(a adapter.Adapter, path string, all []TranscriptEntry, p TranscriptParams, state State) (any, error) {
	n := *p.Call
	if n > len(all) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("entry %d is not a tool call", n)}
	}
	if all[n-1].Kind != "tool" {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("entry %d is not a tool call", n)}
	}
	picked := fitEntries(all[n-1:n], MaxLinesFrameBytes)
	if cr, ok := a.(adapter.CallReader); ok && all[n-1].ID != "" {
		var raw [][]byte
		_, err := eachLine(path, all[n-1].off, func(_ int64, line []byte) error {
			raw = append(raw, bytes.Clone(line))
			return nil
		})
		if err != nil {
			return nil, err
		}
		if d, found := cr.Call(raw, all[n-1].ID); found {
			picked[0].CallFields = &CallFields{
				Input:   cutText(d.Input, MaxLineBytes),
				Output:  cutText(d.Output, MaxLineBytes),
				Failed:  d.Failed,
				Pending: d.Pending,
			}
		}
	}
	return TranscriptResult{Name: p.Name, State: state, Entries: picked, First: n, Last: n, Total: len(all)}, nil
}

// entriesOf turns out.jsonl lines into the session's entries. Every user entry loses the node's
// wrapper; text with none came as typed, from the tool's own terminal or a slash line, and has no proven sender.
func entriesOf(a adapter.Adapter, lines []offLine, node, dir string) []TranscriptEntry {
	b := newEntryBuilder(a, node, dir)
	for _, ol := range lines {
		b.add(ol.off, ol.text)
	}
	return b.all
}

// entryBuilder is entriesOf one line at a time, so a caller can stream the journal. A line is valid only
// during add: an entry keeps a copy of it when it needs one.
type entryBuilder struct {
	t          adapter.Transcriber
	hasEntries bool
	node       string
	times      map[int64]string
	all        []TranscriptEntry
}

func newEntryBuilder(a adapter.Adapter, node, dir string) *entryBuilder {
	t, ok := a.(adapter.Transcriber)
	return &entryBuilder{t: t, hasEntries: ok, node: node, times: readTimes(filepath.Join(dir, timesFile))}
}

func (b *entryBuilder) add(off int64, line []byte) {
	at := b.times[off]
	if info, ok := markerOf(line); ok {
		te := TranscriptEntry{Entry: adapter.Entry{Kind: "marker", Text: info.Command}, At: at, off: off}
		if info.Command == cancelCommand || info.Command == cancelledCommand {
			te.Marker = &info
		}
		b.all = append(b.all, te)
		return
	}
	if !b.hasEntries {
		return
	}
	k := 0
	for _, e := range b.t.Entries(line) {
		te := TranscriptEntry{Entry: e, At: at, off: off}
		if te.Assets = assetRefs(off, &k, e.Assets); te.Assets != nil {
			te.line = bytes.Clone(line)
		}
		if e.Kind == "user" {
			body, from, role, wnode, suffix, re, topicID, wrapped := unwrap(e.Text)
			if wrapped {
				body, te.Images = splitImageLines(body, suffix)
				te.Raw = rawWithoutPaths(e.Text, body)
				body, te.Quote = splitQuoteBlock(body, suffix)
				te.Text, te.From, te.Role, te.Re, te.Topic = body, qualifySender(from, wnode, b.node), role, re, topicID
			} else {
				te.From, te.Role = terminalSender, roleUnverified
			}
		}
		b.all = append(b.all, te)
	}
}

// rawWithoutPaths is the wrapped text with its image lines gone: they carry the node's file path, which no
// entry shows. body is the wrapped body with those lines already taken off.
func rawWithoutPaths(text, body string) string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	return strings.Join(append(append([]string{lines[0], lines[1]}, body), lines[len(lines)-1]), "\n")
}

// markerOf reads the line the node writes before it sends a slash command, or at a cancel.
func markerOf(line []byte) (MarkerInfo, bool) {
	var l markerLine
	if json.Unmarshal(line, &l) != nil || l.Type != markerType {
		return MarkerInfo{}, false
	}
	return l.MarkerInfo, true
}

// qualifySender names the node in a sender the wrapper gives as "operator" or "local/<session>".
// Only a wrapper stamped node="local" is rewritten; a peer's own node name stays.
func qualifySender(from, wrapperNode, node string) string {
	if wrapperNode != "local" {
		return from
	}
	switch {
	case from == "operator":
		return node + "/operator"
	case strings.HasPrefix(from, "local/"):
		return node + from[len("local"):]
	}
	return from
}

// nodeName is the name this node joined the mesh under, else "local". The session package cannot
// import mesh, so it reads the one field it needs.
func (m *Manager) nodeName() string { return nodeNameAt(filepath.Dir(m.root)) }

func nodeNameAt(stateDir string) string {
	b, err := os.ReadFile(filepath.Join(stateDir, "mesh.json"))
	if err != nil {
		return "local"
	}
	var c struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(b, &c) != nil || hosts.ValidName(c.Name) != nil {
		return "local"
	}
	return c.Name
}

// fitEntries cuts each entry's text and keeps the newest whose encoded size stays inside budget,
// preserving each entry's pre-assigned global N.
func fitEntries(entries []TranscriptEntry, budget int) []TranscriptEntry {
	size, from := 0, len(entries)
	cutAt := func(i int) TranscriptEntry {
		e := entries[i]
		e.Text = cutText(e.Text, MaxLineBytes)
		e.Raw = cutText(e.Raw, MaxLineBytes)
		return e
	}
	for from > 0 {
		b, _ := json.Marshal(cutAt(from - 1))
		if size+len(b)+1 > budget {
			break
		}
		size += len(b) + 1
		from--
	}
	out := make([]TranscriptEntry, 0, len(entries)-from)
	for i := from; i < len(entries); i++ {
		out = append(out, cutAt(i))
	}
	return out
}

// readTimes maps a journal line's offset to the time the node wrote it, as RFC 3339 UTC. A missing or
// damaged out.times gives fewer rows, never an error: an entry with no row has no time.
func readTimes(path string) map[int64]string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	times := map[int64]string{}
	for _, row := range strings.Split(string(b), "\n") {
		var off, ms int64
		if n, _ := fmt.Sscanf(row, "%d %d", &off, &ms); n == 2 {
			times[off] = time.UnixMilli(ms).UTC().Format(time.RFC3339)
		}
	}
	return times
}

// stampReplies gives each entry that answers input the topic of that input. Consecutive user entries form
// a burst; the entries after it, up to the next user entry, take topic.Common of the burst. An entry before
// any user entry has none.
func stampReplies(entries []TranscriptEntry) {
	var burst []string
	inBurst := false
	common := ""
	for i := range entries {
		e := &entries[i]
		switch e.Kind {
		case "user":
			if !inBurst {
				burst, inBurst = burst[:0], true
			}
			burst = append(burst, e.Topic)
		case "assistant", "tool", "result", "skill":
			if inBurst {
				common, inBurst = topic.Common(burst), false
			}
			e.Topic = common
		}
	}
}

// transcriptIndex is the entries of out.jsonl read so far, so a transcript call reads only the lines added since.
type transcriptIndex struct {
	mu       sync.Mutex
	node     string                // the node name the entries were built with; a change rebuilds them
	a        adapter.Adapter       // kept so the adapter's open turn and PendingText carry across reads
	b        *entryBuilder         // nil until the first read
	track    adapter.SubagentTrack // nil when the adapter tracks no subagents
	outEnd   int64                 // the byte after the last whole line read from out.jsonl
	timesEnd int64                 // the same for out.times
}

// catchUp reads the whole lines added to out.times and out.jsonl since the last call. The caller holds x.mu.
func (x *transcriptIndex) catchUp(rec *Record, node string) error {
	if x.b == nil || x.node != node {
		a, err := adapterOf(rec)
		if err != nil {
			return err
		}
		t, ok := a.(adapter.Transcriber)
		x.node, x.a, x.outEnd, x.timesEnd, x.track = node, a, 0, 0, nil
		x.b = &entryBuilder{t: t, hasEntries: ok, node: node, times: map[int64]string{}}
		if st, ok := a.(adapter.SubagentTracker); ok {
			x.track = st.NewSubagentTrack()
		}
	}
	// A time row is written before its line, so every whole line read below has its row. A missing or
	// damaged out.times costs only the times.
	x.timesEnd, _ = eachLine(filepath.Join(rec.Dir(), timesFile), x.timesEnd, func(_ int64, row []byte) error {
		var off, ms int64
		if n, _ := fmt.Sscanf(string(row), "%d %d", &off, &ms); n == 2 {
			x.b.times[off] = time.UnixMilli(ms).UTC().Format(time.RFC3339)
		}
		return nil
	})
	from := len(x.b.all)
	end, err := eachLine(filepath.Join(rec.Dir(), outFile), x.outEnd, func(off int64, line []byte) error {
		x.b.add(off, line)
		delete(x.b.times, off)
		if x.track != nil {
			x.track.Add(line)
		}
		return nil
	})
	x.outEnd = end
	for i := from; i < len(x.b.all); i++ {
		x.b.all[i].N = i + 1
	}
	stampReplies(x.b.all)
	return err
}
