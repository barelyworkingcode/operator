package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

type Waiting = protocol.Waiting

const (
	noticeCarrier = "monitor"
	roleMonitor   = "monitor"
	noticeIntro   = "From op, the node's own monitor, not from an agent. This is information; it asks nothing of you."

	NoticeIdle      = "idle"
	NoticeFinished  = "finished"
	NoticeQuestion  = "question"
	NoticeWake      = "wake"
	NoticeGoals     = "goals"
	NoticeRestarted = "restarted"
	NoticeRecovered = "recovered"
	NoticeApproval  = "approval"
	NoticeWait      = "wait"

	waitWhatRunes = 80
	minWatchTime  = time.Second
	watchFile     = "watch.json"
)

// watchConfig is ~/.op/watch.json. A missing file gives the defaults.
type watchConfig struct {
	IdleNotice    time.Duration
	WaitMax       time.Duration
	FinishedGrace time.Duration
	Tick          time.Duration
	GoalRemind    time.Duration
	NoticesTarget string
}

func defaultWatchConfig() watchConfig {
	return watchConfig{
		IdleNotice: 30 * time.Minute, WaitMax: 4 * time.Hour,
		FinishedGrace: time.Minute, Tick: time.Minute,
		GoalRemind: 20 * time.Minute,
	}
}

