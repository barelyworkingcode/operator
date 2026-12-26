package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/topic"
)

// StatusTailnet is what the status listener needs; *mesh.Service satisfies it.
type StatusTailnet interface {
	Listen(port uint16) (net.Listener, error)
	OnReady(func())
	WhoIs(ctx context.Context, remoteAddr string) (peernet.Identity, error)
}

const (
	StatusPort = 7183

	statusConfigFile     = "status.json"
	statusWhoIsTimeout   = 5 * time.Second
	statusHeaderTimeout  = 10 * time.Second
	statusCompletedLimit = 20

	statusSendMaxBytes   = 8192
	statusSendMaxBody    = 16 << 10
	statusSendRateLimit  = 10
	statusSendRateWindow = time.Hour

	statusKeyMaxBytes      = 128
	statusKeyTTL           = 10 * time.Minute
	statusExternalRing     = 50
	statusExternalTTL      = 24 * time.Hour
	statusReplyMaxBytes    = 16384
	statusWaitMaxSeconds   = 180
	statusWaitingMax       = 3
	statusPollSeconds      = 5
	statusBusyRetrySeconds = 10
)

type statusSendReq struct {
	Text string
	Wait time.Duration
	Key  string
}

// statusSendBody is the JSON a send takes on both doors.
type statusSendBody struct {
	Text           *string `json:"text"`
	WaitSeconds    int     `json:"wait_seconds"`
	IdempotencyKey string  `json:"idempotency_key"`
}

func (b statusSendBody) req() statusSendReq {
	return statusSendReq{Text: *b.Text, Wait: time.Duration(min(max(b.WaitSeconds, 0), statusWaitMaxSeconds)) * time.Second, Key: b.IdempotencyKey}
}

// externalReply is the answer to a send or a lookup; fields a status does not have are left out.
type externalReply struct {
	Status     string     `json:"status"`
	ID         string     `json:"id,omitempty"`
	Reply      *string    `json:"reply,omitempty"`
	Truncated  *bool      `json:"truncated,omitempty"`
	ElapsedMS  *int64     `json:"elapsed_ms,omitempty"`
	PollAfter  int        `json:"poll_after_seconds,omitempty"`
	RetryAfter int        `json:"retry_after_seconds,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	CreatedAt  *time.Time `json:"created_at,omitempty"`
	RepliedAt  *time.Time `json:"replied_at,omitempty"`
}

type statusSendError struct {
	HTTPCode int
	MCPCode  int
	Message  string
}

type statusIdentityKey struct{}

func statusIdentityFromContext(ctx context.Context) peernet.Identity {
	id, _ := ctx.Value(statusIdentityKey{}).(peernet.Identity)
	return id
}

// statusMCPRoute registers the MCP route on the status mux when compiled with status_mcp.go.
type statusSendFunc func(context.Context, peernet.Identity, statusSendReq) (externalReply, int, *statusSendError)

var statusMCPRoute func(mux *http.ServeMux, m *Manager, filter statusFilter, allowSend bool, send statusSendFunc, lookup func(peernet.Identity, string) externalReply)

type statusListener struct {
	mu     sync.Mutex
	closed bool
	srv    *http.Server
	ext    externalTracker
}

type statusConfig struct {
	Tags            []string `json:"tags"`
	Projects        []string `json:"projects"`
	ExcludeProjects []string `json:"exclude_projects"`
	AllowSend       bool     `json:"allow_send"`
}

type statusFilter struct {
	hasAllow bool
	allow    map[string]struct{}
	exclude  map[string]struct{}
}

func newStatusFilter(allow, exclude []string) statusFilter {
	f := statusFilter{
		hasAllow: len(allow) > 0,
		allow:    make(map[string]struct{}, len(allow)),
		exclude:  make(map[string]struct{}, len(exclude)),
	}
	for _, p := range allow {
		if p != "" {
			f.allow[p] = struct{}{}
		}
	}
	for _, p := range exclude {
		if p != "" {
			f.exclude[p] = struct{}{}
		}
	}
	return f
}

func (f statusFilter) allows(project string) bool {
	if project != "" {
		if _, excluded := f.exclude[project]; excluded {
			return false
		}
	}
	if f.hasAllow {
		if project == "" {
			return false
		}
		_, ok := f.allow[project]
		return ok
	}
	return true
}

type statusView struct {
	Topics    []statusTopic     `json:"topics"`
	Completed []statusCompleted `json:"completed"`
	Goals     []Goal            `json:"goals"`
	Questions []statusQuestion  `json:"questions"`
	Sessions  map[string]int    `json:"sessions"`
}

type statusTopic struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	Project        string    `json:"project"`
	Status         string    `json:"status"`
	WaitingOnOwner bool      `json:"waiting_on_owner"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type statusCompleted struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Project  string    `json:"project"`
	ClosedAt time.Time `json:"closed_at"`
}

