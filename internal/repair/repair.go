// Package repair brings back a node that hangs, wedges or stopped half way through an upgrade.
// It works from the pid file, the lock file and signals. It never dials the node socket, and it
// never deletes: files move aside by rename.
package repair

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/telemetry"
)

const (
	defaultKillWait = 10 * time.Second
	quitWait        = 2 * time.Second
	killedWait      = 5 * time.Second
	startWait       = 2 * time.Minute
	stampLayout     = "20060102T150405Z"
)

type Options struct {
	StateDir        string        // required: the node's state folder, ~/.op or a scratch one
	Self            string        // the op that runs the repair; used when node.json holds no exe
	Home            string        // "" = os.UserHomeDir()
	ClaudeConfigDir string        // "" = <Home>/.claude
	KillWait        time.Duration // wait after SIGTERM before SIGKILL; 0 = 10s
	Logger          telemetry.Logger
}

type Item struct {
	Step    string `json:"step"`
	Text    string `json:"text"`
	Command string `json:"command,omitempty"`
}

type Build struct {
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Source  string `json:"source,omitempty"`
	Error   string `json:"error,omitempty"`
}

type PIDFile struct {
	Present bool `json:"present"`
	PID     int  `json:"pid,omitempty"`
	Alive   bool `json:"alive"`
	IsNode  bool `json:"is_node"`
	Stale   bool `json:"stale"`
}

type Rollback struct {
	NewPresent       bool   `json:"new_present"`
	InstalledPresent bool   `json:"installed_present"`
	UpgradeRecord    string `json:"upgrade_record"`
}

type Stub struct {
	Session      string `json:"session"`
	Conversation string `json:"conversation"`
	File         string `json:"file"`
}

type State struct {
	PIDFile    PIDFile  `json:"pid_file"`
	NodePIDs   []int    `json:"node_pids"`
	Installed  Build    `json:"installed"`
	Running    Build    `json:"running"`
	BuildMatch *bool    `json:"build_match"`
	Rollback   Rollback `json:"rollback"`
	Stubs      []Stub   `json:"stubs"`
	WereUp     []string `json:"sessions_were_up"`
}

type After struct {
	NodeUp     bool  `json:"node_up"`
	PID        int   `json:"pid,omitempty"`
	Running    Build `json:"running"`
	BuildMatch *bool `json:"build_match"`
}

type Report struct {
	Host        string `json:"host"`
	At          string `json:"at"`
	StateDir    string `json:"state_dir"`
	Report      string `json:"report"`
	State       State  `json:"state"`
	After       After  `json:"after"`
	Fixed       []Item `json:"fixed"`
	CouldNotFix []Item `json:"could_not_fix"`
	StillDown   []Item `json:"still_down"`
	Exit        int    `json:"exit"`
}

// stopResult is what stopNode reports for one pid.
type stopResult struct {
	Ended    bool
	By       string        // the signal after which the pid ended; "" when it was gone before any
	TermWait time.Duration // how long SIGTERM was ignored, set when SIGKILL ended it
	Err      error
}

// Run detects the state, stops the node, repairs files and starts the node again. It starts no
// session and no chief; the caller adds those. A step that fails is an item in CouldNotFix.
func Run(ctx context.Context, o Options) *Report {
	now := time.Now().UTC()
	r := &Report{
		Host:        "local",
		At:          now.Format(time.RFC3339),
		StateDir:    o.StateDir,
		Fixed:       []Item{},
		CouldNotFix: []Item{},
		StillDown:   []Item{},
	}
	r.State.NodePIDs = []int{}
	r.State.Stubs = []Stub{}
	r.State.WereUp = []string{}
	if msg := platformUnsupported(); msg != "" {
		r.Add(&r.CouldNotFix, "unsupported", msg, "")
		r.Exit = r.ExitCode()
		return r
	}
	if o.KillWait <= 0 {
		o.KillWait = defaultKillWait
	}
	run := &runner{o: o, r: r, stamp: now.Format(stampLayout)}
	run.execute(ctx)
	r.Exit = r.ExitCode()
	return r
}

type runner struct {
	o     Options
	r     *Report
	stamp string
	self  string // the installed build N
}

func (u *runner) execute(ctx context.Context) {
	u.detect(ctx)
	u.logf("repair.detect", "ok", "")
	if !u.stopNodes(ctx) {
		return
	}
	u.staleRecord()
	u.finishBinaries(ctx)
	u.asideStubs()
	u.start(ctx)
}

func (u *runner) nodeDir() string    { return filepath.Join(u.o.StateDir, "node") }
func (u *runner) errLogPath() string { return filepath.Join(u.nodeDir(), "err.log") }