// loadWatchConfig's error names the key at fault and the file.
func loadWatchConfig(stateDir string) (watchConfig, error) {
	cfg := defaultWatchConfig()
	path := filepath.Join(stateDir, watchFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("read %s: %w", path, err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return cfg, fmt.Errorf("%s is not a JSON object of durations: %v", path, err)
	}
	fields := map[string]*time.Duration{
		"idle_notice": &cfg.IdleNotice, "wait_max": &cfg.WaitMax, "finished_grace": &cfg.FinishedGrace, "tick": &cfg.Tick,
		"goal_remind": &cfg.GoalRemind,
		// accepted, no effect: the notices they tuned were removed
		"stall_notice": new(time.Duration), "cache_notice_default": new(time.Duration), "keepwarm_min_interval": new(time.Duration),
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		dst, ok := fields[k]
		if k == "keepwarm" || k == "notices_target" {
			ok = true
		}
		if !ok {
			return cfg, fmt.Errorf("%s: unknown key %q", path, k)
		}
		if k == "notices_target" {
			var s *string
			if err := json.Unmarshal(raw[k], &s); err != nil || s == nil {
				return cfg, fmt.Errorf("%s: notices_target must be a session name string", path)
			}
			cfg.NoticesTarget = *s
			continue
		}
		if k == "keepwarm" {
			var ignored bool // accepted, no effect
			if err := json.Unmarshal(raw[k], &ignored); err != nil {
				return cfg, fmt.Errorf("%s: keepwarm must be true or false", path)
			}
			continue
		}
		var s string
		if err := json.Unmarshal(raw[k], &s); err != nil {
			return cfg, fmt.Errorf("%s: %s must be a duration string such as \"30m\"", path, k)
		}
		d, err := time.ParseDuration(s)
		if err != nil || d < minWatchTime {
			return cfg, fmt.Errorf("%s: %s is %q; pass a duration of 1s or more, such as \"30m\"", path, k, s)
		}
		*dst = d
	}
	return cfg, nil
}

// CheckWatchConfig reports a bad watch.json in the state folder, so a node can refuse to start on it.
func CheckWatchConfig(stateDir string) error {
	_, err := loadWatchConfig(stateDir)
	return err
}

func (m *Manager) stateDir() string { return filepath.Dir(m.root) }

// noticeState is what the scheduler keeps in memory: the ready-time processes of each harness and
// the last config error it logged.
type noticeState struct {
	mu      sync.Mutex
	helpers map[string]helperSet
	cfgErr  string
	watch   watchCache

	crashed   []crashedSession
	peers     PeerSource
	downSince map[string]time.Time
	// remote holds, per "node/name" of a peer's session, the idle start each notice was sent for.
	// It lives in memory: a node restart may repeat a notice for a stretch still running.
	remote map[string]protocol.Noticed
	// runs holds, per local session, the idle stretch a background run was seen in; wokeAt is the last wake tick.
	runs   map[string]runSeen
	wokeAt time.Time
	// shown holds, per local session, the run its ps row carries.
	shown map[string]runShown

	goalNoticedSince    time.Time
	goalReadErr         string
	goalResumeAttempts  []time.Time
	goalResumeTurns     int
	goalResumeCappedFor time.Time

	chiefRecoveredAt time.Time
}

// helperSet is the descendants a harness had when it was first seen idle: its own helpers, such as MCP servers.
type helperSet struct {
	pid  int
	pids map[int]bool
}

type WaitingParams struct {
	DurationMS int64  `json:"duration_ms,omitempty"`
	What       string `json:"what,omitempty"`
	Clear      bool   `json:"clear,omitempty"`
}

type WaitingResult struct {
	Name  string     `json:"name"`
	Until *time.Time `json:"until,omitempty"`
	What  string     `json:"what,omitempty"`
}

// WaitingBrief is the wire shape of a declared wait in ps rows.
type WaitingBrief struct {
	Until time.Time  `json:"until"` // may have passed: the wait is overdue then
	What  string     `json:"what"`  // agent text
	Since *time.Time `json:"since,omitempty"`
}

// activeWait is the declared wait that still stands: it ends with the first turn that ends after the idle stretch it was made for.
// The +1 is the turn that declared the wait: it ends first, the next one ends the wait.
func activeWait(meta Meta, st Status) *Waiting {
	if meta.Waiting == nil || st.Turns > meta.Waiting.Turns+1 {
		return nil
	}
	return meta.Waiting
}

func waitingOf(meta Meta, st Status) *WaitingBrief {
	w := activeWait(meta, st)
	if w == nil {
		return nil
	}
	b := &WaitingBrief{Until: w.Until, What: w.What}
	if !w.Since.IsZero() {
		since := w.Since
		b.Since = &since
	}
	return b
}

func (m *Manager) setWaiting(_ context.Context, req serve.Request) (any, error) {
	var p WaitingParams
	if err := json.Unmarshal(req.Params, &p); err != nil || (!p.Clear && (p.DurationMS <= 0 || strings.TrimSpace(p.What) == "")) {
		return nil, badParams(`waiting.set params are {"duration_ms", "what"}, or {"clear": true}`)
	}
	if req.Caller.Carrier == protocol.CarrierTailnet {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "a wait is set on the session that runs the command, on its own node", Hint: "run op waiting inside the session"}
	}
	rec, err := m.selfRecord(req)
	if err != nil {
		return nil, err
	}
	if p.Clear {
		if err := rec.updateMeta(func(mt *Meta) { mt.Waiting = nil }); err != nil {
			return nil, failed(err)
		}
		rec.announce(changeStatus)
		return WaitingResult{Name: rec.Name()}, nil
	}
	cfg, err := loadWatchConfig(m.stateDir())
	if err != nil {
		return nil, badParams("%v", err)
	}
	d := time.Duration(p.DurationMS) * time.Millisecond
	switch {
	case d < minWatchTime:
		return nil, badParams("a wait is 1s or more")
	case d > cfg.WaitMax:
		return nil, &protocol.Error{
			Code: protocol.CodeBadParams, Message: fmt.Sprintf("a wait is at most %s, the wait_max setting", cfg.WaitMax),
			Hint: "pass a shorter duration, or raise wait_max in " + filepath.Join(m.stateDir(), watchFile),
		}
	}
	now := time.Now().UTC()
	w := &Waiting{Until: now.Add(d), What: firstLine(p.What, waitWhatRunes), Turns: rec.Status().Turns, Since: now}
	if err := rec.updateMeta(func(mt *Meta) { mt.Waiting = w }); err != nil {
		return nil, failed(err)
	}
	rec.announce(changeStatus)
	m.log(rec.Name(), "session.waiting", "info", fmt.Sprintf("session %s waits until %s", rec.Name(), w.Until.Format(time.RFC3339)), req.Trace, nil)
	return WaitingResult{Name: rec.Name(), Until: &w.Until, What: w.What}, nil
}

// sendMarking is send, plus the finished mark: a local session that sends the chief a text that
// starts with DONE or PARKED has reported.
func (m *Manager) sendMarking(ctx context.Context, req serve.Request) (any, error) {
	res, err := m.send(ctx, req)
	if err != nil {
		return res, err
	}
	m.markReported(req)
	return res, nil
}