type statusQuestion struct {
	ID       string    `json:"id"`
	Question string    `json:"question"`
	AskedAt  time.Time `json:"asked_at"`
}

// SetStatusTailnet binds the status listener on StatusPort each time the tailnet comes up.
// Manager.Close closes the listener.
func (m *Manager) SetStatusTailnet(tn StatusTailnet) {
	if tn == nil {
		return
	}
	tn.OnReady(func() { m.bindStatus(tn) })
}

func (m *Manager) closeStatus() {
	m.status.mu.Lock()
	m.status.closed = true
	srv := m.status.srv
	m.status.srv = nil
	m.status.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

func (m *Manager) bindStatus(tn StatusTailnet) {
	cfg, present, err := m.loadStatusConfig()
	if err != nil {
		m.replaceStatusServer(nil)
		m.logStatusListen("invalid "+statusConfigFile, err)
		return
	}
	if !present {
		m.replaceStatusServer(nil)
		return
	}
	m.status.mu.Lock()
	closed := m.status.closed
	m.status.mu.Unlock()
	if closed {
		return
	}
	ln, err := tn.Listen(StatusPort)
	if err != nil {
		m.logStatusListen(fmt.Sprintf("listen on tailnet port %d", StatusPort), err)
		return
	}
	srv := &http.Server{
		Handler:           m.statusHandler(tn, cfg),
		ReadHeaderTimeout: statusHeaderTimeout,
	}
	if !m.replaceStatusServer(srv) {
		_ = ln.Close()
		return
	}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			m.logStatusListen("status server stopped", err)
		}
	}()
}

// replaceStatusServer swaps in next (or clears when nil) and closes any earlier server.
// It returns false if the manager is already closed.
func (m *Manager) replaceStatusServer(next *http.Server) bool {
	m.status.mu.Lock()
	if m.status.closed {
		m.status.mu.Unlock()
		return false
	}
	old := m.status.srv
	m.status.srv = next
	m.status.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return true
}

func (m *Manager) loadStatusConfig() (statusConfig, bool, error) {
	raw, err := os.ReadFile(filepath.Join(m.stateDir(), statusConfigFile))
	if errors.Is(err, fs.ErrNotExist) {
		return statusConfig{}, false, nil
	}
	if err != nil {
		return statusConfig{}, true, err
	}
	var cfg statusConfig
	if err := decodeStrictParams(raw, &cfg); err != nil {
		return statusConfig{}, true, err
	}
	if len(cfg.Tags) == 0 {
		return statusConfig{}, true, errors.New("tags must be non-empty")
	}
	for _, t := range cfg.Tags {
		if strings.TrimSpace(t) == "" {
			return statusConfig{}, true, errors.New("tags must not contain empty entries")
		}
	}
	return cfg, true, nil
}

