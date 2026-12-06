package repair

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/proc"
	"barelyworkingcode/operator/internal/protocol"
)

const (
	nodeCommandMark = "node up --foreground"
	versionWait     = 20 * time.Second
)

// detect fills r.State. It reads files and runs `version --json`; it changes nothing.
func (u *runner) detect(ctx context.Context) {
	st := &u.r.State
	var info node.Info
	infoErr := errors.New("absent")
	if _, err := os.Stat(filepath.Join(u.nodeDir(), "node.json")); err == nil {
		st.PIDFile.Present = true
		info, infoErr = node.ReadInfo(u.o.StateDir)
	}
	if st.PIDFile.Present {
		st.PIDFile.PID = info.PID
		if infoErr == nil && info.PID > 1 {
			st.PIDFile.Alive = !proc.Gone(info.PID)
			if st.PIDFile.Alive {
				id, err := proc.Read(info.PID)
				st.PIDFile.IsNode = err == nil && isNodeCommand(id.Cmdline)
			}
		}
		st.PIDFile.Stale = !st.PIDFile.Alive || !st.PIDFile.IsNode
	}
	st.NodePIDs = u.nodePIDs(info, infoErr == nil)

	u.self = u.o.Self
	if infoErr == nil {
		st.Running = Build{Path: info.Exe, Version: info.OpVersion, Commit: info.Commit, Source: "node.json"}
		if filepath.IsAbs(info.Exe) {
			u.self = info.Exe
		}
	}
	st.Installed = u.checkBuild(ctx, u.self)
	st.BuildMatch = buildMatch(st.Installed, st.Running)
	st.Rollback = u.rollback()
	st.Stubs = u.findStubs()
	st.WereUp = u.sessionsUp()
}

// nodePIDs lists the verified node processes: the pid file's pid and the holders of node.lock.
func (u *runner) nodePIDs(info node.Info, haveInfo bool) []int {
	seen := map[int]bool{}
	out := []int{}
	add := func(pid int) {
		if pid <= 1 || pid == os.Getpid() || seen[pid] {
			return
		}
		seen[pid] = true
		out = append(out, pid)
	}
	if haveInfo && u.r.State.PIDFile.IsNode {
		add(info.PID)
	}
	for _, pid := range holders(filepath.Join(u.nodeDir(), "node.lock")) {
		if pid > 1 {
			if id, err := proc.Read(pid); err == nil && isNodeCommand(id.Cmdline) {
				add(pid)
			}
		}
	}
	sort.Ints(out)
	return out
}

func isNodeCommand(cmdline string) bool { return strings.Contains(cmdline, nodeCommandMark) }

// checkBuild runs `<path> version --json`, bounded at 20 s.
func (u *runner) checkBuild(ctx context.Context, path string) Build {
	b := Build{Path: path, Source: "version --json"}
	fail := func(msg string) Build {
		b.Source, b.Error = "", msg
		return b
	}
	if path == "" {
		return fail("no installed op path is known")
	}
	ctx, cancel := context.WithTimeout(ctx, versionWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version", "--json")
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return fail(oneLine(err.Error()))
	}
	var bi buildinfo.Info
	if err := json.Unmarshal(out, &bi); err != nil || bi.Version == "" {
		return fail("version --json printed no version")
	}
	b.Version, b.Commit = bi.Version, bi.Commit
	return b
}

// buildMatch compares version and commit; nil when either build is unknown.
func buildMatch(installed, running Build) *bool {
	if installed.Version == "" || running.Version == "" {
		return nil
	}
	m := installed.Version == running.Version && installed.Commit == running.Commit
	return &m
}

func (u *runner) rollback() Rollback {
	rb := Rollback{UpgradeRecord: "none"}
	if u.self != "" {
		rb.NewPresent = exists(u.self + ".new")
		rb.InstalledPresent = exists(u.self)
	}
	if rec, err := node.ReadUpgrade(u.o.StateDir); err == nil {
		switch rec.Outcome {
		case node.OutcomeUpgraded, node.OutcomeRolledBack, node.OutcomeFailed:
			rb.UpgradeRecord = rec.Outcome
		}
	}
	return rb
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// sessionDirs lists the names of the session folders, sorted.
func (u *runner) sessionDirs() []string {
	ents, err := os.ReadDir(filepath.Join(u.o.StateDir, "sessions"))
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names
}

// sessionsUp lists the sessions whose state.json was not ended.
func (u *runner) sessionsUp() []string {
	out := []string{}
	for _, name := range u.sessionDirs() {
		b, err := os.ReadFile(filepath.Join(u.o.StateDir, "sessions", name, "state.json"))
		if err != nil {
			continue
		}
		var s protocol.Status
		if json.Unmarshal(b, &s) != nil || s.State == "" || s.State.Ended() {
			continue
		}
		out = append(out, name)
	}
	return out
}

func readMeta(path string) (protocol.Meta, error) {
	var m protocol.Meta
	b, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}