func (m *Manager) markReported(req serve.Request) {
	if req.Caller.Session == "" || req.Caller.Carrier == protocol.CarrierTailnet {
		return
	}
	var p SendParams
	if json.Unmarshal(req.Params, &p) != nil {
		return
	}
	word := ""
	for _, w := range []string{"DONE", "PARKED"} {
		if strings.HasPrefix(strings.TrimLeft(p.Text, " \t\r\n"), w+" ") {
			word = w
		}
	}
	if word == "" {
		return
	}
	target, _, err := m.resolveTarget(req.Caller, p.Name, p.Topic)
	if err != nil || target.Meta().Role != SessionRoleChief {
		return
	}
	sender, _, err := m.Lookup(req.Caller.Session)
	if err != nil || sender.Name() == target.Name() || claimRefused(req.Caller, sender, "report") != nil {
		return
	}
	received := sender.Status().Received
	if err := sender.updateMeta(func(mt *Meta) { mt.Reported, mt.ReportedReceived = word, received }); err != nil {
		m.log(sender.Name(), "session.reported", "error", "cannot record the report of "+sender.Name(), req.Trace, err)
	}
}

// reportedMark is the mark the session's last report left, unless a message has started a turn since.
func reportedMark(meta Meta, st Status) string {
	if meta.Reported == "" || meta.ReportedReceived != st.Received {
		return ""
	}
	return meta.Reported
}

// noticesTo is where a sweep notice for the root chief goes: the notices_target session while its harness runs, else the chief.
func (m *Manager) noticesTo(chief string) string {
	cfg, err := m.watchConfig()
	if err != nil || cfg.NoticesTarget == "" {
		return chief
	}
	rec, run, err := m.Lookup(cfg.NoticesTarget)
	if err != nil || run == nil {
		return chief
	}
	return rec.Name()
}

func (m *Manager) sendRestartedNotice(name string) {
	lines := []string{fmt.Sprintf("node restarted on build %s (%s)", buildinfo.Version, buildinfo.Commit)}
	goals, err := m.loadActiveGoals()
	if err != nil {
		m.log(name, "session.notice", "error", "cannot read active goals for restarted notice", "", err)
	} else if len(goals) > 0 {
		lines = append(lines, formatGoalLines(goals)...)
	}
	if _, _, err := m.noticeTarget(name, NoticeRestarted, strings.Join(lines, "\n")); err != nil {
		m.log(name, "session.notice", "error", "cannot send the restarted notice to "+name, "", err)
	}
}

// NoticeApproval notifies a live root chief once when the owner answers its approval request.
func (m *Manager) NoticeApproval(askID, sessionName, method, command, answer string) {
	if askID == "" || sessionName == "" {
		return
	}
	var decision string
	switch answer {
	case "yes":
		decision = "allow"
	case "no":
		decision = "deny"
	default:
		return
	}
	// Allowing live restart wakes the restart flow immediately; suppress the approval notice so busyRefusal does not trip.
	if answer == "yes" && method == "owner.allow" && command == "op node restart --live" {
		return
	}
	rec, run, err := m.Lookup(sessionName)
	if err != nil || run == nil || !isRootChief(rec.Meta()) || isTerminalSession(rec) {
		return
	}
	body := fmt.Sprintf("approval %s: %s (command: %s)", askID, decision, strconv.Quote(firstLine(command, 200)))
	target := rec.Name()
	go func() {
		if _, _, err := m.noticeTarget(target, NoticeApproval, body); err != nil {
			m.log(target, "session.notice", "error", "cannot send the approval notice to "+target, "", err)
		}
	}()
}

// noticeTarget returns the notice's message id and whether it was queued behind an attached session.
func (m *Manager) noticeTarget(target, kind, body string) (string, bool, error) {
	rec, run, err := m.lookupTarget(target)
	if err != nil {
		return "", false, err
	}
	if run == nil {
		return "", false, fmt.Errorf("the chief %s has no running harness", rec.Name())
	}
	trace := telemetry.NewTrace()
	msg, err := rec.enqueue("notice: "+kind+"\n"+body, nil, protocol.Caller{Carrier: noticeCarrier, Role: roleMonitor}, trace)
	if err != nil {
		return "", false, err
	}
	receipt, err := run.Deliver(context.Background(), msg)
	queued := errors.Is(err, ErrAttached)
	if err != nil && !queued {
		return "", false, err
	}
	m.log(rec.Name(), "session.notice", "info", fmt.Sprintf("notice %s sent to %s", kind, rec.Name()), trace, nil)
	if queued {
		return msg.ID, true, nil
	}
	return receipt.ID, false, nil
}

