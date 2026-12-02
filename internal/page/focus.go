package page

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/session"
)

const focusDialTimeout = 10 * time.Second

type FocusParams struct {
	Session string `json:"session"` // "<host>/<name>", the id the page shows
}

type FocusResult struct {
	Session string `json:"session"`
	Viewers int    `json:"viewers"` // pages following mockups right now
}

// focusView is the focus request a page sees in the mockups event. A page acts on a Seq it has not seen
// since it began following; the first event only records it.
type focusView struct {
	Session string `json:"session"`
	Seq     int    `json:"seq"`
}

// focus records the request and wakes every follower. It returns the viewer count.
func (m *mockupStore) focus(id string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.focusSeq++
	m.focusID = id
	m.wake()
	return m.viewers
}

func (s *Service) focusHandler(ctx context.Context, req serve.Request) (any, error) {
	if err := s.refuseCaller(req); err != nil {
		return nil, err
	}
	if req.Caller.Role != protocol.RoleChief {
		return nil, &protocol.Error{Code: protocol.CodeForbidden, Message: `"page.focus" is for the chief`,
			Hint: "ask the chief to bring the session to the front"}
	}
	var p FocusParams
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `page.focus params are {"session": "<host>/<name>"}`}
		}
	}
	host, name, ok := strings.Cut(p.Session, "/")
	if !ok || host == "" || session.ValidName(name) != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `page.focus params are {"session": "<host>/<name>"}`}
	}
	s.mu.Lock()
	running := s.running
	s.mu.Unlock()
	if !running {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node does not serve the page", Hint: startHint}
	}
	if err := s.sessionExists(ctx, host, name); err != nil {
		return nil, err
	}
	viewers := s.mockups.focus(p.Session)
	s.logMsg("info", "page.focus", "page focus "+p.Session)
	return FocusResult{Session: p.Session, Viewers: viewers}, nil
}

// sessionExists asks the session's node whether it runs name. It reads; it starts and sends nothing.
func (s *Service) sessionExists(ctx context.Context, host, name string) error {
	missing := &protocol.Error{Code: protocol.CodeNotFound, Message: "no session " + host + "/" + name, Hint: "run: op ps " + host}
	ctx, cancel := context.WithTimeout(ctx, focusDialTimeout)
	defer cancel()
	conn, err := s.source.Dial(ctx, host)
	if err != nil {
		return missing
	}
	defer conn.Close()
	var res session.PsResult
	if err := conn.Call(ctx, "ps", struct{}{}, &res); err != nil {
		return &protocol.Error{Code: protocol.CodeFailed, Message: "ask " + host + " for its sessions: " + err.Error()}
	}
	for _, r := range res.Sessions {
		if r.Name == name {
			return nil
		}
	}
	return missing
}
