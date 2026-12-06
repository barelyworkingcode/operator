// Package credslot serves and fetches the credentials an adapter declares as slots (docs/DEVELOP.md,
// "Add a credential to an adapter").
package credslot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

const method = "credential.get"

// slotNames lists every slot name of every adapter, or only refreshable ones.
func slotNames(refreshOnly bool) []string {
	var names []string
	for _, a := range adapter.Names() {
		for _, s := range adapter.SlotsOf(a) {
			if (!refreshOnly || s.Refreshable) && !slices.Contains(names, s.Name) {
				names = append(names, s.Name)
			}
		}
	}
	return names
}

// Service serves credential.get from the node's own store. It serves slot names only.
type Service struct {
	StateDir string
	Store    secret.Store
	Logger   telemetry.Logger
}

func (s *Service) Register(srv *serve.Server) {
	srv.Handle(method, s.get)
	srv.Handle(putMethod, s.put)
}

func (s *Service) Close(context.Context) error { return nil }

func (s *Service) get(_ context.Context, req serve.Request) (any, error) {
	if err := s.check(req, method); err != nil {
		return nil, err
	}
	var p struct {
		Names []string `json:"names"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || len(p.Names) == 0 {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: method + ` params are {"names":[…]}`}
	}
	allowed := slotNames(false)
	out := make([]chiefpin.Secret, 0, len(p.Names))
	for _, n := range p.Names {
		if !slices.Contains(allowed, n) {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("%s is not a credential slot of any adapter", n)}
		}
		v, err := s.Store.Get(n)
		if errors.Is(err, secret.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("read credential %s: %v", n, err)}
		}
		out = append(out, chiefpin.Secret{Name: n, Value: v})
	}
	if s.Logger != nil {
		_ = s.Logger.Log(telemetry.Entry{Time: time.Now(), Level: "info", Op: method, Status: "ok",
			Msg: fmt.Sprintf("%s served to %s: %s", method, req.Caller.Device, strings.Join(p.Names, ", ")), Trace: telemetry.NewTrace()})
	}
	return map[string]any{"credentials": out}, nil
}

// check is the refusal shared by the methods: a pinned node, or a caller off the tailnet.
func (s *Service) check(req serve.Request, m string) error {
	if chief, ok, _ := chiefpin.Pinned(s.StateDir); ok {
		return &protocol.Error{Code: protocol.CodeForbidden, Message: fmt.Sprintf("this node takes its configuration from %s", chief)}
	}
	if req.Caller.Carrier != protocol.CarrierTailnet {
		return &protocol.Error{Code: protocol.CodeForbidden, Message: m + " is served to nodes over the tailnet"}
	}
	return nil
}

func (s *Service) put(_ context.Context, req serve.Request) (any, error) {
	if err := s.check(req, putMethod); err != nil {
		return nil, err
	}
	var p struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: putMethod + ` params are {"name","value"}`}
	}
	if !slices.Contains(slotNames(true), p.Name) {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("%s is not a refreshable credential slot", p.Name)}
	}
	if err := apply(s.Store, p.Name, p.Value); err != nil {
		return nil, err
	}
	if s.Logger != nil {
		_ = s.Logger.Log(telemetry.Entry{Time: time.Now(), Level: "info", Op: putMethod, Status: "ok",
			Msg: fmt.Sprintf("%s from %s: %s", putMethod, req.Caller.Device, p.Name), Trace: telemetry.NewTrace()})
	}
	return map[string]any{}, nil
}
