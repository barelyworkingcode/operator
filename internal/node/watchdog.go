package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/schedule"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// watchdogCarrier marks the watchdog's own connection, which node.stats leaves out.
const watchdogCarrier = "watchdog"

const (
	probeEvery = 10 * time.Second
	// stallAfter is how long a self-probe goes unanswered before the node dumps its goroutines.
	stallAfter = 30 * time.Second
)

// startWatchdog opens a connection to the node's own request loop and adds the job "watchdog", which sends a ping every probeEvery. When none is
// answered for stallAfter it writes every goroutine's stack to <state>/log/stall-<time>.txt and
// logs the path. It does not exit: a service manager restarts only a node that exits non-zero, and a hand node is not restarted, so an exit would
// leave the owner with no node and no chief to start one.
func startWatchdog(ctx context.Context, srv *serve.Server, stateDir string, logger telemetry.Logger, jobs Jobs) {
	srvEnd, cliEnd := net.Pipe()
	go func() {
		_ = srv.ServeCaller(ctx, srvEnd, srvEnd, protocol.Caller{Carrier: watchdogCarrier, Role: protocol.RoleChief, Internal: true})
	}()
	defer cliEnd.Close()

	out := protocol.NewWriter(cliEnd)
	frames := make(chan protocol.Frame, 8)
	go func() {
		in := protocol.NewReader(cliEnd)
		for {
			f, err := in.Next()
			if err != nil {
				if _, bad := err.(*protocol.FrameError); bad {
					continue
				}
				close(frames)
				return
			}
			frames <- f
		}
	}()

	ours, err := protocol.Current()
	if err != nil {
		return
	}
	n := 0
	// ask sends one request and reports whether its answer came within stallAfter.
	ask := func(ctx context.Context, method string, params any) bool {
		n++
		id := "w" + strconv.Itoa(n)
		req := protocol.Frame{ID: id, Type: protocol.TypeRequest, Method: method, Trace: telemetry.NewTrace()}
		if params != nil {
			req.Params, _ = json.Marshal(params)
		}
		timer := time.NewTimer(stallAfter)
		defer timer.Stop()
		wrote := make(chan error, 1)
		go func() { wrote <- out.Write(req) }()
		dumped := false
		for {
			select {
			case f, ok := <-frames:
				if !ok {
					return false
				}
				if f.ID == id && (f.Type == protocol.TypeResponse || f.Type == protocol.TypeError) {
					if dumped {
						_ = logger.Log(telemetry.Entry{Time: time.Now(), Level: "warn", Msg: "the node answers again after a stall",
							Op: "node.stall", Status: "ok", Trace: req.Trace})
					}
					return true
				}
			case err := <-wrote:
				if err != nil {
					return false
				}
				wrote = nil
			case <-timer.C:
				if !dumped {
					dumpStall(stateDir, logger, req.Trace, method, stallAfter)
					dumped = true
				}
				timer.Reset(time.Hour)
			case <-ctx.Done():
				return true
			}
		}
	}

	if !ask(ctx, "hello", protocol.Hello{Version: ours, OpVersion: "watchdog"}) {
		_ = logger.Log(telemetry.Entry{Time: time.Now(), Level: "warn", Msg: "the node watchdog did not start: its connection ended",
			Op: "node.stall", Status: "error", Trace: telemetry.NewTrace()})
		return
	}
	err = jobs.Add(schedule.Job{Name: "watchdog", Every: probeEvery, Run: func(jctx context.Context) error {
		if !ask(jctx, "ping", nil) {
			return errors.New("the node watchdog's connection ended")
		}
		now := time.Now()
		_ = os.Chtimes(filepath.Join(dirPath(stateDir), infoFile), now, now)
		return nil
	}})
	if err != nil {
		_ = logger.Log(telemetry.Entry{Time: time.Now(), Level: "error", Msg: "the node watchdog did not start: " + err.Error(),
			Op: "node.stall", Status: "error", Trace: telemetry.NewTrace()})
		return
	}
	<-ctx.Done()
}

func dumpStall(stateDir string, logger telemetry.Logger, trace, method string, stallAfter time.Duration) {
	var buf bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&buf, 2)
	path := filepath.Join(stateDir, "log", "stall-"+time.Now().UTC().Format("20060102T150405Z")+".txt")
	e := telemetry.Entry{Time: time.Now(), Level: "error", Op: "node.stall", Status: "error", Trace: trace}
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err == nil {
		err = os.WriteFile(path, buf.Bytes(), 0o600)
	}
	if err != nil {
		e.Msg = fmt.Sprintf("the node did not answer its own %s for %s; goroutine stacks could not be written: %v", method, stallAfter, err)
		e.Error = err.Error()
	} else {
		e.Msg = fmt.Sprintf("the node did not answer its own %s for %s; goroutine stacks are in %s", method, stallAfter, path)
	}
	_ = logger.Log(e)
}

// Jobs is where the watchdog adds its job; the node's scheduler satisfies it.
type Jobs interface{ Add(schedule.Job) error }