func (m *Manager) statusHandler(tn StatusTailnet, cfg statusConfig) http.Handler {
	allowedTags := make(map[string]struct{}, len(cfg.Tags))
	for _, t := range cfg.Tags {
		allowedTags[t] = struct{}{}
	}
	filter := newStatusFilter(cfg.Projects, cfg.ExcludeProjects)
	limiter := newStatusRateLimiter(statusSendRateLimit, statusSendRateWindow)
	sendFn := func(ctx context.Context, id peernet.Identity, req statusSendReq) (externalReply, int, *statusSendError) {
		return m.sendStatusMessage(ctx, id, req, limiter)
	}
	lookupFn := func(id peernet.Identity, extID string) externalReply { return m.status.ext.lookup(id.Device, extID) }

	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		view, err := m.buildStatusView(filter)
		if err != nil {
			writeStatusJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
			return
		}
		writeStatusJSON(w, http.StatusOK, view)
	})
	mux.HandleFunc("POST /message", func(w http.ResponseWriter, r *http.Request) {
		id := statusIdentityFromContext(r.Context())
		if !cfg.AllowSend {
			m.logStatusRefuse(id.Device, "send disabled")
			writeStatusJSON(w, http.StatusForbidden, map[string]string{"error": "send disabled"})
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, statusSendMaxBody))
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeStatusJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body too large"})
				return
			}
			writeStatusJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
			return
		}
		if !utf8.Valid(body) {
			writeStatusJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid utf-8"})
			return
		}
		var req statusSendBody
		if err := decodeStrictParams(body, &req); err != nil || req.Text == nil {
			writeStatusJSON(w, http.StatusBadRequest, map[string]string{"error": "bad request"})
			return
		}
		res, code, sendErr := sendFn(r.Context(), id, req.req())
		if sendErr != nil {
			writeStatusJSON(w, sendErr.HTTPCode, map[string]string{"error": sendErr.Message})
			return
		}
		writeStatusJSON(w, code, res)
	})
	mux.HandleFunc("GET /status/external/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := statusIdentityFromContext(r.Context())
		if !cfg.AllowSend {
			m.logStatusRefuse(id.Device, "send disabled")
			writeStatusJSON(w, http.StatusForbidden, map[string]string{"error": "send disabled"})
			return
		}
		writeStatusJSON(w, http.StatusOK, lookupFn(id, r.PathValue("id")))
	})
	if statusMCPRoute != nil {
		statusMCPRoute(mux, m, filter, cfg.AllowSend, sendFn, lookupFn)
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), statusWhoIsTimeout)
		defer cancel()
		id, err := tn.WhoIs(ctx, r.RemoteAddr)
		if err != nil {
			m.logStatusRefuse("", "whois: "+err.Error())
			writeStatusJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		if reason := statusRefuseReason(id, allowedTags); reason != "" {
			m.logStatusRefuse(id.Device, reason)
			writeStatusJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), statusIdentityKey{}, id)))
	})
}

type statusRateLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	now    func() time.Time
	hits   map[string][]time.Time
}

func newStatusRateLimiter(limit int, window time.Duration) *statusRateLimiter {
	return &statusRateLimiter{
		limit:  limit,
		window: window,
		now:    time.Now,
		hits:   make(map[string][]time.Time),
	}
}

func (l *statusRateLimiter) take(peer string) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	cutoff := now.Add(-l.window)
	times := l.hits[peer]
	keep := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	if len(keep) >= l.limit {
		l.hits[peer] = keep
		return time.Time{}, false
	}
	keep = append(keep, now)
	l.hits[peer] = keep
	return now, true
}

func (l *statusRateLimiter) release(peer string, ts time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	times := l.hits[peer]
	for i := len(times) - 1; i >= 0; i-- {
		if times[i].Equal(ts) {
			l.hits[peer] = append(times[:i], times[i+1:]...)
			return
		}
	}
}

