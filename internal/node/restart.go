package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// LiveStateDirEnv names one more folder the node counts as live, beside the account's own ~/.op.
// It can only add a refusal, so a scratch home can be made to count as live.
const LiveStateDirEnv = "OP_LIVE_STATE_DIR"

// RestartParams are the params of node.restart.
type RestartParams struct {
	Live  bool   `json:"live"`
	Force bool   `json:"force"`
	ID    string `json:"id,omitempty"` // 16 to 64 lowercase hex digits; invalid or empty generates a new one
}

// BusyReporter is an optional Service method: the sessions and questions a restart would cut off.
// The types match session.BusySnapshot, an alias of this unnamed struct.
type BusyReporter interface {
	Busy() struct {
		Sessions  []struct{ Name, State string }
		Questions int
	}
}

// restart is node.restart: it checks that the caller may restart this node and that nothing is
// busy, then hands the node to a new run of its own executable. It changes no file.
func (u *upgrader) restart(_ context.Context, req serve.Request, b *serve.Bytes) (any, error) {
	c := req.Caller
	var p RestartParams
	_ = b.Control(UpgradePhase{Phase: "checking"})
	if c.Role == protocol.RoleWorker {
		return nil, &protocol.Error{
			Code:    protocol.CodeForbidden,
			Message: "only the operator or a chief may restart a node",
			Hint:    "run op node restart from your own shell, on the node itself",
		}
	}
	if len(req.Params) > 0 {
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &protocol.Error{Code: protocol.CodeBadParams, Message: `node.restart params are {"live", "force"}`, Hint: "see docs/PROTOCOL.md"}
		}
	}
	if isContainerMain() {
		return nil, upgradeFailed("recreate it with a current image: op container rm <host>, then op container add container <host> --image <ref>",
			"this node is the main process of a container and cannot restart itself")
	}
	if u.self == "" {
		return nil, upgradeFailed("restart by hand: op node down, op node up", "cannot find the running op")
	}
	if !p.Live && u.isLive() {
		return nil, &protocol.Error{
			Code:    protocol.CodeBadParams,
			Message: fmt.Sprintf("this is the live node (state folder %s)", filepath.Clean(u.stateDir)),
			Hint:    "run: op node restart --live, after the owner agrees",
		}
	}
	if !p.Force {
		if err := u.busyRefusal(); err != nil {
			return nil, err
		}
	}
	if !u.busy.CompareAndSwap(false, true) {
		return nil, upgradeFailed("wait for the upgrade to finish", "an upgrade or restart is already running")
	}
	id, err := upgradeIDFor(p.ID)
	if err != nil {
		u.busy.Store(false)
		return nil, upgradeFailed("run the command again", "%v", err)
	}
	_ = u.logger.Log(telemetry.Entry{
		Time: time.Now(), Level: "info", Op: "node.restart", Status: "ok", Trace: telemetry.NewTrace(), Session: c.Session,
		Msg: fmt.Sprintf("node.restart live=%t force=%t caller=%s", p.Live, p.Force, c.Role),
	})
	_ = b.Control(UpgradePhase{Phase: "swapping", ID: id})
	u.swaps <- swap{id: id, from: buildinfo.Version, to: buildinfo.Version, self: u.self, restart: true}
	return nil, nil
}

// busySnapshot is the sessions (name and state) and the count of open questions a restart would cut off.
func (u *upgrader) busySnapshot() (sessions []string, names []string, questions int) {
	for _, s := range u.services {
		br, ok := s.(BusyReporter)
		if !ok {
			continue
		}
		snap := br.Busy()
		questions += snap.Questions
		for _, b := range snap.Sessions {
			sessions = append(sessions, b.Name)
			names = append(names, fmt.Sprintf("%s (%s)", b.Name, b.State))
		}
	}
	return sessions, names, questions
}

func (u *upgrader) busyRefusal() error {
	_, names, questions := u.busySnapshot()
	if len(names) == 0 && questions == 0 {
		return nil
	}
	return upgradeFailed("wait for them, or run: op node restart --force",
		"%d sessions are busy: %s; %d open questions", len(names), strings.Join(names, ", "), questions)
}

// isLive is true for the state folder of the account's own ~/.op, and for the folder named in LiveStateDirEnv.
func (u *upgrader) isLive() bool { return IsLiveStateDir(u.stateDir) }

// IsLiveStateDir reports whether stateDir is the account's own ~/.op or the folder named in LiveStateDirEnv.
func IsLiveStateDir(stateDir string) bool {
	dir := resolveDir(stateDir)
	if extra := os.Getenv(LiveStateDirEnv); extra != "" && resolveDir(extra) == dir {
		return true
	}
	var usr *user.User
	var err error
	if runtime.GOOS == "windows" {
		usr, err = user.Current()
	} else {
		usr, err = user.LookupId(strconv.Itoa(os.Getuid()))
	}
	if err != nil || usr.HomeDir == "" {
		return false
	}
	return filepath.Base(stateDir) == ".op" && resolveDir(filepath.Dir(stateDir)) == resolveDir(usr.HomeDir)
}

func resolveDir(dir string) string {
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		return r
	}
	return filepath.Clean(dir)
}
