package service

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
)

// granted is the project and services of the container worker calling. An error is the refusal of any other worker.
// The tailnet's device id decides, because a container could take a device name that is free.
func granted(stateDir string, c protocol.Caller) (name string, services []string, err error) {
	msg, hint := authz.Refusal(c.Session, "worker", "service")
	refused := &protocol.Error{Code: protocol.CodeForbidden, Message: msg, Hint: hint}
	if !c.WorkerNode() || c.DeviceID == "" {
		return "", nil, refused
	}
	file, err := hosts.Load(stateDir)
	if err != nil {
		return "", nil, refused
	}
	h, ok := file.Find(strings.TrimPrefix(c.Device, "op-"))
	if !ok || h.Container == nil || h.Container.PeerID != c.DeviceID {
		return "", nil, refused
	}
	projects, err := project.Load(stateDir)
	if err != nil {
		return "", nil, refused
	}
	p, _ := projects.Find(h.Container.Project)
	return h.Container.Project, p.Services, nil
}

// WorkerInputBytes is the largest input a worker may submit. It cannot call service.put, so submit carries it all.
const WorkerInputBytes = 393216

// checkWorker refuses a worker's submit of a service its project has no grant for, or of an input it cannot complete.
func (s *Store) checkWorker(c protocol.Caller, p SubmitParams) error {
	if c.Role != protocol.RoleWorker {
		return nil
	}
	name, services, err := granted(filepath.Dir(s.path), c)
	if err != nil {
		return err
	}
	if slices.Contains(services, p.Interface) {
		switch {
		case p.Size > WorkerInputBytes:
			return badParams("size %d is over a worker's limit of %d bytes", p.Size, WorkerInputBytes)
		case int64(len(p.Data)) != p.Size:
			return badParams("a worker sends its whole input in service.submit: data is %d of %d bytes", len(p.Data), p.Size)
		}
		return nil
	}
	return &protocol.Error{Code: protocol.CodeForbidden,
		Message: fmt.Sprintf("denied: project %q has no grant for service %q", name, p.Interface),
		Hint:    fmt.Sprintf("on the chief: op project set %s --service %s", name, p.Interface)}
}