func (m *Manager) sendStatusMessage(ctx context.Context, id peernet.Identity, req statusSendReq, limiter *statusRateLimiter) (externalReply, int, *statusSendError) {
	text := req.Text
	if !utf8.ValidString(text) {
		return externalReply{}, 0, &statusSendError{HTTPCode: http.StatusBadRequest, MCPCode: -32602, Message: "invalid utf-8"}
	}
	if strings.TrimSpace(text) == "" {
		return externalReply{}, 0, &statusSendError{HTTPCode: http.StatusBadRequest, MCPCode: -32602, Message: "empty message"}
	}
	if len(text) > statusSendMaxBytes {
		return externalReply{}, 0, &statusSendError{HTTPCode: http.StatusRequestEntityTooLarge, MCPCode: -32602, Message: "message too large"}
	}
	if protocol.ContainsWrapperMarker(text) {
		return externalReply{}, 0, &statusSendError{HTTPCode: http.StatusBadRequest, MCPCode: -32602, Message: "message contains op wrapper marker"}
	}
	if req.Wait > 0 {
		if len(req.Key) > statusKeyMaxBytes || !utf8.ValidString(req.Key) {
			return externalReply{}, 0, &statusSendError{HTTPCode: http.StatusBadRequest, MCPCode: -32602, Message: "bad idempotency_key"}
		}
		return m.sendStatusWaited(ctx, id, req, limiter)
	}
	ts, ok := limiter.take(id.Device)
	if !ok {
		m.logStatusRefuse(id.Device, "rate limit exceeded")
		return externalReply{}, 0, &statusSendError{HTTPCode: http.StatusTooManyRequests, MCPCode: -32603, Message: "rate limit exceeded"}
	}
	rec, run, serr := m.liveStatusChief()
	if serr != nil {
		limiter.release(id.Device, ts)
		return externalReply{}, 0, serr
	}
	msgID, serr := m.deliverStatus(ctx, id, text, rec, run, nil)
	if serr != nil {
		limiter.release(id.Device, ts)
		return externalReply{}, 0, serr
	}
	return externalReply{ID: msgID, Status: "accepted"}, http.StatusAccepted, nil
}

// liveStatusChief is the live, non-terminal root chief a status message may reach.
func (m *Manager) liveStatusChief() (*Record, Running, *statusSendError) {
	rec, run, err := m.lookupTarget(ChiefAlias)
	if err != nil || run == nil || !isRootChief(rec.Meta()) || rec.Status().State.Ended() {
		return nil, nil, &statusSendError{HTTPCode: http.StatusServiceUnavailable, MCPCode: -32603, Message: "no live chief session"}
	}
	if isTerminalSession(rec) {
		return nil, nil, &statusSendError{HTTPCode: http.StatusServiceUnavailable, MCPCode: -32603, Message: "chief session is a terminal session"}
	}
	return rec, run, nil
}

// deliverStatus wraps text for the chief and delivers it; onEnqueue sees the message id before delivery.
func (m *Manager) deliverStatus(ctx context.Context, id peernet.Identity, text string, rec *Record, run Running, onEnqueue func(msgID string)) (string, *statusSendError) {
	trace := telemetry.NewTrace()
	caller := protocol.Caller{
		Carrier: externalCarrier,
		Role:    roleExternal,
		Device:  id.Device,
		Node:    id.Device,
		Human:   false,
	}
	internal := &statusSendError{HTTPCode: http.StatusInternalServerError, MCPCode: -32603, Message: "internal error"}
	msg, err := rec.enqueue(text, nil, caller, trace)
	if err != nil {
		return "", internal
	}
	if onEnqueue != nil {
		onEnqueue(msg.ID)
	}
	receipt, err := run.Deliver(ctx, msg)
	queued := errors.Is(err, ErrAttached)
	if err != nil && !queued {
		return "", internal
	}
	msgID := receipt.ID
	if queued {
		msgID = msg.ID
	}
	m.logStatusSend(id.Device, msgID, queued, trace)
	return msgID, nil
}

