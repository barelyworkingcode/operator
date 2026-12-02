package template

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/template"
)

type buildParams struct {
	Template string `json:"template"`
}

// BuildService handles the node's template.build method.
type BuildService struct {
	deps   base.Deps
	logger telemetry.Logger
}

func NewBuildService(deps base.Deps, logger telemetry.Logger) *BuildService {
	return &BuildService{deps: deps, logger: logger}
}

func (s *BuildService) Register(srv *serve.Server) {
	srv.Handle("template.build", s.handle)
}

func (s *BuildService) Close(context.Context) error { return nil }

func (s *BuildService) handle(_ context.Context, req serve.Request) (any, error) {
	var p buildParams
	if len(req.Params) > 0 && string(req.Params) != "null" {
		dec := json.NewDecoder(strings.NewReader(string(req.Params)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return nil, &protocol.Error{
				Code:    protocol.CodeBadParams,
				Message: `template.build params are {"template": "<name>"}`,
				Hint:    "run: op help template build",
			}
		}
	}
	if err := template.ValidName(p.Template); err != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: err.Error(), Hint: "run: op help template build"}
	}
	t, err := template.Load(s.deps.StateDir, p.Template)
	if err != nil {
		if errors.Is(err, template.ErrNotFound) {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: err.Error(), Hint: "run: op template ls"}
		}
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "check the template definition on the node"}
	}
	self := hosts.Local
	if cfg, joined, err := mesh.LoadConfig(s.deps.StateDir); err == nil && joined {
		self = cmp.Or(cfg.Name, self)
	}
	start := time.Now()
	out := updateLocal(s.deps, self, t, template.Build)
	node := out.withReason()
	if s.logger != nil {
		level := "info"
		if out.State == stateFailed {
			level = "warn"
		}
		entry := telemetry.Entry{
			Time:       time.Now(),
			Level:      level,
			Op:         "template.build",
			Status:     out.State,
			DurationMS: time.Since(start).Milliseconds(),
			Trace:      req.Trace,
			Session:    req.Caller.Session,
			Msg: fmt.Sprintf("template=%s state=%s caller=%s session=%s",
				t.Name, out.State, req.Caller.Role, req.Caller.Session),
		}
		if out.State == stateFailed {
			entry.Error = out.Reason
		}
		_ = s.logger.Log(entry)
	}
	return updateDocument{
		Template: t.Name,
		Recipe:   template.Recipe(t),
		Nodes:    []updateNode{node},
	}, nil
}
