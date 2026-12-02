package page

import (
	"encoding/json"
	"regexp"

	"barelyworkingcode/operator/internal/protocol"
)

var mockupPaneID = regexp.MustCompile(`^m[0-9]{1,9}$`)

const mockupsParams = `mockups params are exactly one of {"follow": true}, {"renew": "<pane>"} or {"close": "<pane>"}`

// mockupsFrame answers the page-local mockups frame: follow the panes, renew one link, or close one pane.
func (r *relay) mockupsFrame(req request) {
	var p map[string]json.RawMessage
	if len(req.Params) == 0 || json.Unmarshal(req.Params, &p) != nil || len(p) != 1 {
		r.fail(req.ID, protocol.CodeBadParams, mockupsParams, "")
		return
	}
	store := r.svc.mockups
	if raw, ok := p["follow"]; ok {
		if string(raw) != "true" {
			r.fail(req.ID, protocol.CodeBadParams, mockupsParams, "")
			return
		}
		r.followMockups(req)
		return
	}
	for _, key := range []string{"renew", "close"} {
		raw, ok := p[key]
		if !ok {
			continue
		}
		var id string
		if json.Unmarshal(raw, &id) != nil || !mockupPaneID.MatchString(id) {
			r.fail(req.ID, protocol.CodeBadParams, mockupsParams, "")
			return
		}
		if key == "close" {
			store.close(id)
			r.reply(answer{ID: req.ID, Result: json.RawMessage("{}")})
			return
		}
		url, found := store.renew(id, r.svc.now())
		if !found {
			r.fail(req.ID, protocol.CodeNotFound, "no such mockup pane", "")
			return
		}
		b, _ := json.Marshal(struct {
			URL string `json:"url"`
		}{url})
		r.reply(answer{ID: req.ID, Result: b})
		return
	}
	r.fail(req.ID, protocol.CodeBadParams, mockupsParams, "")
}

// followMockups sends the panes at once, then again after every change, until the socket ends.
func (r *relay) followMockups(req request) {
	store := r.svc.mockups
	defer store.follow()()
	store.renewDue(r.svc.now())
	for {
		panes, focus, changed := store.watch()
		b, _ := json.Marshal(struct {
			Panes []mockupPaneView `json:"panes"`
			Focus *focusView       `json:"focus,omitempty"`
		}{panes, focus})
		r.reply(answer{ID: req.ID, Event: b})
		select {
		case <-r.ctx.Done():
			return
		case <-changed:
		}
	}
}
