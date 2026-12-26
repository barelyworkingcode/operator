package page

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

const (
	appPairPoll    = 25 * time.Second
	maxAppPairBody = 64 << 10
	appPairRoute   = "/app/pair"
	deviceHeader   = "Op-Device"
	deviceKeyHdr   = "Op-Device-Key"
)

// appPairer is the app-pairing side of the node's passkey check; Options.Passkeys carries it when it can.
type appPairer interface {
	BeginAppPair(p owner.AppPair) (owner.FlowInfo, error)
	WaitAppPair(ctx context.Context, flowID, nodeID string) (owner.AppPairStatus, error)
	AppDevices() ([]owner.AppDevice, error)
	RemoveAppDevice(id string) error
	CheckAppDevice(id, key, nodeID string) bool
	AppApprovePub(id string) string
	SetAppPush(p owner.AppPush) error
	RemoveAppPushNode(nodeID string) error
	RemoveAppPush(id string) error
	AppPushes() ([]owner.AppPush, error)
}

var _ appPairer = (*owner.Store)(nil)

func (s *Service) appPairs() appPairer {
	a, _ := s.opts.Passkeys.(appPairer)
	return a
}

// onTailnetTLS is true for a request that came in on the tailnet HTTPS listener.
func onTailnetTLS(r *http.Request) bool {
	on, _ := r.Context().Value(tailnetCtxKey{}).(bool)
	return on && r.TLS != nil
}

// serveAppPair answers the two pairing routes, which need no sign-in. It reports whether r was one of them.
func (s *Service) serveAppPair(w http.ResponseWriter, r *http.Request) bool {
	pairs := s.appPairs()
	if pairs == nil || !onTailnetTLS(r) {
		return false
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == appPairRoute:
		s.beginAppPair(w, r, pairs)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, appPairRoute+"/") && len(r.URL.Path) > len(appPairRoute)+1:
		s.pollAppPair(w, r, pairs, strings.TrimPrefix(r.URL.Path, appPairRoute+"/"))
	default:
		return false
	}
	return true
}

func (s *Service) beginAppPair(w http.ResponseWriter, r *http.Request, pairs appPairer) {
	var body struct {
		ApprovePub string `json:"approve_pub"`
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, maxAppPairBody))
	if len(bytes.TrimSpace(b)) > 0 && json.Unmarshal(b, &body) != nil || body.ApprovePub != "" && approveKey(body.ApprovePub) == nil {
		writeErr(w, http.StatusBadRequest, "approve_pub is a P-256 public key")
		return
	}
	src, ok := s.opts.TLS.(TailnetIdentity)
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "identity lookup failed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), whoIsWait)
	defer cancel()
	id, err := src.WhoIs(ctx, r.RemoteAddr)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "identity lookup failed")
		return
	}
	_, devices := s.tailnetGate(r)
	label, ok, reason := authz.AppPairAdmit(src.OwnerLogin(), devices, authz.AppPeer{Device: id.Device, Login: id.Login, ID: id.ID, Tags: id.Tags, Shared: id.Shared})
	if !ok {
		writeErr(w, http.StatusForbidden, "this device may not pair: "+reason)
		return
	}
	info, err := pairs.BeginAppPair(owner.AppPair{Device: id.Device, Label: label, NodeID: id.ID, ApprovePub: body.ApprovePub})
	if err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) && (strings.HasPrefix(pe.Message, "no passkey is enrolled") || strings.HasPrefix(pe.Message, "this node holds no passkey")) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": pe.Message, "hint": pe.Hint})
			return
		}
		s.log("error", "page.apppair", err)
		writeErr(w, http.StatusInternalServerError, "could not begin pairing")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		owner.FlowInfo
		Label string `json:"label"`
	}{info, label})
}

func (s *Service) pollAppPair(w http.ResponseWriter, r *http.Request, pairs appPairer, flow string) {
	src, ok := s.opts.TLS.(TailnetIdentity)
	if !ok {
		writeErr(w, http.StatusServiceUnavailable, "identity lookup failed")
		return
	}
	who, cancelWho := context.WithTimeout(r.Context(), whoIsWait)
	id, err := src.WhoIs(who, r.RemoteAddr)
	cancelWho()
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "identity lookup failed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), appPairPoll)
	defer cancel()
	st, err := pairs.WaitAppPair(ctx, flow, id.ID)
	var pe *protocol.Error
	switch {
	case errors.As(err, &pe) && pe.Code == protocol.CodeNotFound:
		writeErr(w, http.StatusNotFound, pe.Message)
	case err != nil:
		s.log("error", "page.apppair", err)
		writeErr(w, http.StatusInternalServerError, "pairing failed")
	case st.State == "expired" || st.State == "failed" || st.State == "cancelled":
		writeJSON(w, http.StatusGone, st)
	default:
		writeJSON(w, http.StatusOK, st)
	}
}

