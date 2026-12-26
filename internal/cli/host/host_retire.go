package host

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/vault"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/driver"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/telemetry"
)

type WorkerSweep struct {
	Removed  []RetiredWorker `json:"removed"`
	Kept     []KeptWorker    `json:"kept"`
	Warnings []string        `json:"warnings,omitempty"`
}

// keep records a worker left in place, with the error on one line.
func (s *WorkerSweep) keep(host string, err error) {
	s.Kept = append(s.Kept, KeptWorker{Host: host, Reason: strings.Join(strings.Fields(err.Error()), " ")})
}

type RetiredWorker struct {
	Host      string   `json:"host"`
	Devices   []string `json:"devices,omitempty"`
	SavedWork string   `json:"saved_work,omitempty"`
}

type KeptWorker struct {
	Host   string `json:"host"`
	Reason string `json:"reason"`
}

// ReapTopicWorkers checks /work of each container of topicID (rowed or rowless) and destroys clean ones
// whatever runs inside. Any dirty or unverifiable container is kept and reported in sweep.Kept.
// With force, work checks are skipped and all topic containers are destroyed. The project cache stays.
func ReapTopicWorkers(ctx context.Context, deps base.Deps, topicID string, force bool) (WorkerSweep, error) {
	unlock, err := projecthost.Lock(ctx, deps.StateDir)
	if err != nil {
		return WorkerSweep{}, err
	}
	defer unlock()
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return WorkerSweep{}, err
	}
	var sweep WorkerSweep
	_, joined, meshErr := mesh.LoadConfig(deps.StateDir)
	for _, h := range file.Hosts {
		if c := h.Container; c == nil || !c.Worker || c.Topic != topicID {
			continue
		}
		retired, err := retireTopicWorker(ctx, deps, h, joined, meshErr, force)
		if err != nil {
			sweep.keep(h.Name, err)
			continue
		}
		sweep.Removed = append(sweep.Removed, retired)
	}
	if err := reapRowlessContainers(ctx, deps, file, topicID, force, &sweep); err != nil {
		return sweep, err
	}
	return sweep, nil
}

// retireTopicWorker checks /work via WorkTreeSafe (unless force), then stops and destroys the container
// without archiving on VM engines or skipping running sessions.
func retireTopicWorker(ctx context.Context, deps base.Deps, h hosts.Host, joined bool, meshErr error, force bool) (RetiredWorker, error) {
	rt, err := hostenv.HostRuntime(deps, h)
	if err != nil {
		return RetiredWorker{}, err
	}
	if !force {
		if h, err = withoutMountedDir(deps, h); err != nil {
			return RetiredWorker{}, err
		}
		if err := projecthost.WorkTreeSafe(ctx, rt, h); err != nil && !errors.Is(err, container.ErrNotFound) {
			return RetiredWorker{}, err
		}
	}
	return removeRetired(ctx, deps, h, joined, meshErr, "")
}

// reapRowlessContainers checks and destroys this node's containers that carry the topic's label and no host row names,
// in every engine on this OS that can list what it holds. An engine that is not there has no such container.
func reapRowlessContainers(ctx context.Context, deps base.Deps, file hosts.File, topicID string, force bool, sweep *WorkerSweep) error {
	nodeID, err := authz.NodeID(deps.StateDir)
	if err != nil {
		return err
	}
	return hostenv.ForEachInventory(deps, func(_ string, rt container.Runtime, inv container.Inventory) error {
		if inv == nil {
			return nil
		}
		if err := rt.Check(ctx); errors.Is(err, container.ErrUnavailable) {
			return nil
		} else if err != nil {
			return err
		}
		held, err := inv.Containers(ctx, container.TopicLabel)
		if errors.Is(err, container.ErrUnavailable) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, c := range held {
			if _, rowed := file.Find(c.Name); !rowed && c.Labels[container.TopicLabel] == topicID && c.Labels[container.NodeIDLabel] == nodeID {
				reapRowless(ctx, rt, c, force, sweep)
			}
		}
		return nil
	})
}

// reapRowless checks /work of one rowless container (unless force or TestRunLabel) and stops and destroys it.
func reapRowless(ctx context.Context, rt container.Runtime, c container.Held, force bool, sweep *WorkerSweep) {
	name := c.Name
	if !force && c.Labels[container.TestRunLabel] == "" {
		h := hosts.Host{
			Name: name,
			Kind: hosts.KindContainer,
			Container: &hosts.Container{
				Project:  c.Labels[container.ProjectLabel],
				Runtime:  rt.Name(),
				NodeMain: true,
			},
		}
		if err := projecthost.WorkTreeSafe(ctx, rt, h); err != nil {
			sweep.keep(name, err)
			return
		}
	}
	if c.State == "running" {
		if err := rt.Stop(ctx, name); err != nil && !errors.Is(err, container.ErrNotFound) {
			sweep.keep(name, err)
			return
		}
	}
	if err := rt.Destroy(ctx, name); err != nil && !errors.Is(err, container.ErrNotFound) {
		sweep.keep(name, err)
		return
	}
	sweep.Removed = append(sweep.Removed, RetiredWorker{Host: name})
}

