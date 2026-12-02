package page

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// deviceLinker is the device-link side of the node's passkey check; Options.Passkeys carries it when it can.
type deviceLinker interface {
	BeginDevice(rpID, origin string) (owner.DeviceLink, error)
	DeviceOptions(token string) (map[string]any, error)
	DeviceFinish(token string, body []byte) error
}

var _ deviceLinker = (*owner.Store)(nil)

func (s *Service) devices() deviceLinker {
	d, _ := s.opts.Passkeys.(deviceLinker)
	return d
}

const deviceHint = `set "tls":"tailnet" in ~/.op/page.json, or pass a base`

// deviceHandler answers passkey.add: a one-time link, on the host the Host policy allows.
func (s *Service) deviceHandler(_ context.Context, req serve.Request) (any, error) {
	if err := s.refuseCaller(req); err != nil {
		return nil, err
	}
	var p struct {
		Base string `json:"base"`
	}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "passkey.add params are base", Hint: "see docs/PROTOCOL.md"}
		}
	}
	dev := s.devices()
	if dev == nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node offers no passkeys"}
	}
	s.mu.Lock()
	running, cfg := s.running, s.cfg
	s.mu.Unlock()
	if !running {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node does not serve the page", Hint: startHint}
	}
	base := strings.TrimRight(p.Base, "/")
	if base == "" {
		var err error
		if base, err = s.tailnetBase(cfg); err != nil {
			return nil, err
		}
	} else if err := ValidBase(base); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("base %q is %v", p.Base, err)}
	}
	u, _ := url.Parse(base)
	pol := s.hostPolicy()
	rpID, origin, ok := pol.resolve(u.Host, u.Scheme == "https")
	if !ok {
		code := protocol.CodeBadParams
		if p.Base == "" {
			code = protocol.CodeFailed // the node's own name is not serving yet
		}
		return nil, &protocol.Error{Code: code, Message: fmt.Sprintf("base %q is not an address this page serves", base), Hint: "use " + strings.Join(slices.Compact([]string{pol.address(true), pol.address(false)}), " or ")}
	}
	link, err := dev.BeginDevice(rpID, origin)
	if err != nil {
		return nil, err
	}
	return map[string]string{"url": base + "/device/" + link.Token, "expires_at": link.ExpiresAt.UTC().Format(time.RFC3339), "rp_id": rpID}, nil
}

// tailnetBase is https://<name>, with the tailnet port unless it is 443, or the reason the node has no name.
func (s *Service) tailnetBase(cfg Config) (string, error) {
	if cfg.TLS != TLSTailnet {
		return "", &protocol.Error{Code: protocol.CodeFailed, Message: "the page is not served over HTTPS: page.json has no \"tls\":\"tailnet\"", Hint: deviceHint}
	}
	name, err := s.lookupName(true)
	if errors.Is(err, peernet.ErrJoining) {
		return "", &protocol.Error{Code: protocol.CodeFailed, Message: "the node is still joining the tailnet", Hint: "try again in a minute"}
	}
	if err != nil {
		st := refusal(err)
		return "", &protocol.Error{Code: protocol.CodeFailed, Message: st.Error, Hint: st.Hint}
	}
	if port := cfg.tailnetPort(); port != 443 {
		name += ":" + strconv.Itoa(port)
	}
	return "https://" + name, nil
}

// serveDevice answers the device link's routes, which need no sign-in: the token is the credential.
// It reports whether the request was one of them.
func (s *Service) serveDevice(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/static/device.js" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		serveFile(w, r, "device.js")
		return true
	}
	token, action, found := strings.Cut(strings.TrimPrefix(r.URL.Path, "/device/"), "/")
	dev := s.devices()
	if dev == nil || token == "" || !strings.HasPrefix(r.URL.Path, "/device/") {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	if pol := s.hostPolicy(); !pol.allows(r.Host, r.TLS != nil) {
		refuseHost(w, pol, r)
		return true
	}
	switch {
	case !found && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		serveFile(w, r, "device.html")
	case found && r.Method == http.MethodPost && action == "options":
		o, err := dev.DeviceOptions(token)
		if err != nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": err.Error()})
			return true
		}
		writeJSON(w, http.StatusOK, o)
	case found && r.Method == http.MethodPost && action == "finish":
		body, err := io.ReadAll(io.LimitReader(r.Body, maxSigninBody))
		if err == nil {
			err = dev.DeviceFinish(token, body)
		}
		var ve *owner.DeviceError
		switch {
		case errors.As(err, &ve):
			s.log("error", "page.device", ve.Err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not store the passkey"})
			return true
		case err != nil:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return true
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		http.NotFound(w, r)
	}
	return true
}