// wrapNotice is the chief's view of a notice. The body is the node's own text.
func wrapNotice(m Message) string {
	suffix := DrawSuffix(m.Text)
	tag := "op-notice-" + suffix
	var b strings.Builder
	fmt.Fprintf(&b, "<%s from=%q role=%q", tag, "op", roleMonitor)
	b.WriteString(">\n" + noticeIntro + "\n" + m.Text)
	if !strings.HasSuffix(m.Text, "\n") {
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "</%s>", tag)
	return b.String()
}

// watchCache is watch.json as last loaded, keyed by what os.Stat said of it then.
type watchCache struct {
	set, exists bool
	mod         time.Time
	size        int64
	cfg         watchConfig
	err         error
}

// watchConfig loads watch.json only when it appeared, disappeared or changed since the last load.
func (m *Manager) watchConfig() (watchConfig, error) {
	fi, err := os.Stat(filepath.Join(m.stateDir(), watchFile))
	exists := err == nil
	m.notices.mu.Lock()
	defer m.notices.mu.Unlock()
	c := &m.notices.watch
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		if c.set && c.exists == exists && (!exists || (fi.ModTime().Equal(c.mod) && fi.Size() == c.size)) {
			return c.cfg, c.err
		}
	}
	cfg, lerr := loadWatchConfig(m.stateDir())
	*c = watchCache{set: true, exists: exists, cfg: cfg, err: lerr}
	if exists {
		c.mod, c.size = fi.ModTime(), fi.Size()
	}
	return cfg, lerr
}

// watchPass is one second of the node's watch. It stats watch.json every pass, so an edit takes
// effect at once, and ticks when `tick` has passed since last. The wake runs on every node; the
// notices need a live chief. A bad watch.json stops both.
func (m *Manager) watchPass(ctx context.Context, last *time.Time) {
	cfg, err := m.watchConfig()
	now := time.Now()
	if err != nil {
		m.logWatchConfigOnce("no notices or wake", err)
	} else if m.wakeDue(now, cfg.Tick) {
		m.wakeTick(now)
	}
	m.mu.Lock()
	chief := m.liveChiefLocked()
	m.mu.Unlock()
	if chief == nil {
		if err == nil && now.Sub(*last) >= cfg.Tick {
			*last = now
			m.goalAutoResume(ctx, now)
		}
		return
	}
	if chief.Status().State == Stalled {
		m.recoverStalledChief(ctx, chief, now)
	}
	m.flushWake()
	every := defaultWatchConfig().Tick
	if err == nil {
		every = cfg.Tick
	}
	if now.Sub(*last) >= every {
		*last = now
		if err == nil {
			m.watchTick(now, cfg)
		}
	}
}

type noticeLine struct {
	rec   *Record // nil for a session on a peer node
	since time.Time
	text  string
	key   string // "node/name" of a peer's session
}

// watchTick fires the idle and finished notices that are due at now. A session is
// skipped unless it is idle with no open question, no declared wait and no new child; a notice
// is marked sent in meta.json only once it is delivered.
func (m *Manager) watchTick(now time.Time, cfg watchConfig) {
	m.mu.Lock()
	chief := m.liveChiefLocked()
	m.mu.Unlock()
	if chief == nil {
		return
	}
	m.notices.mu.Lock()
	m.notices.cfgErr = ""
	m.notices.mu.Unlock()
	m.clearGoalResumeIfProgressed(chief.Status().Turns)
	m.goalRemindTick(chief, cfg, now)
	recs, err := m.List()
	if err != nil {
		return
	}
	var table map[int]int
	var tableOK, tableRead bool
	due := map[string][]noticeLine{}
	for _, rec := range recs {
		meta, st := rec.Meta(), rec.Status()
		if isRootChief(meta) || isTerminalSession(rec) || st.State != Idle || len(rec.Pending()) > 0 {
			continue
		}
		if meta.Waiting != nil && activeWait(meta, st) == nil {
			_ = rec.updateMeta(func(mt *Meta) { mt.Waiting = nil })
			meta.Waiting = nil
		}
		if w := meta.Waiting; w != nil && w.Until.After(now) {
			continue
		}
		if meta.Reported != "" && reportedMark(meta, st) == "" {
			_ = rec.updateMeta(func(mt *Meta) { mt.Reported, mt.ReportedReceived = "", 0 })
		}
		if st.PID > 1 {
			if !tableRead {
				table, tableOK = processTable()
				tableRead = true
			}
			if tableOK && m.newChildRuns(rec.Name(), st.PID, table) {
				continue
			}
		}
		for _, l := range dueNotices(rec, meta, st, cfg, now) {
			due[l.kind] = append(due[l.kind], l.noticeLine)
		}
	}
	peers := m.peerViews()
	for _, l := range m.dueRemoteNotices(cfg, now, peers) {
		due[l.kind] = append(due[l.kind], l.noticeLine)
	}
	for _, kind := range []string{NoticeIdle, NoticeFinished} {
		m.sendDue(kind, due[kind])
	}
}