func (u *runner) logf(op, status, errText string) {
	if u.o.Logger == nil {
		return
	}
	level := "info"
	if errText != "" {
		level = "error"
	}
	_ = u.o.Logger.Log(telemetry.Entry{Time: time.Now(), Level: level, Msg: op, Op: op, Status: status, Error: errText})
}

// stopNodes signals each verified node pid. It reports false when one survived SIGKILL: the
// repair stops there, with no start.
func (u *runner) stopNodes(ctx context.Context) bool {
	ok := true
	for _, pid := range u.r.State.NodePIDs {
		before := fileSize(u.errLogPath())
		res := stopNode(ctx, pid, u.o.KillWait)
		grew := fileSize(u.errLogPath()) - before
		if !res.Ended {
			text := fmt.Sprintf("pid %d is still alive after SIGKILL and %s", pid, killedWait)
			if res.Err != nil {
				text = fmt.Sprintf("pid %d did not end: %v", pid, res.Err)
			}
			u.r.Add(&u.r.CouldNotFix, "stop_node", text, "")
			u.logf("repair.stop", "error", text)
			ok = false
			continue
		}
		u.r.Add(&u.r.Fixed, "stop_node", describeStop(pid, res, u.errLogPath(), grew), "")
		u.logf("repair.stop", "ok", "")
	}
	return ok
}

func describeStop(pid int, res stopResult, errLog string, grew int64) string {
	how := "ended by " + res.By
	switch {
	case res.By == "":
		how = "was already gone"
	case res.By == "SIGKILL":
		how = fmt.Sprintf("ended by SIGKILL after SIGTERM was ignored for %s", res.TermWait.Round(time.Millisecond))
	case res.By == "SIGTERM":
		how = "ended by SIGTERM after SIGQUIT did not end it"
	}
	stacks := "no stacks written"
	if grew > 0 {
		stacks = fmt.Sprintf("stacks in %s (+%d bytes)", errLog, grew)
	}
	return fmt.Sprintf("pid %d %s; %s", pid, how, stacks)
}

// staleRecord moves a node.json left after the stop, or found stale, out of the way.
func (u *runner) staleRecord() {
	path := filepath.Join(u.nodeDir(), "node.json")
	if _, err := os.Lstat(path); err != nil {
		return
	}
	to, err := moveAside(path, "stale", u.stamp)
	if err != nil {
		u.r.Add(&u.r.CouldNotFix, "stale_pid", fmt.Sprintf("could not move %s aside: %v", path, err), "")
		return
	}
	u.r.Add(&u.r.Fixed, "stale_pid", fmt.Sprintf("moved the node record of a dead or stopped pid to %s", to), "")
}

// start runs the installed build.
func (u *runner) start(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, startWait)
	defer cancel()
	info, _, err := node.Ensure(ctx, u.o.StateDir, u.self)
	if err != nil {
		text := fmt.Sprintf("node did not start: %s; log: %s", oneLine(startText(err)), u.errLogPath())
		u.r.Add(&u.r.CouldNotFix, "start_node", text, "")
		u.logf("repair.start", "error", err.Error())
		return
	}
	u.r.After.NodeUp = true
	u.r.After.PID = info.PID
	u.r.After.Running = Build{Path: info.Exe, Version: info.OpVersion, Commit: info.Commit, Source: "node.json"}
	cur := u.checkBuild(ctx, u.self)
	u.r.After.BuildMatch = buildMatch(cur, u.r.After.Running)
	u.r.Add(&u.r.Fixed, "start_node", fmt.Sprintf("node started on %s %s, pid %d", info.OpVersion, info.Commit, info.PID), "")
	if m := u.r.After.BuildMatch; m != nil && !*m {
		u.r.Add(&u.r.CouldNotFix, "build_mismatch",
			fmt.Sprintf("node runs %s %s but the installed build is %s %s", info.OpVersion, info.Commit, cur.Version, cur.Commit), "")
	}
	u.logf("repair.start", "ok", "")
}

func startText(err error) string {
	if se, ok := err.(*node.StartError); ok && se.Hint != "" {
		return se.Message + " (" + se.Hint + ")"
	}
	return err.Error()
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func fileSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.Size()
}

// moveAside renames path to <path>.<kind>-<stamp>, adding -2, -3 when that name is taken. A
// rename over an existing name would delete it, so it never uses a name that exists.
func moveAside(path, kind, stamp string) (string, error) {
	base := path + "." + kind + "-" + stamp
	to := base
	for n := 2; ; n++ {
		if _, err := os.Lstat(to); os.IsNotExist(err) {
			break
		}
		if n > 100 {
			return "", fmt.Errorf("no free name near %s", base)
		}
		to = fmt.Sprintf("%s-%d", base, n)
	}
	if err := os.Rename(path, to); err != nil {
		return "", err
	}
	return to, nil
}