// sendStatusWaited delivers req once the chief rests and waits for the reply to that message's own turn.
func (m *Manager) sendStatusWaited(ctx context.Context, id peernet.Identity, req statusSendReq, limiter *statusRateLimiter) (externalReply, int, *statusSendError) {
	t := &m.status.ext
	timer := time.NewTimer(req.Wait)
	defer timer.Stop()
	busy := externalReply{Status: "busy", RetryAfter: statusBusyRetrySeconds}

	e, dup, delivered := t.begin(id.Device, req.Key)
	if dup {
		if !delivered {
			return busy, http.StatusTooManyRequests, nil
		}
		select {
		case <-e.done:
		case <-timer.C:
		case <-ctx.Done():
		}
		return t.respond(e)
	}
	ts, ok := limiter.take(id.Device)
	if !ok {
		t.drop(e)
		m.logStatusRefuse(id.Device, "rate limit exceeded")
		return externalReply{}, 0, &statusSendError{HTTPCode: http.StatusTooManyRequests, MCPCode: -32603, Message: "rate limit exceeded"}
	}
	fail := func() { t.drop(e); limiter.release(id.Device, ts) }
	if !t.admit(id.Device) {
		fail()
		return busy, http.StatusTooManyRequests, nil
	}
	defer t.leave(id.Device)
	rec, run, serr, rested := m.awaitChiefRest(ctx, timer.C)
	t.stopWaiting()
	if serr != nil {
		fail()
		return externalReply{}, 0, serr
	}
	if !rested {
		fail()
		return busy, http.StatusTooManyRequests, nil
	}
	rec.turnWatch.CompareAndSwap(nil, &turnWatchHook{message: t.onMessage, forget: t.onForget, turnEnd: t.onTurnEnd})
	if _, serr = m.deliverStatus(ctx, id, req.Text, rec, run, func(msgID string) { t.register(e, msgID) }); serr != nil {
		fail()
		return externalReply{}, 0, serr
	}
	select {
	case <-e.done:
	case <-run.Done():
		t.expire(e, "chief_ended")
	case <-timer.C:
	case <-ctx.Done():
	}
	return t.respond(e)
}

// awaitChiefRest blocks until the live chief is idle or needs_you with an empty inbox and no backlog
// (a message may still wait in the harness and run as a later turn). It reports
// false when stop fires or ctx ends first.
func (m *Manager) awaitChiefRest(ctx context.Context, stop <-chan time.Time) (*Record, Running, *statusSendError, bool) {
	for {
		rec, run, serr := m.liveStatusChief()
		if serr != nil {
			return nil, nil, serr, false
		}
		changed := rec.Changed()
		st := rec.Status().State
		if empty, err := rec.InboxEmpty(); err == nil && empty && (st == Idle || st == NeedsYou) && rec.backlog.Load() == 0 {
			return rec, run, nil, true
		}
		select {
		case <-changed:
		case <-stop:
			return nil, nil, nil, false
		case <-ctx.Done():
			return nil, nil, nil, false
		}
	}
}

func statusRefuseReason(id peernet.Identity, allowed map[string]struct{}) string {
	if id.Shared {
		return "shared device"
	}
	if len(id.Tags) == 0 {
		return "untagged device"
	}
	for _, t := range id.Tags {
		if _, ok := allowed[t]; !ok {
			return "disallowed tag " + t
		}
	}
	return ""
}

