package page

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/owner"
)

const appPushRoute = "/app/push"

var pushToken = regexp.MustCompile(`^[0-9a-fA-F]{1,200}$`)

// pushCaller names the device behind r the way serveAppAsk admits it: a paired app (Op-Device) or, with no
// Op-Device header, a device authz.DirectAdmit admits. Its node id keys the registration.
func (s *Service) pushCaller(r *http.Request) (nodeID, label, device string, ok bool) {
	pairs := s.appPairs()
	src, has := s.opts.TLS.(TailnetIdentity)
	if pairs == nil || !has {
		return "", "", "", false
	}
	ctx, cancel := context.WithTimeout(r.Context(), whoIsWait)
	defer cancel()
	who, err := src.WhoIs(ctx, r.RemoteAddr)
	if err != nil || who.ID == "" {
		return "", "", "", false
	}
	if dev := r.Header.Get(deviceHeader); dev != "" {
		if !pairs.CheckAppDevice(dev, r.Header.Get(deviceKeyHdr), who.ID) {
			return "", "", "", false
		}
		apps, _ := pairs.AppDevices()
		for _, a := range apps {
			if a.ID == dev {
				return who.ID, a.Label, a.Device, true
			}
		}
		return "", "", "", false
	}
	label, admitted, _ := authz.DirectAdmit(src.OwnerLogin(), authz.AppPeer{Device: who.Device, Login: who.Login, ID: who.ID, Tags: who.Tags, Shared: who.Shared})
	return who.ID, label, who.Device, admitted
}

// serveAppPush answers PUT and DELETE /app/push on the tailnet HTTPS listener: the device registers or
// removes its own APNs token. It reports whether r was the route.
func (s *Service) serveAppPush(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != appPushRoute || (r.Method != http.MethodPut && r.Method != http.MethodDelete) || !onTailnetTLS(r) {
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	nodeID, label, device, ok := s.pushCaller(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "device not paired")
		return true
	}
	pairs := s.appPairs()
	if r.Method == http.MethodDelete {
		if err := pairs.RemoveAppPushNode(nodeID); err != nil {
			s.log("error", "page.push", err)
			writeErr(w, http.StatusInternalServerError, "could not remove the push registration")
			return true
		}
		writeOK(w)
		return true
	}
	var body struct {
		Token string `json:"token"`
		Env   string `json:"env"`
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, maxAppPairBody+1))
	if err != nil || len(b) > maxAppPairBody || json.Unmarshal(b, &body) != nil || !pushToken.MatchString(body.Token) || (body.Env != "sandbox" && body.Env != "production") {
		writeErr(w, http.StatusBadRequest, "token is a hex APNs device token and env is sandbox or production")
		return true
	}
	if err := pairs.SetAppPush(owner.AppPush{Label: label, Device: device, NodeID: nodeID, Env: body.Env, Token: body.Token}); err != nil {
		s.log("error", "page.push", err)
		writeErr(w, http.StatusInternalServerError, "could not store the push registration")
		return true
	}
	writeOK(w)
	return true
}
