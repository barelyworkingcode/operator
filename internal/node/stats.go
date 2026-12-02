package node

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/workers"
)

type ConnInfo struct {
	Carrier  string    `json:"carrier"`
	Device   string    `json:"device,omitempty"`
	Session  string    `json:"session"`
	Since    time.Time `json:"since"`
	BytesIn  int64     `json:"bytes_in"`
	BytesOut int64     `json:"bytes_out"`
}

type StatsParams struct {
	Dir     string `json:"dir,omitempty"`
	Project string `json:"project,omitempty"`
}

// MemStats is the node process's Go memory, as runtime.ReadMemStats reports it.
type MemStats struct {
	HeapBytes       uint64 `json:"heap_bytes"`
	SysBytes        uint64 `json:"sys_bytes"`
	AllocBytesTotal uint64 `json:"alloc_bytes_total"`
}

type StatsResult struct {
	Name           string          `json:"name"`
	StartedAt      time.Time       `json:"started_at"`
	BytesIn        int64           `json:"bytes_in"`
	BytesOut       int64           `json:"bytes_out"`
	Connections    []ConnInfo      `json:"connections"`
	WorkersProject string          `json:"workers_project,omitempty"`
	Workers        string          `json:"workers"`
	Slots          *protocol.Slots `json:"slots,omitempty"`
	// Chief is the pull from the chief node; only a pinned node has it.
	Chief *chiefpin.Status `json:"chief,omitempty"`
	// Upgrade is the build a pinned node holds until no session is busy.
	Upgrade *UpgradeStatus `json:"upgrade,omitempty"`
	Mem     MemStats       `json:"mem"`
}

func statsHandler(srv *serve.Server, started time.Time, stateDir string, self *SelfUpgrade, slots SlotSource, logger telemetry.Logger) serve.Handler {
	return func(ctx context.Context, req serve.Request) (any, error) {
		var p StatsParams
		if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: "node.stats expects optional dir and project strings"}
		}
		open, in, out := srv.Stats()
		res := StatsResult{Name: srv.NodeName(), StartedAt: started, BytesIn: in, BytesOut: out}
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		res.Mem = MemStats{HeapBytes: ms.HeapAlloc, SysBytes: ms.Sys, AllocBytesTotal: ms.TotalAlloc}
		home, _ := os.UserHomeDir()
		mode, decidingProject, err := workers.ResolveProject(stateDir, home, p.Dir, p.Project)
		if err != nil {
			mode = "invalid"
		} else {
			res.WorkersProject = decidingProject
		}
		res.Workers = string(mode)
		if slots != nil {
			s, ok, err := slots(ctx)
			if err != nil {
				var countErr *protocol.Error
				if !errors.As(err, &countErr) {
					return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error(), Hint: LimitsHint}
				}
				if logger != nil {
					_ = logger.Log(telemetry.Entry{Time: time.Now(), Level: "error", Op: "node.stats", Status: "error",
						Trace: req.Trace, Msg: "cannot count worker slots", Error: countErr.Message})
				}
			} else if ok {
				res.Slots = &s
			}
		}
		if _, ok, _ := chiefpin.Pinned(stateDir); ok {
			st := chiefpin.CurrentStatus()
			res.Chief = &st
		} else if _, looking := chiefpin.Looking(stateDir); looking {
			st := chiefpin.CurrentStatus()
			st.State = "waiting"
			res.Chief = &st
		}
		res.Upgrade = self.Status()
		open = slices.DeleteFunc(open, func(c serve.ConnStat) bool { return c.Caller.Carrier == watchdogCarrier })
		res.Connections = make([]ConnInfo, len(open))
		for i, c := range open {
			res.Connections[i] = ConnInfo{
				Carrier: c.Caller.Carrier, Session: c.Caller.Session, Since: c.Since, BytesIn: c.BytesIn, BytesOut: c.BytesOut,
			}
			if c.Caller.Carrier == protocol.CarrierTailnet {
				res.Connections[i].Device = c.Caller.Device
			}
		}
		return res, nil
	}
}
