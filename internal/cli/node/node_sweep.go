package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/host"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/schedule"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/sweep"
	"barelyworkingcode/operator/internal/telemetry"
)

const (
	sweepFile = "sweep.json"
	// sweepEvery is how often the node sweeps itself; the first run follows the ready line.
	sweepEvery = 24 * time.Hour
	// sweepLimit is how long an exited container or an unused volume is left before an automatic run removes it.
	sweepLimit = 24 * time.Hour
	// codeRuntimeUnavailable is the wire code of a container runtime that does not answer.
	codeRuntimeUnavailable = "runtime_unavailable"
)

// sweepParams are the params of node.sweep.
type sweepParams struct {
	DryRun    bool   `json:"dry_run"`
	OlderThan string `json:"older_than,omitempty"`
}

// sweepStamp is <state>/sweep.json: the last run that reached the engine.
type sweepStamp struct {
	LastRun time.Time `json:"last_run"`
	DryRun  bool      `json:"dry_run"`
	Removed int       `json:"removed"`
	Kept    int       `json:"kept"`
}

// sweepService is the node's sweep: the job "sweep" (dry until a first run has been written) and node.sweep.
type sweepService struct {
	deps   base.Deps
	logger telemetry.Logger
}

func newSweepService(deps base.Deps, logger telemetry.Logger) *sweepService {
	return &sweepService{deps: deps, logger: logger}
}

func (s *sweepService) Register(srv *serve.Server) {
	srv.Handle("node.sweep", s.handle)
}

func (s *sweepService) Close(context.Context) error { return nil }

// Job is the automatic sweep: dry until a run has reached the engine and written sweep.json, so a failed first run stays dry.
func (s *sweepService) Job() schedule.Job {
	return schedule.Job{Name: "sweep", Every: sweepEvery, Run: func(ctx context.Context) error {
		if _, err := hostenv.ReapProjects(ctx, s.deps); err != nil && !errors.Is(err, container.ErrUnavailable) {
			s.warn(err)
		}
		_, statErr := os.Stat(filepath.Join(s.deps.StateDir, sweepFile))
		limit := sweepLimit
		if d, err := time.ParseDuration(os.Getenv("OP_SWEEP_OLDER_THAN")); err == nil && d >= 0 {
			limit = d
		}
		_, err := s.sweep(ctx, statErr != nil, limit)
		return err
	}}
}

func (s *sweepService) warn(err error) {
	_ = s.logger.Log(telemetry.Entry{Time: time.Now(), Level: "warn", Msg: "sweep: " + err.Error(), Op: "sweep",
		Status: "error", Error: err.Error(), Trace: telemetry.NewTrace()})
}

func (s *sweepService) handle(ctx context.Context, req serve.Request) (any, error) {
	p := sweepParams{OlderThan: sweepLimit.String()}
	if len(req.Params) > 0 && string(req.Params) != "null" {
		dec := json.NewDecoder(strings.NewReader(string(req.Params)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `node.sweep params are {"dry_run": false, "older_than": "24h"}`, Hint: "run: op node sweep --help"}
		}
	}
	older, err := parseOlderThan(p.OlderThan)
	if err != nil {
		return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: err.Error(), Hint: "run: op node sweep --older-than 24h"}
	}
	res, err := s.sweep(ctx, p.DryRun, older)
	if err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) {
			return nil, err
		}
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: "check the container runtime, then run: op node sweep --dry-run"}
	}
	return res, nil
}

func parseOlderThan(text string) (time.Duration, error) {
	if text == "" {
		return sweepLimit, nil
	}
	d, err := time.ParseDuration(text)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("--older-than %q is not a duration of zero or more, such as 24h", text)
	}
	return d, nil
}

// sweep runs one sweep of every engine on this node that can list what it holds, and records it in sweep.json and the log.
// An engine that cannot list, or does not answer, is named in Skipped; when no engine answers, the first that did not is the error.
func (s *sweepService) sweep(ctx context.Context, dry bool, older time.Duration) (sweep.Result, error) {
	id, err := authz.NodeID(s.deps.StateDir)
	if err != nil {
		return sweep.Result{}, err
	}
	var res sweep.Result
	var swept []string
	var down error
	err = hostenv.ForEachInventory(s.deps, func(name string, rt container.Runtime, inv container.Inventory) error {
		if inv == nil {
			res.Skipped = append(res.Skipped, name)
			return nil
		}
		one, err := sweep.Run(ctx, rt, inv, sweep.Options{StateDir: s.deps.StateDir, NodeID: id, OlderThan: older, DryRun: dry})
		if errors.Is(err, container.ErrUnavailable) {
			if down == nil {
				down = &protocol.Error{Code: codeRuntimeUnavailable, Message: err.Error(), Hint: rt.Advice(container.AdviceStart, "")}
			}
			res.Skipped = append(res.Skipped, name)
			return nil
		}
		if err != nil {
			return err
		}
		if len(swept) == 0 {
			one.Skipped = res.Skipped
			res = one
		} else {
			res.Containers = append(res.Containers, one.Containers...)
			res.Volumes = append(res.Volumes, one.Volumes...)
			res.Images = append(res.Images, one.Images...)
			res.Kept = append(res.Kept, one.Kept...)
		}
		swept = append(swept, name)
		return nil
	})
	if err != nil {
		return sweep.Result{}, err
	}
	if len(swept) == 0 {
		if down != nil {
			return sweep.Result{}, down
		}
		return sweep.Result{}, fmt.Errorf("no container engine on this node can list what it holds")
	}
	res.Runtime = strings.Join(swept, ",")
	if !dry {
		s.retireWorkers(ctx, &res)
	}
	stamp := sweepStamp{LastRun: time.Now().UTC(), DryRun: dry, Removed: res.Removed(), Kept: len(res.Kept)}
	if err := atomicfile.WriteJSON(filepath.Join(s.deps.StateDir, sweepFile), stamp, 0o600); err != nil {
		s.warn(err)
	}
	s.logItems(res)
	return res, nil
}

