package page

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"barelyworkingcode/operator/internal/protocol"
)

const appAskRoute = "/app/asks/"

// approveKey parses an approve key, a base64url SEC1 uncompressed P-256 point; nil when it is not one.
func approveKey(enc string) *ecdsa.PublicKey {
	b, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		return nil
	}
	k, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), b)
	if err != nil {
		return nil
	}
	return k
}

// serveAppAsk answers POST /app/asks/<id>/yes on the tailnet HTTPS listener. A paired app (Op-Device) proves
// the yes with its approve key's signature over "op-app-ask/1\n<id>"; an admitted tag:op-human device with no
// Op-Device header answers directly. The ask takes one answer and its id is never reused. It reports whether r
// was the route.
func (s *Service) serveAppAsk(w http.ResponseWriter, r *http.Request) bool {
	id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, appAskRoute), "/yes")
	answerer, _ := s.opts.Passkeys.(AskAnswerer)
	if !ok || id == "" || strings.Contains(id, "/") || r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, appAskRoute) ||
		answerer == nil || !onTailnetTLS(r) {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	var door string
	if dev := r.Header.Get(deviceHeader); dev != "" {
		pairs := s.appPairs()
		if pairs == nil || !s.appDevice(r) {
			writeErr(w, http.StatusUnauthorized, "device not paired")
			return true
		}
		var body struct {
			Signature string `json:"signature"`
		}
		b, _ := io.ReadAll(io.LimitReader(r.Body, maxAppPairBody))
		_ = json.Unmarshal(b, &body)
		sig, err := base64.RawURLEncoding.DecodeString(body.Signature)
		pub := approveKey(pairs.AppApprovePub(dev))
		msg := sha256.Sum256([]byte("op-app-ask/1\n" + id))
		if err != nil || pub == nil || !ecdsa.VerifyASN1(pub, msg[:], sig) {
			writeErr(w, http.StatusBadRequest, "the signature does not verify")
			return true
		}
		door = "app:" + dev
	} else {
		label, admitted := s.tailnetHuman(r)
		if !admitted {
			writeErr(w, http.StatusUnauthorized, "device not paired")
			return true
		}
		door = "human:" + label
	}
	var pe *protocol.Error
	switch err := answerer.AnswerAsk(id, true, door); {
	case err == nil:
		writeOK(w)
	case errors.As(err, &pe) && pe.Code == protocol.CodeNotFound:
		writeErr(w, http.StatusNotFound, pe.Message)
	case errors.As(err, &pe) && strings.HasPrefix(pe.Message, "a release grant is signed with the passkey"):
		writeJSON(w, http.StatusConflict, map[string]string{"error": pe.Message, "hint": "tap Allow on its card in the page"})
	default:
		s.log("error", "page.ask", err)
		writeErr(w, http.StatusInternalServerError, "could not answer the ask")
	}
	return true
}