type kindLine struct {
	noticeLine
	kind string
}

func dueNotices(rec *Record, meta Meta, st Status, cfg watchConfig, now time.Time) []kindLine {
	var out []kindLine
	since := st.Since
	name := "local/" + rec.Name()
	idleFor := now.Sub(since).Truncate(time.Second)
	stretch := since.UTC().Format(time.RFC3339)
	if word := reportedMark(meta, st); word != "" {
		if !now.Before(since.Add(cfg.FinishedGrace)) && !meta.Noticed.FinishedAt.Equal(since) {
			out = append(out, kindLine{noticeLine{rec: rec, since: since, text: fmt.Sprintf("%s reported %s, then went idle at %s", name, word, stretch)}, NoticeFinished})
		}
	} else {
		after := cfg.IdleNotice
		if meta.IdleNotice != nil {
			after = *meta.IdleNotice
		}
		if !now.Before(since.Add(after)) && !meta.Noticed.IdleAt.Equal(since) {
			line := fmt.Sprintf("%s idle for %s since %s", name, idleFor, stretch)
			if w := meta.Waiting; w != nil {
				line += fmt.Sprintf("; its declared wait ended at %s (agent text, quoted: %s)", w.Until.Format(time.RFC3339), strconv.Quote(firstLine(w.What, waitWhatRunes)))
			}
			out = append(out, kindLine{noticeLine{rec: rec, since: since, text: line}, NoticeIdle})
		}
	}
	return out
}

func cacheTier(st Status) string {
	if st.Cache == nil || st.Cache.At.IsZero() || tierTTL(st.Cache.Tier) == 0 {
		return ""
	}
	return st.Cache.Tier
}

func (m *Manager) sendDue(kind string, lines []noticeLine) {
	if len(lines) == 0 {
		return
	}
	groups := map[string][]noticeLine{}
	for _, l := range lines {
		c := protocol.Caller{Role: protocol.RoleWorker, Node: "local"}
		if l.rec != nil {
			c.Session = l.rec.Name()
		} else {
			c.Node, c.Session, _ = strings.Cut(l.key, "/")
			c.Carrier = protocol.CarrierTailnet
		}
		rec, _, err := m.resolveTarget(c, ChiefAlias, "")
		if err != nil {
			m.log("", "session.notice", "error", "cannot resolve notice recipient", "", err)
			continue
		}
		name := rec.Name()
		if to := m.noticesTo(name); kind == NoticeIdle && isRootChief(rec.Meta()) && (l.rec == nil || l.rec.Name() != to) {
			name = to
		}
		groups[name] = append(groups[name], l)
	}
	for target, group := range groups {
		m.sendDueTarget(target, kind, group)
	}
}

func (m *Manager) sendDueTarget(target, kind string, lines []noticeLine) {
	texts := make([]string, len(lines))
	for i, l := range lines {
		texts[i] = l.text
	}
	if _, _, err := m.noticeTarget(target, kind, strings.Join(texts, "\n")); err != nil {
		m.log("", "session.notice", "error", fmt.Sprintf("cannot send the %s notice for %d sessions", kind, len(lines)), "", err)
		return
	}
	for _, l := range lines {
		if l.rec == nil {
			m.markRemoteNoticed(kind, l)
			continue
		}
		err := l.rec.updateMeta(func(mt *Meta) {
			switch kind {
			case NoticeIdle:
				mt.Noticed.IdleAt = l.since
			case NoticeFinished:
				mt.Noticed.FinishedAt = l.since
			}
		})
		if err != nil {
			m.log(l.rec.Name(), "session.notice", "error", "cannot record the "+kind+" notice of "+l.rec.Name(), "", err)
		}
	}
}

