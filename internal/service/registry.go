package service

import (
	"context"
	"path/filepath"
	"slices"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// ListResult is the answer to service.list.
type ListResult struct {
	Services []Descriptor `json:"services"`
}

// Registry serves the store over the node protocol: service.list and the hello role.
type Registry struct {
	store *Store
	log   telemetry.Logger
}

func NewRegistry(store *Store, log telemetry.Logger) *Registry {
	return &Registry{store: store, log: log}
}

func (r *Registry) Register(srv *serve.Server) {
	srv.Handle("service.list", r.list)
	srv.AddNodeRoles(r.roles)
}

func (r *Registry) Close(context.Context) error { return nil }

// roles reads the file on each hello; a file that does not parse gives no role.
func (r *Registry) roles() []string {
	list, err := r.store.Load()
	if err != nil || len(list) == 0 {
		return nil
	}
	return []string{RoleService}
}

func (r *Registry) list(_ context.Context, req serve.Request) (any, error) {
	worker := req.Caller.Role == protocol.RoleWorker
	var services []string
	if worker {
		var err error
		if _, services, err = granted(filepath.Dir(r.store.Path()), req.Caller); err != nil {
			return nil, err
		}
	}
	entries, err := r.store.Load()
	if err != nil {
		telemetry.LogOp(r.log, "error", "service.list", err)
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "~/.op/services.json cannot be read", Hint: "fix ~/.op/services.json"}
	}
	out := ListResult{Services: []Descriptor{}}
	for _, e := range entries {
		if worker && !slices.Contains(services, e.Interface) {
			continue
		}
		out.Services = append(out.Services, e.Public())
	}
	return out, nil
}
