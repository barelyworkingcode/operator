package owner

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"barelyworkingcode/operator/internal/telemetry"
)

const maxBody = 64 << 10

//go:embed login.html
var loginPage []byte

// flowHandler serves the ceremony routes of one flow. A request whose Host is not the flow's host
// is refused, so a page on another name cannot drive the ceremony through the browser.
func (m *Store) flowHandler(f *flow, host string) http.Handler {
	mux := http.NewServeMux()
	guard := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !strings.EqualFold(r.Host, host) {
				reply(w, http.StatusForbidden, map[string]string{"error": "wrong host"})
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /login/"+f.code, guard(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; connect-src 'self'")
		mode := f.kind
		if mode == "recover" {
			mode = "enroll" // the page runs the same registration ceremony
		}
		_, _ = w.Write(bytes.Replace(loginPage, []byte("__MODE__"), []byte(mode), 1))
	}))
	mux.HandleFunc("POST /login/"+f.code+"/options", guard(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		if f.state != FlowOpen {
			f.mu.Unlock()
			reply(w, http.StatusGone, map[string]string{"error": "the flow has ended"})
			return
		}
		var challenge string
		if f.kind == "release_grant" {
			prop := m.newReleaseGrantProposal(f)
			challenge = ReleaseGrantChallenge(m.nodeID, prop)
			f.proposal = &prop
			f.challenge = challenge
		} else {
			f.challenge = randString(32)
			challenge = f.challenge
		}
		f.mu.Unlock()
		if f.kind == "login" || f.kind == "release_grant" {
			allow := []map[string]string{}
			for _, id := range m.PasskeyIDsFor(f.rpID) {
				allow = append(allow, map[string]string{"type": "public-key", "id": id})
			}
			reply(w, http.StatusOK, map[string]any{"mode": "get", "challenge": challenge, "rpId": f.rpID, "allowCredentials": allow})
			return
		}
		reply(w, http.StatusOK, map[string]any{
			"mode": "create", "challenge": challenge, "rpId": f.rpID, "algs": []int{algES256},
			"user": map[string]string{"id": f.userID, "name": "owner", "displayName": "Owner"},
		})
	}))
	mux.HandleFunc("POST /login/"+f.code+"/finish", guard(func(w http.ResponseWriter, r *http.Request) {
		// The challenge is spent by the first finish that sees it, right or wrong.
		f.mu.Lock()
		challenge := f.challenge
		proposal := f.proposal
		f.challenge = ""
		f.proposal = nil
		f.mu.Unlock()
		if challenge == "" {
			reply(w, http.StatusBadRequest, map[string]string{"error": "no open challenge: ask for options first"})
			return
		}
		var reg Registration
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
		if err == nil && f.kind == "login" {
			if err = m.completeLogin(f, body, challenge); err == nil {
				reply(w, http.StatusOK, map[string]bool{"ok": true})
				m.endFlow(f, FlowLoggedIn, "")
				return
			}
		} else if err == nil && f.kind == "release_grant" {
			if err = m.completeReleaseGrant(f, body, challenge, proposal); err == nil {
				reply(w, http.StatusOK, map[string]bool{"ok": true})
				m.endFlow(f, FlowLoggedIn, "")
				return
			}
		} else if err == nil {
			err = json.Unmarshal(body, &reg)
		}
		var spki []byte
		if err == nil {
			spki, err = verifyRegistration(reg, challenge, f.rpID, f.origin)
		}
		if err == nil {
			if serr := m.storeRegistration(f, reg.ID, spki); serr != nil {
				_ = m.logger.Log(telemetry.Entry{Time: m.clock(), Level: "error", Msg: "login: store passkey: " + serr.Error(),
					Op: "authz.login", Status: FlowFailed, Trace: telemetry.NewTrace()})
				msg := "could not store the passkey"
				if errors.Is(serr, errRecoverySpent) {
					msg = serr.Error()
				}
				reply(w, http.StatusInternalServerError, map[string]string{"error": msg})
				m.endFlow(f, FlowFailed, msg)
				return
			}
		}
		if err != nil {
			reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			m.endFlow(f, FlowFailed, err.Error())
			return
		}
		reply(w, http.StatusOK, map[string]bool{"ok": true})
		if f.kind == "recover" {
			m.endFlow(f, FlowLoggedIn, "")
			return
		}
		m.endFlow(f, FlowEnrolled, "")
	}))
	return mux
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

var errRecoverySpent = errors.New("the recovery code was already used")

// storeRegistration keeps a new passkey and settles the flow's recovery code. The first passkey gets a first code.
// A recovery flow spends its code, makes the next and mints the login; the old passkeys stay as they are.
// The new code waits on the flow for login.wait to hand over once, and is never logged.
func (m *Store) storeRegistration(f *flow, id string, spki []byte) error {
	m.login.storeMu.Lock()
	defer m.login.storeMu.Unlock()
	if f.kind == "recover" {
		if doc, err := m.readRecovery(); err != nil || doc.Hash != f.recoveryHash {
			return errRecoverySpent // checked before the passkey is stored, and again by spendRecovery
		}
	}
	before, rerr := m.readPasskeys()
	first := rerr == nil && len(before.Passkeys) == 0
	if _, err := m.addPasskey(id, f.rpID, spki); err != nil {
		return err
	}
	var code string
	var err error
	switch {
	case f.kind == "recover":
		if code, err = m.spendRecovery(f.recoveryHash); err != nil {
			return err
		}
		g, merr := m.MintLogin()
		if merr != nil {
			return merr
		}
		f.mu.Lock()
		f.grant = g
		f.mu.Unlock()
	case first:
		if code, err = m.newRecovery(); err != nil {
			return err
		}
	}
	f.mu.Lock()
	f.newRecovery = code
	f.mu.Unlock()
	return nil
}