// retireWorkers retires idle stopped worker rows among the kept host_row containers, moves each
// removed worker from Kept to Containers, and drops its destroyed volumes from Kept. Errors and
// kept-worker reasons are logged as warnings.
func (s *sweepService) retireWorkers(ctx context.Context, res *sweep.Result) {
	candidates := map[string]bool{}
	for _, it := range res.Kept {
		if it.Kind == "container" && it.Reason == sweep.HostRow {
			candidates[it.Name] = true
		}
	}
	if len(candidates) == 0 {
		return
	}
	volsByHost := map[string][]string{}
	if file, err := hosts.Load(s.deps.StateDir); err == nil {
		for _, h := range file.Hosts {
			if h.Container != nil && candidates[h.Name] {
				volsByHost[h.Name] = []string{h.Container.Volume, h.Container.NodeVolume}
			}
		}
	}
	ws, err := host.RetireIdleWorkers(ctx, s.deps, candidates)
	if err != nil {
		s.warn(err)
		return
	}
	for _, w := range ws.Warnings {
		s.warn(errors.New(w))
	}
	for _, k := range ws.Kept {
		s.warn(fmt.Errorf("worker %s: %s", k.Host, k.Reason))
	}
	if len(ws.Removed) == 0 {
		return
	}
	removed := map[string]bool{}
	removedVols := map[string]bool{}
	for _, r := range ws.Removed {
		removed[r.Host] = true
		for _, v := range volsByHost[r.Host] {
			if v != "" {
				removedVols[v] = true
			}
		}
	}
	kept := res.Kept[:0]
	for _, it := range res.Kept {
		if it.Kind == "container" && it.Reason == sweep.HostRow && removed[it.Name] {
			it.Reason = ""
			res.Containers = append(res.Containers, it)
			continue
		}
		if it.Kind == "volume" && it.Reason == sweep.HostRow && removedVols[it.Name] {
			continue
		}
		kept = append(kept, it)
	}
	res.Kept = kept
}

// logItems writes one info line per removed or would-remove item: its kind and name, never a label value.
func (s *sweepService) logItems(res sweep.Result) {
	verb := "removed"
	if res.DryRun {
		verb = "would remove"
	}
	for _, list := range [][]sweep.Item{res.Containers, res.Volumes, res.Images} {
		for _, it := range list {
			_ = s.logger.Log(telemetry.Entry{Time: time.Now(), Level: "info", Msg: fmt.Sprintf("sweep %s %s %s", verb, it.Kind, it.Name),
				Op: "sweep", Status: "ok", Trace: telemetry.NewTrace()})
		}
	}
}

func nodeSweepVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name: "sweep", Summary: "remove a node's unused op containers, volumes and images",
		Usage: "op node sweep [--dry-run] [--older-than <duration>] [--host <node>] [--json]",
		Flags: []base.Flag{
			{Name: "--dry-run", Summary: "list what would be removed and remove nothing"},
			{Name: "--older-than", Value: "<duration>", Summary: "how long an exited container or an unused volume is left (default 24h)"},
			{Name: "--host", Value: "node", Summary: "target a peer node on the tailnet"},
		},
		Handler: func(c base.Call) (base.Result, error) {
			p := sweepParams{}
			if _, ok := c.Flags["--dry-run"]; ok {
				p.DryRun = true
			}
			if v, ok := c.Flags["--older-than"]; ok {
				if _, err := parseOlderThan(v); err != nil {
					return base.Result{}, base.Usage("use a duration such as 24h or 30m", "%v", err)
				}
				p.OlderThan = v
			}
			target := c.Flags["--host"]
			if target == "" {
				target = hosts.Local
			}
			var conn *client.Conn
			var err error
			if target == hosts.Local {
				conn, err = link.ConnectLocal(context.Background(), deps, c.Trace)
			} else {
				conn, err = link.ConnectPeerNamed(context.Background(), deps, target, c.Trace)
			}
			if err != nil {
				return base.Result{}, err
			}
			defer conn.Close()
			var res sweep.Result
			if err := conn.Call(context.Background(), "node.sweep", p, &res); err != nil {
				var perr *protocol.Error
				if errors.As(err, &perr) && perr.Code == codeRuntimeUnavailable {
					return base.Result{}, &base.Error{Message: perr.Message, Hint: perr.Hint, Code: base.CodeRuntimeUnavailable}
				}
				return base.Result{}, link.NodeCallError(target, fmt.Errorf("node.sweep: %w", err))
			}
			return base.Result{Text: sweepText(res), Data: res}, nil
		},
	}
}

func sweepText(res sweep.Result) string {
	var b strings.Builder
	verb := "removed"
	if res.DryRun {
		verb = "would remove"
	}
	for _, list := range [][]sweep.Item{res.Containers, res.Volumes, res.Images} {
		for _, it := range list {
			fmt.Fprintf(&b, "%s %s %s\n", verb, it.Kind, it.Name)
		}
	}
	for _, it := range res.Kept {
		fmt.Fprintf(&b, "kept %s %s: %s\n", it.Kind, it.Name, it.Reason)
	}
	for _, name := range res.Skipped {
		fmt.Fprintf(&b, "not swept: %s\n", name)
	}
	fmt.Fprintf(&b, "swept %d containers, %d volumes, %d images\n", len(res.Containers), len(res.Volumes), len(res.Images))
	return b.String()
}