// deviceSignIn answers a /ws request that carries Op-Device on the tailnet listener. It reports whether the
// request was one; id is the device id when it is paired, and the request is answered already when not.
func (s *Service) deviceSignIn(w http.ResponseWriter, r *http.Request) (id string, handled bool) {
	dev := r.Header.Get(deviceHeader)
	if r.URL.Path != "/ws" || dev == "" || !onTailnetTLS(r) {
		return "", false
	}
	if !s.appDevice(r) {
		writeErr(w, http.StatusUnauthorized, "device not paired")
		return "", true
	}
	return dev, true
}

// appDevice reports whether r carries the key of the paired app its Op-Device names, from the tailnet node it paired from.
func (s *Service) appDevice(r *http.Request) bool {
	pairs := s.appPairs()
	src, ok := s.opts.TLS.(TailnetIdentity)
	if pairs == nil || !ok {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), whoIsWait)
	defer cancel()
	who, err := src.WhoIs(ctx, r.RemoteAddr)
	return err == nil && pairs.CheckAppDevice(r.Header.Get(deviceHeader), r.Header.Get(deviceKeyHdr), who.ID)
}

// tailnetHuman reports whether r arrived on the tailnet HTTPS listener from a device authz.DirectAdmit admits:
// tag:op-human, or untagged with the owner login, named human-<label>. Returns its label when admitted.
func (s *Service) tailnetHuman(r *http.Request) (string, bool) {
	if !onTailnetTLS(r) {
		return "", false
	}
	src, ok := s.opts.TLS.(TailnetIdentity)
	if !ok {
		return "", false
	}
	ctx, cancel := context.WithTimeout(r.Context(), whoIsWait)
	defer cancel()
	id, err := src.WhoIs(ctx, r.RemoteAddr)
	if err != nil {
		return "", false
	}
	label, admitted, _ := authz.DirectAdmit(src.OwnerLogin(), authz.AppPeer{Device: id.Device, Login: id.Login, ID: id.ID, Tags: id.Tags, Shared: id.Shared})
	return label, admitted
}

func (s *Service) appsHandler(_ context.Context, req serve.Request) (any, error) {
	if err := s.refuseCaller(req); err != nil {
		return nil, err
	}
	pairs := s.appPairs()
	if pairs == nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node offers no app pairing"}
	}
	apps, err := pairs.AppDevices()
	if err != nil {
		return nil, err
	}
	if apps == nil {
		apps = []owner.AppDevice{}
	}
	pushes, err := pairs.AppPushes()
	if err != nil {
		return nil, err
	}
	for i := range pushes {
		pushes[i].Token = ""
	}
	return map[string]any{"apps": apps, "push": pushes}, nil
}

func (s *Service) appsRmHandler(_ context.Context, req serve.Request) (any, error) {
	if err := s.refuseCaller(req); err != nil {
		return nil, err
	}
	var p struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.ID == "" {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "page.apps.rm params are id", Hint: "see docs/PROTOCOL.md"}
	}
	pairs := s.appPairs()
	if pairs == nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node offers no app pairing"}
	}
	if pushes, err := pairs.AppPushes(); err == nil {
		for _, pr := range pushes {
			if pr.ID == p.ID {
				if err := pairs.RemoveAppPush(p.ID); err != nil {
					return nil, err
				}
				return map[string]string{"removed": p.ID}, nil
			}
		}
	}
	if err := pairs.RemoveAppDevice(p.ID); err != nil {
		return nil, err
	}
	s.mu.Lock()
	var socks []*wsConn
	for w, d := range s.sockets {
		if d == p.ID {
			socks = append(socks, w)
		}
	}
	s.mu.Unlock()
	for _, w := range socks {
		w.close(closeNormal)
	}
	return map[string]string{"removed": p.ID}, nil
}
