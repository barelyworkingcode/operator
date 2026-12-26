package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

type WaitAsyncParams struct {
	Host      string `json:"host"`
	Name      string `json:"name"`
	TimeoutMS int64  `json:"timeout_ms,omitempty"`
}

type WaitAsyncResult struct {
	Target string `json:"target"`
}

// WaitDialer dials a peer node with the authority of the caller, as a start's brief is relayed.
type WaitDialer func(ctx context.Context, host, trace string, a StartAuthority) (*client.Conn, error)

// asyncWaits holds the armed watches, one per caller and target.
type asyncWaits struct {
	mu     sync.Mutex
	byKey  map[string]*asyncWait
	dialer WaitDialer
}

type asyncWait struct{ cancel context.CancelFunc }

// SetWaitDialer is called once before Register.
func (m *Manager) SetWaitDialer(d WaitDialer) { m.asyncWaits.dialer = d }

func asyncKey(caller, target string) string { return caller + "\x00" + target }

// waitAsync arms a watch on the target for the calling session and answers once it is armed.
// When the wait ends the caller gets one notice: wait.
func (m *Manager) waitAsync(_ context.Context, req serve.Request) (any, error) {
	var p WaitAsyncParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" || p.TimeoutMS < 0 {
		return nil, badParams(`wait.async params are {"host", "name", "timeout_ms"}`)
	}
	if req.Caller.Session == "" {
		return nil, &protocol.Error{Code: protocol.CodeBadParams,
			Message: "op wait --async notifies the session that runs it, and this connection names none",
			Hint:    "run op wait without --async, or from a session op started"}
	}
	if req.Caller.Remote() {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "an async wait notifies a session on its own node",
			Hint: "run op wait --async inside the session, on its own node"}
	}
	caller := req.Caller.Session
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	if p.TimeoutMS > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), time.Duration(p.TimeoutMS)*time.Millisecond)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	var (
		target string
		run    func() (*WaitResult, error)
	)
	if p.Host == "" || p.Host == hosts.Local {
		rec, _, err := m.lookupTarget(p.Name)
		if err != nil {
			cancel()
			return nil, err
		}
		a, err := adapterOf(rec)
		if err != nil {
			cancel()
			return nil, err
		}
		target = hosts.Local + "/" + rec.Name()
		run = func() (*WaitResult, error) { return m.waitFor(ctx, rec, a, func(any) error { return nil }, nil) }
	} else {
		var err error
		target = p.Host + "/" + p.Name
		if run, err = m.armPeerWait(ctx, req, p); err != nil {
			cancel()
			return nil, err
		}
	}

	w := &asyncWait{cancel: cancel}
	key := asyncKey(caller, target)
	m.asyncWaits.mu.Lock()
	if m.asyncWaits.byKey == nil {
		m.asyncWaits.byKey = map[string]*asyncWait{}
	}
	if old := m.asyncWaits.byKey[key]; old != nil {
		old.cancel()
	}
	m.asyncWaits.byKey[key] = w
	m.asyncWaits.mu.Unlock()
	m.log(caller, "session.wait_async", "info", fmt.Sprintf("session %s waits on %s", caller, target), req.Trace, nil)

	go func() {
		defer cancel()
		res, err := run()
		m.asyncWaits.mu.Lock()
		if m.asyncWaits.byKey[key] == w {
			delete(m.asyncWaits.byKey, key)
		}
		m.asyncWaits.mu.Unlock()
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}
		body := waitNoticeBody(target, res, err, time.Duration(p.TimeoutMS)*time.Millisecond, ctx.Err())
		if _, _, nerr := m.noticeTarget(caller, NoticeWait, body); nerr != nil {
			m.log(caller, "session.notice", "error", "cannot send the wait notice to "+caller, "", nerr)
		}
	}()
	return WaitAsyncResult{Target: target}, nil
}

// armPeerWait opens the wait stream on the peer with the caller's authority and returns once the
// peer sent its first event, so a refusal or an unknown name answers the registration.
func (m *Manager) armPeerWait(ctx context.Context, req serve.Request, p WaitAsyncParams) (func() (*WaitResult, error), error) {
	dial := m.asyncWaits.dialer
	if dial == nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node is on no tailnet", Hint: "run: op setup"}
	}
	a := StartAuthority{Role: req.Caller.Role, Session: req.Caller.Session}
	if ma := m.authorityOf(req.Caller); ma != nil {
		a = StartAuthority{Role: ma.Role, Session: ma.Session, Topic: ma.Topic}
	}
	a.Lead = m.leadTopicOf(req.Caller) != ""
	conn, err := dial(ctx, p.Host, req.Trace, a)
	if err != nil {
		return nil, err
	}
	armed := make(chan struct{})
	var once sync.Once
	type outcome struct {
		res *WaitResult
		err error
	}
	end := make(chan outcome, 1)
	go func() {
		var res WaitResult
		err := conn.Stream(ctx, "wait", WaitParams{Name: p.Name}, func(json.RawMessage) error {
			once.Do(func() { close(armed) })
			return nil
		}, &res)
		_ = conn.Close()
		if err != nil {
			end <- outcome{nil, err}
			return
		}
		end <- outcome{&res, nil}
	}()
	select {
	case <-armed:
	case o := <-end:
		if o.err != nil {
			return nil, o.err
		}
		end <- o
	}
	return func() (*WaitResult, error) { o := <-end; return o.res, o.err }, nil
}

// cancelWaitsOf ends every async wait the caller armed; a stopped or killed session is told nothing.
func (m *Manager) cancelWaitsOf(caller string) {
	m.asyncWaits.mu.Lock()
	defer m.asyncWaits.mu.Unlock()
	for key, w := range m.asyncWaits.byKey {
		if strings.HasPrefix(key, caller+"\x00") {
			w.cancel()
			delete(m.asyncWaits.byKey, key)
		}
	}
}

func waitNoticeBody(target string, res *WaitResult, err error, timeout time.Duration, ctxErr error) string {
	again := "wait again with: op wait " + target + " --async"
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded):
		return fmt.Sprintf("%s: timeout after %s\n%s", target, timeout, again)
	case err != nil:
		return fmt.Sprintf("%s: the wait failed: %v\n%s", target, err, again)
	case res == nil:
		return fmt.Sprintf("%s: the wait ended with no result\n%s", target, again)
	}
	if res.Name != "" {
		target = target[:strings.LastIndex(target, "/")+1] + res.Name
	}
	return fmt.Sprintf("%s: %s (state %s, reason %s)\nread it with: op wait %s", target, res.Outcome, res.State, res.Reason, target)
}