// newChildRuns is true when a process runs under the harness that was not there when the session
// was first seen idle. That first set is the harness's own helpers.
func (m *Manager) newChildRuns(name string, pid int, table map[int]int) bool {
	now := descendants(table, pid)
	m.notices.mu.Lock()
	defer m.notices.mu.Unlock()
	h, ok := m.notices.helpers[name]
	if !ok || h.pid != pid {
		if m.notices.helpers == nil {
			m.notices.helpers = map[string]helperSet{}
		}
		m.notices.helpers[name] = helperSet{pid: pid, pids: now}
		return false
	}
	for p := range now {
		if !h.pids[p] {
			return true
		}
	}
	return false
}

// helperPids is the set newChildRuns took when the session was first seen idle.
func (m *Manager) helperPids(name string) map[int]bool {
	m.notices.mu.Lock()
	defer m.notices.mu.Unlock()
	return m.notices.helpers[name].pids
}

// descendants is every process under root in table.
func descendants(table map[int]int, root int) map[int]bool {
	kids := map[int][]int{}
	for pid, ppid := range table {
		kids[ppid] = append(kids[ppid], pid)
	}
	out := map[int]bool{}
	queue := []int{root}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, k := range kids[p] {
			if !out[k] {
				out[k] = true
				queue = append(queue, k)
			}
		}
	}
	return out
}

// dueRemoteNotices is dueNotices for the sessions on peer nodes, read from the peers' ps rows. A peer
// row shows no running child, so only the question, the declared wait and the idle clock count.
// A peer that does not answer yields nothing: its sessions are not known and are not idle.
func (m *Manager) dueRemoteNotices(cfg watchConfig, now time.Time, peers []PeerView) []kindLine {
	var out []kindLine
	live, answered := map[string]bool{}, map[string]bool{}
	for _, p := range peers {
		if !p.Reachable {
			continue
		}
		answered[p.Node] = true
		for _, r := range p.Sessions {
			if r.Role == SessionRoleChief || r.Terminal || r.State != Idle || r.PendingQuestions > 0 || (r.Waiting != nil && r.Waiting.Until.After(now)) {
				continue
			}
			key := p.Node + "/" + r.Name
			live[key] = true
			m.notices.mu.Lock()
			done := m.notices.remote[key]
			m.notices.mu.Unlock()
			stretch := r.Since.UTC().Format(time.RFC3339)
			if r.Reported == "" {
				after := cfg.IdleNotice
				if r.IdleNotice != nil {
					after = *r.IdleNotice
				}
				if !now.Before(r.Since.Add(after)) && !done.IdleAt.Equal(r.Since) {
					line := fmt.Sprintf("%s idle for %s since %s", key, now.Sub(r.Since).Truncate(time.Second), stretch)
					out = append(out, kindLine{noticeLine{since: r.Since, text: line, key: key}, NoticeIdle})
				}
			}
		}
	}
	m.notices.mu.Lock()
	for key := range m.notices.remote {
		if node, _, _ := strings.Cut(key, "/"); answered[node] && !live[key] {
			delete(m.notices.remote, key) // gone or active again; an unreachable peer keeps its marks
		}
	}
	m.notices.mu.Unlock()
	return out
}

// peerViews reads the peers' sessions once for a tick; nil on a node with no peer source.
func (m *Manager) peerViews() []PeerView {
	m.notices.mu.Lock()
	src := m.notices.peers
	m.notices.mu.Unlock()
	if src == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), digestWithin)
	defer cancel()
	return src.PeerSessions(ctx)
}

func (m *Manager) markRemoteNoticed(kind string, l noticeLine) {
	m.notices.mu.Lock()
	defer m.notices.mu.Unlock()
	if m.notices.remote == nil {
		m.notices.remote = map[string]protocol.Noticed{}
	}
	n := m.notices.remote[l.key]
	switch kind {
	case NoticeIdle:
		n.IdleAt = l.since
	}
	m.notices.remote[l.key] = n
}
