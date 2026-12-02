package page

import (
	"net/http"
	"strings"

	"barelyworkingcode/operator/internal/owner"
)

// AskAnswerer is the node's ask list and answer, as the page sees them. The page type-asserts its
// PasskeyVerifier to it; a verifier without it leaves the card to `op owner approve`.
type AskAnswerer interface {
	Asks() []owner.Ask
	AnswerAsk(id string, yes bool, door string) error
	GrantAskOptions(id, rpID, origin string) (challenge string, ok bool) // ok false: not a pending release-grant ask
	SignGrantAsk(id string, assertion []byte) (ok bool, err error)       // ok false: not a release-grant ask
}

// serveAsk answers POST /asks/<id>/options and /asks/<id>/finish, after the page sign-in. A yes needs a
// passkey tap that verifies against the challenge of that ask; the page key alone never answers yes.
func (s *Service) serveAsk(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/asks/"), "/")
	answerer, _ := s.opts.Passkeys.(AskAnswerer)
	if len(parts) != 2 || (parts[1] != "options" && parts[1] != "finish") || s.pk == nil || answerer == nil {
		http.NotFound(w, r)
		return
	}
	id := parts[0]
	pol := s.hostPolicy()
	rpID, origin, ok := pol.resolve(r.Host, r.TLS != nil)
	if !ok {
		refuseHost(w, pol, r)
		return
	}
	pending := false
	for _, a := range answerer.Asks() {
		pending = pending || a.ID == id
	}
	if !pending {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "no pending ask " + id})
		return
	}
	if parts[1] == "options" {
		allow := []map[string]string{}
		for _, cid := range s.pk.verifier.PasskeyIDsFor(rpID) {
			allow = append(allow, map[string]string{"type": "public-key", "id": cid})
		}
		if len(allow) == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"mode": "get", "allowCredentials": allow, "rpId": rpID})
			return
		}
		c, grant := answerer.GrantAskOptions(id, rpID, origin)
		if !grant {
			c = s.askCh.issue(id)
		}
		if c == "" {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many answers open; try again shortly"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"mode": "get", "challenge": c, "rpId": rpID, "allowCredentials": allow})
		return
	}
	body, challenge, err := finishChallenge(r)
	if err == nil {
		if ok, serr := answerer.SignGrantAsk(id, body); ok {
			if serr != nil {
				s.log("warn", "page.ask", serr)
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": serr.Error()})
				return
			}
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
	}
	if err != nil || !s.askCh.spend(challenge, id) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no open challenge for this ask: ask for options first"})
		return
	}
	if err := s.pk.verifier.VerifyAssertion(body, challenge, rpID, origin); err != nil {
		s.log("warn", "page.ask", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := answerer.AnswerAsk(id, true, "passkey"); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