// RetireKilledWorker removes the container of a worker after a kill left it with no session. It keeps the
// history volumes; for VM workers, unpushed /work is archived to <state>/kept-work/ before destroying the VM.
// A row that is gone, still starting or not a worker is left alone, with nothing removed and nothing kept.
func RetireKilledWorker(ctx context.Context, deps base.Deps, hostName string) (removed bool, kept, savedWork string, err error) {
	unlock, err := projecthost.Lock(ctx, deps.StateDir)
	if err != nil {
		return false, "", "", err
	}
	defer unlock()
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return false, "", "", err
	}
	h, ok := file.Find(hostName)
	if !ok || h.Container == nil || !h.Container.Worker || h.Container.Starting {
		return false, "", "", nil
	}
	_, joined, meshErr := mesh.LoadConfig(deps.StateDir)
	retired, _, err := retireWorker(ctx, deps, h, joined, meshErr, false)
	if err != nil {
		var unsafe *projecthost.UnsafeError
		if errors.As(err, &unsafe) {
			return false, unsafe.Reason, "", nil
		}
		return false, "", "", err
	}
	return true, "", retired.SavedWork, nil
}

// RetireParams are the params of the worker.retire RPC.
type RetireParams struct {
	Host string `json:"host"`
}

// RetireResult is the result of the worker.retire RPC.
type RetireResult struct {
	Removed   bool   `json:"removed"`
	Kept      string `json:"kept,omitempty"`
	SavedWork string `json:"saved_work,omitempty"`
}

// RetireService handles the node's worker.retire RPC.
type RetireService struct {
	deps   base.Deps
	logger telemetry.Logger
}

func NewRetireService(deps base.Deps, logger telemetry.Logger) *RetireService {
	return &RetireService{deps: deps, logger: logger}
}

func (s *RetireService) Register(srv *serve.Server) {
	srv.Handle("worker.retire", s.handle)
}

func (s *RetireService) Close(context.Context) error { return nil }

func (s *RetireService) handle(ctx context.Context, req serve.Request) (any, error) {
	var p RetireParams
	if len(req.Params) > 0 && string(req.Params) != "null" {
		dec := json.NewDecoder(strings.NewReader(string(req.Params)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return nil, &protocol.Error{
				Code:    protocol.CodeBadParams,
				Message: `worker.retire params are {"host": "<worker-host>"}`,
			}
		}
	}
	if p.Host == "" || hosts.ValidName(p.Host) != nil {
		return nil, &protocol.Error{
			Code:    protocol.CodeBadParams,
			Message: `worker.retire params are {"host": "<worker-host>"}`,
		}
	}
	if req.Caller.Role == protocol.RoleChief && req.Caller.Lead {
		file, err := hostenv.HostLoad(s.deps)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
		}
		if h, ok := file.Find(p.Host); ok {
			if h.Container == nil || !h.Container.Worker || h.Container.Topic == "" || h.Container.Topic != req.Caller.Topic {
				return nil, &protocol.Error{
					Code:    protocol.CodeForbidden,
					Message: "a lead may retire only workers of its own topic",
				}
			}
		}
	}
	removed, kept, savedWork, err := RetireKilledWorker(ctx, s.deps, p.Host)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
	}
	if s.logger != nil {
		_ = s.logger.Log(telemetry.Entry{
			Time: time.Now(), Level: "info", Msg: "worker.retire " + p.Host,
			Op: "worker.retire", Status: "ok", Trace: req.Trace,
		})
	}
	return RetireResult{Removed: removed, Kept: kept, SavedWork: savedWork}, nil
}

// TopicReaper is the node's session.TopicContainerReaper.
type TopicReaper struct{ deps base.Deps }

func NewTopicReaper(deps base.Deps) TopicReaper { return TopicReaper{deps} }

