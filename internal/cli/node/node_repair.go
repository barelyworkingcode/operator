package node

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/chief"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/sessions"

	"context"
	"fmt"
	"runtime"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/chiefdir"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/repair"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/workers"
)

const repairKillWaitEnv = "OP_REPAIR_KILL_WAIT"

func nodeRepairVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "repair",
		Summary: "repair a hung or half-upgraded node of this machine, then print what it fixed and what is left",
		Usage:   "op node repair [--live] [--json]",
		Flags: []base.Flag{
			{Name: "--live", Summary: "repair the live node, the one whose state folder is your own ~/.op; run it only after the owner agrees"},
		},
		Handler: nodeRepair(deps),
	}
}

func nodeRepair(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		killWait, err := repairGuards(deps, c)
		if err != nil {
			return base.Result{}, err
		}
		if _, live := c.Flags["--live"]; live {
			if err := link.AllowSensitive(deps, c, "op node repair --live"); err != nil {
				return base.Result{}, err
			}
		}
		self, err := hostenv.RunningOp(deps)
		if err != nil {
			return base.Result{}, err
		}
		ctx := context.Background()
		rep := repair.Run(ctx, repair.Options{StateDir: deps.StateDir, Self: self, KillWait: killWait, Logger: deps.Logger})
		repairSessions(ctx, deps, c, rep)
		repairChief(deps, c, rep)
		repairVMEngine(ctx, deps, rep)
		rep.Exit = rep.ExitCode()
		if path, werr := rep.Write(deps.StateDir); werr != nil {
			rep.Add(&rep.CouldNotFix, "report", fmt.Sprintf("write the report file: %v", werr), "")
			rep.Exit = rep.ExitCode()
		} else if rep.Report == "" {
			rep.Report = path
		}
		logRepair(deps, c, rep)
		text := rep.Markdown()
		return base.Result{Text: text, Data: rep, Exit: rep.Exit}, nil
	}
}

// repairGuards runs before any signal: the OS, a session caller, the live node and the kill wait.
func repairGuards(deps base.Deps, c base.Call) (time.Duration, error) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return 0, base.Usage("run it on macOS or Linux", "op node repair runs on macOS and Linux")
	}
	if s, _ := link.DepsEnv(deps, session.SessionEnv); s != "" {
		return 0, base.Usage("run it from a shell, not from a session", "op node repair cannot run inside a session: a session dies with the node, and the repair would stop half done")
	}
	if _, live := c.Flags["--live"]; !live && node.IsLiveStateDir(deps.StateDir) {
		return 0, base.Usage("run: op node repair --live, after the owner agrees", "this is the live node (state folder %s)", deps.StateDir)
	}
	var killWait time.Duration
	if v, ok := link.DepsEnv(deps, repairKillWaitEnv); ok && v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Millisecond {
			return 0, base.Usage("set "+repairKillWaitEnv+" to a duration of 1ms or more, such as 10s", "%s=%q is not a duration of at least 1ms", repairKillWaitEnv, v)
		}
		killWait = d
	}
	return killWait, nil
}

// repairSessions lists the sessions that were up before the repair and are ended now.
func repairSessions(ctx context.Context, deps base.Deps, c base.Call, rep *repair.Report) {
	if !rep.After.NodeUp || len(rep.State.WereUp) == 0 {
		return
	}
	rows, err := sessions.PsRows(ctx, deps, hosts.Local, c.Trace)
	if err != nil {
		rep.Add(&rep.CouldNotFix, "session", fmt.Sprintf("list the sessions of the new node: %v", err), "op ps")
		return
	}
	for _, r := range rows {
		if slices.Contains(rep.State.WereUp, r.Name) && r.State.Ended() {
			rep.Add(&rep.StillDown, "session", fmt.Sprintf("local/%s did not come back", r.Name), "op resume local/"+r.Name)
		}
	}
}

// repairChief restarts the chief only with a credential this shell already holds. It never prompts.
func repairChief(deps base.Deps, c base.Call, rep *repair.Report) {
	if !rep.After.NodeUp {
		return
	}
	const cmd = "op start chief"
	if _, ok, err := chiefdir.Recorded(deps.StateDir); err != nil {
		rep.Add(&rep.StillDown, "start_chief", fmt.Sprintf("read the chief folder record: %v", err), cmd)
		return
	} else if !ok {
		return
	}
	rows, err := sessions.PsRows(context.Background(), deps, hosts.Local, c.Trace)
	if err != nil {
		rep.Add(&rep.StillDown, "start_chief", fmt.Sprintf("list the sessions to find the chief: %v", err), cmd)
		return
	}
	found, ended := false, false
	for _, r := range rows {
		if r.Name == session.ChiefAlias && r.Role == session.SessionRoleChief {
			found, ended = true, r.State.Ended()
		}
	}
	wasUp := slices.Contains(rep.State.WereUp, session.ChiefAlias)
	if !ended && !(wasUp && !found) {
		return
	}
	cred := link.AmbientProof(deps)(hosts.KindLocal)
	if cred == "" {
		rep.Add(&rep.StillDown, "start_chief", "no credential in this shell; the chief did not restart", cmd)
		return
	}
	if _, err := chief.Start(deps)(base.Call{Trace: c.Trace}); err != nil {
		rep.Add(&rep.StillDown, "start_chief", fmt.Sprintf("the chief did not restart: %v", err), cmd)
		return
	}
	rep.Add(&rep.Fixed, "start_chief", "the chief started again", "")
}

func logRepair(deps base.Deps, c base.Call, rep *repair.Report) {
	level, status := "info", "ok"
	if rep.Exit != 0 {
		level, status = "error", "failed"
	}
	_ = deps.Logger.Log(telemetry.Entry{
		Time: time.Now(), Level: level, Op: "node.repair", Status: status, Trace: c.Trace,
		Msg: fmt.Sprintf("node.repair report=%s fixed=%d could_not_fix=%d still_down=%d exit=%d",
			rep.Report, len(rep.Fixed), len(rep.CouldNotFix), len(rep.StillDown), rep.Exit),
	})
}

// repairVMEngine reports an engine for VM workers that is not ready. The repair fixes nothing on the host:
// the missing piece is root's, so the item carries the engine's own problem text and no run hint.
func repairVMEngine(ctx context.Context, deps base.Deps, rep *repair.Report) {
	mode, err := workers.Read(deps.StateDir)
	if err != nil {
		rep.Add(&rep.StillDown, "vm_engine", fmt.Sprintf("read the worker mode: %v", err), "")
		return
	}
	if st := vmEngineStatus(ctx, deps, mode); st != nil && !st.Ready {
		rep.Add(&rep.StillDown, "vm_engine", st.Problem, "")
	}
}