func (m *Manager) buildStatusView(filter statusFilter) (statusView, error) {
	view := statusView{
		Topics:    []statusTopic{},
		Completed: []statusCompleted{},
		Goals:     []Goal{},
		Questions: []statusQuestion{},
		Sessions:  map[string]int{"waiting": 0},
	}

	goals, err := m.loadActiveGoals()
	if err != nil {
		return statusView{}, err
	}
	if goals != nil {
		view.Goals = goals
	}

	ts, err := m.topicStore()
	if err != nil {
		return statusView{}, err
	}
	tops, err := ts.List()
	if err != nil {
		return statusView{}, err
	}
	topicProject := make(map[string]string, len(tops))
	for _, t := range tops {
		topicProject[t.ID] = t.Project
		if !filter.allows(t.Project) {
			continue
		}
		switch t.Status {
		case topic.StatusOpen:
			updated := t.LastMessageAt
			if updated.IsZero() {
				updated = t.CreatedAt
			}
			view.Topics = append(view.Topics, statusTopic{
				ID:             t.ID,
				Title:          t.Title,
				Project:        t.Project,
				Status:         topic.StatusOpen,
				WaitingOnOwner: t.WaitingOnOwner,
				UpdatedAt:      updated,
			})
		case topic.StatusDone:
			view.Completed = append(view.Completed, statusCompleted{
				ID:       t.ID,
				Title:    t.Title,
				Project:  t.Project,
				ClosedAt: t.ClosedAt,
			})
		}
	}
	slices.SortFunc(view.Completed, func(a, b statusCompleted) int {
		if c := b.ClosedAt.Compare(a.ClosedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	if len(view.Completed) > statusCompletedLimit {
		view.Completed = view.Completed[:statusCompletedLimit]
	}

	recs, err := m.List()
	if err != nil {
		return statusView{}, err
	}
	for _, rec := range recs {
		meta, st := rec.Meta(), rec.Status()
		proj := meta.Project
		if proj == "" {
			if meta.Topic != "" {
				proj = topicProject[meta.Topic]
			} else if meta.LeadOf != "" {
				proj = topicProject[meta.LeadOf]
			}
		}
		if !filter.allows(proj) {
			continue
		}
		for _, q := range rec.Pending() {
			view.Questions = append(view.Questions, statusQuestion{
				ID:       q.ID,
				Question: q.Question,
				AskedAt:  q.AskedAt,
			})
		}
		if !st.State.Ended() {
			view.Sessions[string(st.State)]++
			if activeWait(meta, st) != nil {
				view.Sessions["waiting"]++
			}
		}
	}
	return view, nil
}

func writeStatusJSON(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal error"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(b)
}

func (m *Manager) logStatusListen(msg string, err error) {
	if m.logger == nil {
		return
	}
	_ = m.logger.Log(telemetry.Entry{
		Time:   time.Now(),
		Level:  "error",
		Op:     "status.listen",
		Status: "error",
		Trace:  telemetry.NewTrace(),
		Msg:    msg,
		Error:  err.Error(),
	})
}

func (m *Manager) logStatusSend(device, id string, queued bool, trace string) {
	if m.logger == nil {
		return
	}
	_ = m.logger.Log(telemetry.Entry{
		Time:   time.Now(),
		Level:  "info",
		Op:     "status.send",
		Status: "ok",
		Trace:  trace,
		Msg:    fmt.Sprintf("device=%s id=%s queued=%t", device, id, queued),
	})
}

func (m *Manager) logStatusRefuse(device, reason string) {
	if m.logger == nil {
		return
	}
	_ = m.logger.Log(telemetry.Entry{
		Time:   time.Now(),
		Level:  "warn",
		Op:     "status.refuse",
		Status: "denied",
		Trace:  telemetry.NewTrace(),
		Msg:    fmt.Sprintf("device=%s reason=%s", device, reason),
		Error:  reason,
	})
}

// externalEntry is one waited message and, once its turn ends, the reply to that turn.
type externalEntry struct {
	id, peer string
	key      string
	created  time.Time
	done     chan struct{} // closed once the entry is replied or expired

	// guarded by externalTracker.mu
	finished  bool
	status    string
	reason    string
	reply     string
	truncated bool
	repliedAt time.Time
	shared    bool
}

// externalTracker holds the waited messages of the status listener: a bounded ring of entries by id,
// the binding of messages to chief turns, and the caps and idempotency keys. It lives on the
// listener, so a rebind keeps it.
type externalTracker struct {
	mu       sync.Mutex
	now      func() time.Time
	entries  map[string]*externalEntry
	order    []string
	byMsg    map[string]*externalEntry    // delivered, turn not yet reported
	byTurn   map[turnKey][]*externalEntry // bound to a turn that has not ended
	turnMsgs map[turnKey]int              // messages reported per unended turn
	open     map[string]bool              // peers with a waited call open
	waiting  int                          // waited calls waiting for the chief to rest
	keys     map[string]externalKeyEntry  // peer + key
}

type externalKeyEntry struct {
	e  *externalEntry
	at time.Time
}

func (t *externalTracker) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

// lockInit takes t.mu with the maps made and the expired entries and keys dropped.
func (t *externalTracker) lockInit() {
	t.mu.Lock()
	if t.entries == nil {
		t.entries = map[string]*externalEntry{}
		t.byMsg = map[string]*externalEntry{}
		t.byTurn = map[turnKey][]*externalEntry{}
		t.turnMsgs = map[turnKey]int{}
		t.open = map[string]bool{}
		t.keys = map[string]externalKeyEntry{}
	}
	now := t.clock()
	for len(t.order) > 0 {
		e := t.entries[t.order[0]]
		if e != nil && now.Sub(e.created) <= statusExternalTTL {
			break
		}
		t.order = t.order[1:]
		if e != nil {
			t.removeLocked(e)
		}
	}
	for k, ke := range t.keys {
		if now.Sub(ke.at) > statusKeyTTL {
			delete(t.keys, k)
		}
	}
}

func (t *externalTracker) removeLocked(e *externalEntry) {
	delete(t.entries, e.id)
	delete(t.byMsg, e.id)
	for turn, es := range t.byTurn {
		t.byTurn[turn] = slices.DeleteFunc(es, func(x *externalEntry) bool { return x == e })
		if len(t.byTurn[turn]) == 0 {
			delete(t.byTurn, turn)
		}
	}
	if e.key != "" && t.keys[e.key].e == e {
		delete(t.keys, e.key)
	}
}

// begin makes the entry of a waited call, or returns the live entry that key already names.
func (t *externalTracker) begin(peer, key string) (e *externalEntry, dup, delivered bool) {
	t.lockInit()
	defer t.mu.Unlock()
	if key != "" {
		if ke, ok := t.keys[peer+"\x00"+key]; ok {
			return ke.e, true, ke.e.id != ""
		}
	}
	e = &externalEntry{peer: peer, created: t.clock(), done: make(chan struct{})}
	if key != "" {
		e.key = peer + "\x00" + key
		t.keys[e.key] = externalKeyEntry{e: e, at: e.created}
	}
	return e, false, false
}

// drop forgets an entry whose message was never delivered.
func (t *externalTracker) drop(e *externalEntry) {
	t.lockInit()
	defer t.mu.Unlock()
	t.removeLocked(e)
}

// admit takes the peer's one open-call slot and a place among the three calls waiting for the chief.
func (t *externalTracker) admit(peer string) bool {
	t.lockInit()
	defer t.mu.Unlock()
	if t.open[peer] || t.waiting >= statusWaitingMax {
		return false
	}
	t.open[peer] = true
	t.waiting++
	return true
}

func (t *externalTracker) stopWaiting() {
	t.mu.Lock()
	t.waiting--
	t.mu.Unlock()
}

func (t *externalTracker) leave(peer string) {
	t.mu.Lock()
	delete(t.open, peer)
	t.mu.Unlock()
}

// register gives the entry its message id and puts it in the ring, evicting the oldest past the cap.
func (t *externalTracker) register(e *externalEntry, msgID string) {
	t.lockInit()
	defer t.mu.Unlock()
	e.id = msgID
	t.entries[msgID] = e
	t.byMsg[msgID] = e
	t.order = append(t.order, msgID)
	for len(t.order) > statusExternalRing {
		if old := t.entries[t.order[0]]; old != nil {
			t.removeLocked(old)
		}
		t.order = t.order[1:]
	}
}

// turnKey names a chief turn by its record, so a restarted chief reusing a turn number never meets a stale entry.
type turnKey struct {
	rec  *Record
	turn int
}

// onMessage binds a waited message to the turn it joined; any other message joining that turn
// makes every entry of the turn shared. It runs before the message is written to the chief.
func (t *externalTracker) onMessage(rec *Record, id string, turn int, opensTurn bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	k := turnKey{rec: rec, turn: turn}
	prior := t.turnMsgs[k]
	t.turnMsgs[k] = prior + 1
	for _, other := range t.byTurn[k] {
		other.shared = true
	}
	e := t.byMsg[id]
	if e == nil {
		return
	}
	delete(t.byMsg, id)
	e.shared = !opensTurn || prior > 0
	t.byTurn[k] = append(t.byTurn[k], e)
}

// onForget undoes onMessage for a message that never joined a turn.
func (t *externalTracker) onForget(rec *Record, id string, turn int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	k := turnKey{rec: rec, turn: turn}
	if t.turnMsgs[k]--; t.turnMsgs[k] <= 0 {
		delete(t.turnMsgs, k)
	}
	if e := t.entries[id]; e != nil {
		t.byTurn[k] = slices.DeleteFunc(t.byTurn[k], func(x *externalEntry) bool { return x == e })
		if len(t.byTurn[k]) == 0 {
			delete(t.byTurn, k)
		}
	}
}

func (t *externalTracker) onTurnEnd(rec *Record, turn int, reply string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	k := turnKey{rec: rec, turn: turn}
	for _, e := range t.byTurn[k] {
		if e.shared {
			t.finishLocked(e, "expired", "shared_turn", "")
		} else {
			t.finishLocked(e, "replied", "", reply)
		}
	}
	delete(t.byTurn, k)
	for n := range t.turnMsgs {
		if n.rec == rec && n.turn <= turn {
			delete(t.turnMsgs, n)
		}
	}
}

func (t *externalTracker) expire(e *externalEntry, reason string) {
	t.mu.Lock()
	t.finishLocked(e, "expired", reason, "")
	t.mu.Unlock()
}

func (t *externalTracker) finishLocked(e *externalEntry, status, reason, reply string) {
	if e.finished {
		return
	}
	e.finished, e.status, e.reason = true, status, reason
	e.reply, e.truncated = cutUTF8(reply, statusReplyMaxBytes)
	e.repliedAt = t.clock()
	close(e.done)
}

// cutUTF8 returns s cut to at most max bytes at a rune boundary, and whether it cut.
func cutUTF8(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max], true
}

// respond is the answer to a waited call: replied or expired when the entry finished, else pending.
func (t *externalTracker) respond(e *externalEntry) (externalReply, int, *statusSendError) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case !e.finished:
		return externalReply{Status: "pending", ID: e.id, PollAfter: statusPollSeconds}, http.StatusAccepted, nil
	case e.status == "replied":
		elapsed := e.repliedAt.Sub(e.created).Milliseconds()
		return externalReply{Status: "replied", ID: e.id, Reply: &e.reply, Truncated: &e.truncated, ElapsedMS: &elapsed}, http.StatusOK, nil
	}
	return externalReply{Status: "expired", ID: e.id, Reason: e.reason}, http.StatusOK, nil
}

// lookup is what a peer reads for an id; an unknown, evicted or other peer's id reads as expired.
func (t *externalTracker) lookup(peer, id string) externalReply {
	t.lockInit()
	defer t.mu.Unlock()
	e := t.entries[id]
	if e == nil || e.peer != peer {
		return externalReply{Status: "expired", ID: id}
	}
	created := e.created
	out := externalReply{ID: id, CreatedAt: &created}
	switch {
	case !e.finished:
		out.Status = "pending"
	case e.status == "replied":
		at := e.repliedAt
		out.Status, out.Reply, out.Truncated, out.RepliedAt = "replied", &e.reply, &e.truncated, &at
	default:
		out.Status, out.Reason = "expired", e.reason
	}
	return out
}