func (r TopicReaper) ReapTopicContainers(ctx context.Context, topicID string, force bool) (session.ReapResult, error) {
	sweep, err := ReapTopicWorkers(ctx, r.deps, topicID, force)
	res := session.ReapResult{Warnings: sweep.Warnings}
	for _, removed := range sweep.Removed {
		res.Removed = append(res.Removed, removed.Host)
		res.Handled = append(res.Handled, removed.Host)
	}
	for _, kept := range sweep.Kept {
		res.Kept = append(res.Kept, session.KeptContainer{Host: kept.Host, Reason: kept.Reason})
		res.Handled = append(res.Handled, kept.Host)
	}
	return res, err
}

// RetireIdleProjectWorkers removes safe, unassigned workers of key while the caller holds the launch lock.
// Pinned driver:* workers are kept warm for project reuse and never destroyed here.
func RetireIdleProjectWorkers(ctx context.Context, deps base.Deps, key string) (WorkerSweep, error) {
	return retireMatching(ctx, deps, func(h hosts.Host) bool {
		c := h.Container
		if _, isDriver := driver.ParseEngine(c.RuntimeName()); isDriver {
			return false
		}
		return c.Worker && c.Project == key && c.Topic == "" && !c.Starting
	})
}

// WorkerLiveSessions names the sessions in a running worker container/VM that have not ended.
func WorkerLiveSessions(ctx context.Context, deps base.Deps, h hosts.Host) ([]string, error) {
	rt, err := hostenv.HostRuntime(deps, h)
	if err != nil {
		return nil, err
	}
	info, err := rt.Inspect(ctx, h.Name)
	if errors.Is(err, container.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info.State != "running" {
		return nil, nil
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, release, err := hostenv.HostConnect(cctx, deps, h, "")
	if err != nil {
		return nil, err
	}
	defer release()
	defer conn.Close()
	if conn.Hello.Caller.Role != protocol.RoleOperator {
		return nil, base.Failed("run: op container rm "+h.Name+" --destroy --yes", "cannot check sessions of %q: node rates door %s, not operator", h.Name, conn.Hello.Caller.Role)
	}
	var rows struct {
		Sessions []struct {
			Name  string         `json:"name"`
			State protocol.State `json:"state"`
		} `json:"sessions"`
	}
	if err := conn.Call(cctx, "ps", struct{}{}, &rows); err != nil {
		return nil, err
	}
	var live []string
	for _, row := range rows.Sessions {
		if !row.State.Ended() {
			live = append(live, row.Name)
		}
	}
	return live, nil
}

// StopIdlePinnedWorker stops one running driver:* worker with zero live sessions to free a worker slot,
// keeping its disk and host row intact. It returns the stopped host name, or "" and the <host>/<session>
// of each live session in the running driver workers it skipped.
func StopIdlePinnedWorker(ctx context.Context, deps base.Deps, excludeName string) (stopped string, busy []string, err error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return "", nil, err
	}
	for _, h := range file.Hosts {
		c := h.Container
		if h.Kind != hosts.KindContainer || c == nil || !c.Worker || c.Starting || h.Name == excludeName {
			continue
		}
		if _, isDriver := driver.ParseEngine(c.RuntimeName()); !isDriver {
			continue
		}
		rt, err := hostenv.HostRuntime(deps, h)
		if err != nil {
			continue
		}
		info, err := rt.Inspect(ctx, h.Name)
		if err != nil || info.State != "running" {
			continue
		}
		live, err := WorkerLiveSessions(ctx, deps, h)
		if err != nil {
			continue
		}
		if len(live) > 0 {
			for _, s := range live {
				busy = append(busy, h.Name+"/"+s)
			}
			continue
		}
		if err := rt.Stop(ctx, h.Name); err != nil {
			continue
		}
		return h.Name, nil, nil
	}
	return "", busy, nil
}

// DestroyPinnedWorker destroys an idle pinned worker VM/container and removes its host row for --refresh.
// Refuses with exit 1 if a live session is still running inside it.
func DestroyPinnedWorker(ctx context.Context, deps base.Deps, h hosts.Host) error {
	live, err := WorkerLiveSessions(ctx, deps, h)
	if err != nil {
		var be *base.Error
		if errors.As(err, &be) {
			return be
		}
		return base.Failed("check host "+h.Name+" and try again", "cannot check sessions on %s: %v", h.Name, err)
	}
	if len(live) > 0 {
		return base.Failed("stop the running session first, then run op start --refresh again", "cannot refresh %s: a session is still running", h.Name)
	}
	_, joined, meshErr := mesh.LoadConfig(deps.StateDir)
	if _, err := removeRetired(ctx, deps, h, joined, meshErr, ""); err != nil {
		var be *base.Error
		if errors.As(err, &be) {
			return be
		}
		return base.Failed("run: op container rm "+h.Name+" --destroy --yes", "cannot refresh %s: %v", h.Name, err)
	}
	return nil
}

// RetireIdleWorkers removes safe, unassigned workers named in names. It takes the launch lock itself.
// Pinned driver:* workers are kept warm for project reuse and never destroyed here.
func RetireIdleWorkers(ctx context.Context, deps base.Deps, names map[string]bool) (WorkerSweep, error) {
	if len(names) == 0 {
		return WorkerSweep{}, nil
	}
	unlock, err := projecthost.Lock(ctx, deps.StateDir)
	if err != nil {
		return WorkerSweep{}, err
	}
	defer unlock()
	return retireMatching(ctx, deps, func(h hosts.Host) bool {
		c := h.Container
		if _, isDriver := driver.ParseEngine(c.RuntimeName()); isDriver {
			return false
		}
		return c.Worker && c.Topic == "" && !c.Starting && names[h.Name]
	})
}

func retireMatching(ctx context.Context, deps base.Deps, match func(hosts.Host) bool) (WorkerSweep, error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return WorkerSweep{}, err
	}
	var sweep WorkerSweep
	var candidates []hosts.Host
	for _, h := range file.Hosts {
		if h.Container != nil && match(h) {
			candidates = append(candidates, h)
		}
	}
	if len(candidates) == 0 {
		return sweep, nil
	}
	_, joined, meshErr := mesh.LoadConfig(deps.StateDir)
	for _, h := range candidates {
		retired, warning, err := retireWorker(ctx, deps, h, joined, meshErr, false)
		if err != nil {
			sweep.keep(h.Name, err)
		} else {
			sweep.Removed = append(sweep.Removed, retired)
			if warning != "" {
				sweep.Warnings = append(sweep.Warnings, warning)
			}
		}
	}
	return sweep, nil
}

// retireWorker removes a worker. With force it goes on past work that is not pushed and returns a warning naming it.
// For VM workers without force, unpushed /work is archived to <state>/kept-work/ so the VM, disks, and tailnet entry are still released.
func retireWorker(ctx context.Context, deps base.Deps, h hosts.Host, joined bool, meshErr error, force bool) (RetiredWorker, string, error) {
	rt, err := hostenv.HostRuntime(deps, h)
	if err != nil {
		return RetiredWorker{}, "", err
	}
	if h, err = withoutMountedDir(deps, h); err != nil {
		return RetiredWorker{}, "", err
	}
	var warning, savedWork string
	if !force && rt.Capabilities().Isolation == container.IsolationVM {
		var reason string
		savedWork, reason, err = projecthost.CheckOrArchiveWork(ctx, rt, h, filepath.Join(deps.StateDir, "kept-work"))
		if err != nil {
			return RetiredWorker{}, "", err
		}
		if savedWork != "" {
			warning = "saved unpushed work of worker " + h.Name + " (" + reason + ") to " + savedWork
		}
	} else if err := projecthost.WorkSafe(ctx, rt, h); err != nil {
		if !force {
			return RetiredWorker{}, "", err
		}
		var unsafe *projecthost.UnsafeError
		if errors.As(err, &unsafe) {
			if unsafe.Running {
				return RetiredWorker{}, "", err
			}
			warning = "destroyed worker " + h.Name + " with unpushed work: " + unsafe.Reason
		}
	}
	retired, err := removeRetired(ctx, deps, h, joined, meshErr, savedWork)
	return retired, warning, err
}

// withoutMountedDir is h with no host folder to compare its commits with when another worker mounts that folder.
func withoutMountedDir(deps base.Deps, h hosts.Host) (hosts.Host, error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return h, err
	}
	if _, ok := projecthost.MountedBy(file, h.Container.Dir, h.Name); ok {
		c := *h.Container
		c.Dir = ""
		h.Container = &c
	}
	return h, nil
}

// removeRetired ends a retired worker once its work check has passed: it fails on a mesh error, deletes
// the tailnet device, and destroys the container and its volumes.
func removeRetired(ctx context.Context, deps base.Deps, h hosts.Host, joined bool, meshErr error, savedWork string) (RetiredWorker, error) {
	if meshErr != nil {
		return RetiredWorker{}, meshErr
	}
	retired := RetiredWorker{Host: h.Name, SavedWork: savedWork}
	c := *h.Container
	if joined && c.DeviceID != "" {
		if err := vault.HostDeleteDevice(ctx, deps, h.Name, c.DeviceID); err != nil {
			return RetiredWorker{}, err
		}
		retired.Devices = []string{c.DeviceID}
	}
	c.DeviceID = ""
	h.Container = &c
	if _, err := hostRemove(deps, ctx, h, true, "rm"); err != nil {
		return RetiredWorker{}, err
	}
	return retired, nil
}
