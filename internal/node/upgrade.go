package node

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/buildinfo"
	"barelyworkingcode/operator/internal/proc"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/release"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

// UpgradeWindow is how long the new node has to report ready (a restart: to answer hello) before the old node gives up on it.
const UpgradeWindow = 30 * time.Second

const (
	upgradeFile        = "upgrade.json"
	newSuffix          = ".new"
	oldSuffix          = ".old"
	retiredSuffix      = ".retired"
	maxBuildBytes      = 1 << 30
	versionWait        = 20 * time.Second
	killWait           = 10 * time.Second
	startLockWait      = 5 * time.Second
	closeWait          = 30 * time.Second
	closeServicesLimit = 20 * time.Second // the old node's services, after a good swap
	prepareLimit       = 45 * time.Second // from the end of the start-lock wait: closeWait, and 15 s for suspend, socket removal and endConns
	logTailLines       = 20
	logTailMaxBytes    = 64 << 10

	OutcomeUpgraded   = "upgraded"
	OutcomeRolledBack = "rolled_back" // a restart whose new node did not answer
	OutcomeFailed     = "failed"      // an upgrade whose new node did not report ready
)

// UpgradeParams are the description of a build a node swaps to: its size, hash, version, OS and arch.
type UpgradeParams struct {
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	OpVersion string `json:"op_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	// ID is the id the caller names for the record upgrade.json will hold. A caller that does not
	// get the "swapping" frame (a tailnet closes with the old node) polls node.upgrade_status for it.
	// A node ignores one that is not 16 to 64 lowercase hex digits (an even number) and makes its own.
	ID string `json:"id,omitempty"`
}

// UpgradePhase is a control frame of node.restart. ID is set on "swapping" only: it names the
// record upgrade.json will hold, so the caller can tell this upgrade's outcome from an older one.
type UpgradePhase struct {
	Phase string `json:"phase"`
	ID    string `json:"id,omitempty"`
}

// UpgradeRecord is upgrade.json and the result of node.upgrade_status. Reason and LogTail belong
// to a rollback or a failed upgrade; either always writes LogTail, as an empty array when the log has no lines.
type UpgradeRecord struct {
	ID              string    `json:"id"`
	Outcome         string    `json:"outcome"`
	From            string    `json:"from"`
	To              string    `json:"to"`
	At              time.Time `json:"at"`
	SessionsStopped int       `json:"sessions_stopped"`
	Reason          string    `json:"reason,omitempty"`
	LogTail         []string  `json:"log_tail,omitempty"`
	Kind            string    `json:"kind,omitempty"` // "restart" for a restart; an upgrade leaves it empty
}

func (r UpgradeRecord) MarshalJSON() ([]byte, error) {
	type plain UpgradeRecord
	if r.Outcome != OutcomeRolledBack && r.Outcome != OutcomeFailed {
		return json.Marshal(plain(r))
	}
	if r.LogTail == nil {
		r.LogTail = []string{}
	}
	return json.Marshal(struct {
		plain
		Reason  string   `json:"reason"`
		LogTail []string `json:"log_tail"`
	}{plain(r), r.Reason, r.LogTail})
}

// ReadUpgrade reads upgrade.json. The error wraps fs.ErrNotExist when no upgrade has run.
func ReadUpgrade(stateDir string) (UpgradeRecord, error) {
	var rec UpgradeRecord
	err := readRecord(stateDir, upgradeFile, "upgrade", &rec)
	return rec, err
}

// swap is a build that has replaced the node's executable and waits for Run to hand the node over.
type swap struct {
	id, from, to, self string
	restart            bool // the files stay as they are
}

type upgrader struct {
	stateDir  string
	self      string // the executable, found before any rename: Linux names a renamed file by its new path
	logger    telemetry.Logger
	services  []Service
	busy      atomic.Bool
	linuxBusy sync.Map // archs whose kept build is being refreshed
	swaps     chan swap
	exit      func(int)
	service   bool // a service manager restarts this node after Run returns ErrServiceRestart
}

func newUpgrader(opts Options) *upgrader {
	u := &upgrader{stateDir: opts.StateDir, logger: opts.Logger, services: opts.Services, swaps: make(chan swap, 1), exit: os.Exit, service: opts.Service}
	if p, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = resolved
		}
		u.self = p
	}
	sdNotify("READY=1")
	return u
}

func sdNotify(state string) bool {
	sock := os.Getenv("NOTIFY_SOCKET")
	if sock == "" {
		return false
	}
	if sock[0] == '@' {
		sock = "\x00" + sock[1:]
	}
	conn, err := net.Dial("unixgram", sock)
	if err != nil {
		return false
	}
	defer conn.Close()
	_, err = conn.Write([]byte(state))
	return err == nil
}

func upgradeFailed(hint, format string, a ...any) *protocol.Error {
	return &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf(format, a...), Hint: hint}
}

// folderHint is the way on when the folder of op is not writable.
func folderHint(dir string) string {
	return "make " + dir + " writable for the account that runs this node, or replace op by hand: op node down, copy the new op, op node up"
}

// stageError is a failure of writeChecked with the hint the caller shows. A build that differs from
// what was announced is a *mismatchError in Err.
type stageError struct {
	Hint string
	Err  error
}

func (e *stageError) Error() string { return e.Err.Error() }

func (e *stageError) protocol() *protocol.Error { return upgradeFailed(e.Hint, "%v", e.Err) }

// mismatchError is a received build whose Field ("size" or "sha256") is not the announced one.
type mismatchError struct {
	Field, Got, Want string
}

func (e *mismatchError) Error() string {
	if e.Field == "size" {
		return fmt.Sprintf("the node received %s bytes and the caller sent %s", e.Got, e.Want)
	}
	return fmt.Sprintf("the %s of the received build is %s, not %s", e.Field, e.Got, e.Want)
}

// writeChecked writes the build p describes to path, which it first removes and creates exclusively: a
// file or symlink planted there is never followed. fill supplies the bytes. The size, SHA-256 and the
// build's own `version --json` must be the ones p names. phase hears "received" once the file is
// whole and "checked" once it runs; it may be nil. On failure the file is left for the caller to remove.
func writeChecked(ctx context.Context, path string, p UpgradeParams, fill func(io.Writer) (string, int64, error), phase func(string)) *stageError {
	folder := folderHint(filepath.Dir(path))
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return &stageError{folder, fmt.Errorf("cannot remove %s: %v", path, err)}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return &stageError{folder, fmt.Errorf("cannot write %s: %v", path, err)}
	}
	sum, n, err := fill(f)
	if cerr := f.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("write %s: %w", path, cerr)
	}
	const again = "send the build again"
	switch {
	case err != nil:
		return &stageError{again, err}
	case n != p.Size:
		return &stageError{again, &mismatchError{"size", fmt.Sprint(n), fmt.Sprint(p.Size)}}
	case sum != p.SHA256:
		return &stageError{again, &mismatchError{"sha256", sum, p.SHA256}}
	}
	if err := os.Chmod(path, 0o755); err != nil {
		return &stageError{folder, fmt.Errorf("cannot make %s executable: %v", path, err)}
	}
	if phase != nil {
		phase("received")
	}
	if err := checkBuild(ctx, path, p); err != nil {
		return &stageError{"pass a build of op for " + runtime.GOOS + "/" + runtime.GOARCH + " with the version you name", err}
	}
	if phase != nil {
		phase("checked")
	}
	return nil
}

// replaceSelf puts the checked build at newPath in place of op and gives the id of the swap. On Unix one
// atomic rename leaves no moment without an op. Windows cannot rename over a running executable, so op
// goes aside as op.exe.retired first. Any failure leaves op as it was. It removes the op.old that older
// builds leave.
func (u *upgrader) replaceSelf(newPath, givenID string) (string, *protocol.Error) {
	id, err := upgradeIDFor(givenID)
	if err != nil {
		return "", upgradeFailed("run the command again", "%v", err)
	}
	_ = os.Remove(u.self + oldSuffix)
	hint := folderHint(filepath.Dir(u.self))
	if runtime.GOOS != "windows" {
		if err := os.Rename(newPath, u.self); err != nil {
			return "", upgradeFailed(hint, "cannot rename %s to %s: %v", newPath, u.self, err)
		}
		return id, nil
	}
	retired := u.self + retiredSuffix
	_ = os.Remove(retired)
	if err := os.Rename(u.self, retired); err != nil {
		return "", upgradeFailed(hint, "cannot rename %s to %s: %v", u.self, retired, err)
	}
	if err := os.Rename(newPath, u.self); err != nil {
		rerr := os.Rename(retired, u.self)
		return "", upgradeFailed(hint, "cannot rename %s to %s: %v%s", newPath, u.self, err, restoreNote(rerr))
	}
	return id, nil
}

func restoreNote(err error) string {
	if err == nil {
		return ""
	}
	return "; restoring op also failed: " + err.Error()
}

// upgradeIDFor is the id the caller named, or a new one when it named none or a malformed one.
func upgradeIDFor(given string) (string, error) {
	if n := len(given); n >= 16 && n <= 64 {
		if _, err := hex.DecodeString(given); err == nil && given == strings.ToLower(given) {
			return given, nil
		}
	}
	return NewUpgradeID()
}

// NewUpgradeID makes an id for an upgrade or restart: 16 lowercase hex digits.
func NewUpgradeID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("make an upgrade id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// checkBuild runs `op.new version --json`: its OS, arch and version must be the ones the caller named.
func checkBuild(ctx context.Context, path string, p UpgradeParams) error {
	vctx, cancel := context.WithTimeout(ctx, versionWait)
	defer cancel()
	out, err := exec.CommandContext(vctx, path, "version", "--json").Output()
	if err != nil {
		return fmt.Errorf("the new build does not run here (%s version --json): %w", path, err)
	}
	var info buildinfo.Info
	if err := json.Unmarshal(out, &info); err != nil {
		return fmt.Errorf("the new build answers version --json with something that is not JSON: %w", err)
	}
	switch {
	case info.OS != runtime.GOOS || info.Arch != runtime.GOARCH:
		return fmt.Errorf("the new build is for %s/%s and this node runs %s/%s", info.OS, info.Arch, runtime.GOOS, runtime.GOARCH)
	case info.Version != p.OpVersion:
		return fmt.Errorf("the new build is version %s, not the %s the caller named", info.Version, p.OpVersion)
	}
	return nil
}

// status is node.upgrade_status: the record of the last upgrade.
func (u *upgrader) status(context.Context, serve.Request) (any, error) {
	rec, err := ReadUpgrade(u.stateDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: "no upgrade has run on this node", Hint: "run on the chief: op release add <build>"}
	}
	if err != nil {
		return nil, upgradeFailed("fix or remove "+filepath.Join(dirPath(u.stateDir), upgradeFile), "%v", err)
	}
	return rec, nil
}

// handover runs on Run's goroutine after the files are swapped. It ends the sessions, releases the
// tailnet identity and the socket, starts the new node and watches it. A node that answers ends the
// handover with (nil, nil). A restart whose new node fails kills it and returns the listener it took again.
// A node run by its service skips the start: it records upgraded and returns (nil, nil), and Run ends with ErrServiceRestart.
// An upgrade that fails is recorded as failed and ends this node with (nil, nil): op stays the new build,
// nothing is killed or renamed back. An error means the old node could not serve again.
func (u *upgrader) handover(ctx context.Context, sw swap, ln net.Listener, endConns, reopenConns func()) (net.Listener, error) {
	ctx = context.WithoutCancel(ctx)
	// While no node answers, a caller that starts one (Ensure, from op node pipe) would
	// race the new node for node.lock, and a rollback could not kill the winner. Ensure takes
	// start.lock first, so this node holds it until it has a node again.
	lctx, lcancel := context.WithTimeout(ctx, startLockWait)
	lk, err := lockFile(lctx, filepath.Join(dirPath(u.stateDir), startLock), true)
	lcancel()
	if err == nil {
		defer lk.Close()
	} else {
		u.logText("error", "hold off other node starters for the upgrade", err)
	}
	reason := "upgrade"
	if sw.restart {
		reason = "restart"
	}
	if err := writeResumeMarker(u.stateDir, sw.id); err != nil {
		u.logText("error", "leave the marker that makes the new node resume the chiefs", err)
	}
	stopBackstop := armBackstop(prepareLimit, u.giveUp)
	stopped := u.endSessions(ctx, reason, closeWait)
	suspended := u.suspend(ctx)
	_ = ln.Close()
	if sock, err := SocketPath(u.stateDir); err == nil {
		_ = os.Remove(sock)
	}
	_ = os.Remove(filepath.Join(dirPath(u.stateDir), infoFile))
	endConns()

	rec := UpgradeRecord{ID: sw.id, From: sw.from, To: sw.to, SessionsStopped: stopped}
	if sw.restart {
		rec.Kind = "restart"
	}
	stopBackstop()
	if u.service {
		rec.At = time.Now().UTC()
		rec.Outcome = OutcomeUpgraded
		if err := u.record(rec); err != nil {
			u.log("error", rec, fmt.Errorf("the service restarts the node, but %w", err))
		} else {
			u.log("info", rec, nil)
		}
		return nil, nil
	}
	pid, failure, tail := u.startAndWatch(ctx, sw)
	rec.At = time.Now().UTC()
	if failure == "" {
		rec.Outcome = OutcomeUpgraded
		if err := u.record(rec); err != nil {
			u.log("error", rec, fmt.Errorf("the new node runs, but %w", err))
		} else {
			u.log("info", rec, nil)
			if pid > 0 && sdNotify(fmt.Sprintf("MAINPID=%d\nREADY=1", pid)) {
				time.Sleep(100 * time.Millisecond)
			}
		}
		return nil, nil
	}

	if !sw.restart {
		rec.Outcome, rec.Reason, rec.LogTail = OutcomeFailed, failure, tail
		if err := u.record(rec); err != nil {
			u.log("error", rec, err)
		}
		u.log("error", rec, errors.New(rec.Reason))
		return nil, nil
	}

	rec.Outcome, rec.Reason, rec.LogTail = OutcomeRolledBack, failure, tail
	removeResumeMarker(u.stateDir)
	if pid > 0 {
		proc.KillTree(pid)
		wctx, cancel := context.WithTimeout(ctx, killWait)
		if err := waitProcessGone(wctx, pid); err != nil {
			rec.Reason += "; " + err.Error()
		}
		cancel()
		proc.Reap(pid)
	}
	// The record comes first: the new node is gone, and a caller that reaches this node again reads it.
	if err := u.record(rec); err != nil {
		u.log("error", rec, err)
	}
	u.log("error", rec, errors.New(rec.Reason))
	ln, err = u.retake(ctx, suspended, reopenConns)
	u.busy.Store(false)
	return ln, err
}

func (u *upgrader) record(rec UpgradeRecord) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	path := filepath.Join(dirPath(u.stateDir), upgradeFile)
	if err := atomicfile.Write(path, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("write the upgrade record: %w", err)
	}
	return nil
}

// armBackstop calls onStuck after limit unless the returned stop runs first.
func armBackstop(limit time.Duration, onStuck func()) (stop func()) {
	timer := time.AfterFunc(limit, onStuck)
	return func() { timer.Stop() }
}

// giveUp ends a node whose handover is stuck before the new node starts. It removes the files that
// make clients and the next starter believe this node still serves; the service manager or the owner starts the node again.
func (u *upgrader) giveUp() {
	u.logText("error", "the handover did not reach the new node within 45 s; this node ends itself", nil)
	if sock, err := SocketPath(u.stateDir); err == nil {
		_ = os.Remove(sock)
	}
	_ = os.Remove(filepath.Join(dirPath(u.stateDir), infoFile))
	u.exit(1)
}

// endSessions ends every session with the reason and says how many ended. Services close in order, as
// before; all share one wait, and a service still closing when it ends is logged and skipped, and its
// goroutine is left to finish.
func (u *upgrader) endSessions(ctx context.Context, reason string, wait time.Duration) int {
	cctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	stopped := 0
	for _, s := range u.services {
		rc, ok := s.(ReasonCloser)
		if !ok {
			continue
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := rc.CloseFor(cctx, reason); err != nil {
				u.logText("error", "end sessions for the "+reason, err)
			}
		}()
		select {
		case <-done:
		case <-cctx.Done():
			select {
			case <-done:
			default:
				u.logText("error", fmt.Sprintf("end sessions for the %s: %T did not finish within %s; skipped", reason, s, wait), cctx.Err())
				continue
			}
		}
		if n, ok := s.(SessionCounter); ok {
			stopped += n.SessionsStopped()
		}
	}
	return stopped
}

// suspend releases each service's identity and returns the ones released.
func (u *upgrader) suspend(ctx context.Context) []Suspender {
	var out []Suspender
	for _, s := range u.services {
		sp, ok := s.(Suspender)
		if !ok {
			continue
		}
		if err := sp.Suspend(ctx); err != nil {
			u.logText("error", "release the tailnet identity for the upgrade", err)
		}
		out = append(out, sp)
	}
	return out
}

// retake binds the socket again, brings back the identity and lets the services work.
func (u *upgrader) retake(ctx context.Context, suspended []Suspender, reopenConns func()) (net.Listener, error) {
	ln, err := listenAfterKill(ctx, u.stateDir)
	if err != nil {
		return nil, fmt.Errorf("retake the node socket after the rolled-back upgrade: %w", err)
	}
	reopenConns()
	for _, s := range u.services {
		if r, ok := s.(Reopener); ok {
			r.Reopen()
		}
	}
	// The tailnet may take long or fail when the control server is unreachable: the node answers
	// locally meanwhile, and logs the outcome as Register does.
	for _, sp := range suspended {
		go func() {
			if err := sp.Resume(ctx); err != nil {
				u.logText("error", "retake the tailnet identity after the rolled-back upgrade", err)
			}
		}()
	}
	return ln, nil
}

// listenAfterKill is Listen for a node whose killed successor may still hold node.lock: the leader
// of a killed process reads as gone while its other threads are still closing the descriptors. The
// lock is the signal, so it retries on ErrRunning until the lock is free, or killWait ends.
func listenAfterKill(ctx context.Context, stateDir string) (net.Listener, error) {
	ctx, cancel := context.WithTimeout(ctx, killWait)
	defer cancel()
	for {
		ln, err := Listen(stateDir)
		if !errors.Is(err, ErrRunning) {
			return ln, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// startAndWatch starts the new node. An upgrade succeeds on the new node's ready line, with no hello: a
// protocol jump refuses the old node's hello. A restart also waits for the first of: it exits, it refuses
// or fails the hello, it answers another version, the window ends, or it answers the expected version
// (reason ""). It returns the new node's pid, for the kill of a rollback.
func (u *upgrader) startAndWatch(ctx context.Context, sw swap) (pid int, reason string, tail []string) {
	errLog := filepath.Join(dirPath(u.stateDir), errLogFile)
	var offset int64
	if fi, err := os.Stat(errLog); err == nil {
		offset = fi.Size()
	}
	wctx, cancel := context.WithTimeout(ctx, UpgradeWindow)
	defer cancel()

	fail := func(format string, a ...any) (int, string, []string) {
		return pid, fmt.Sprintf(format, a...), logTail(errLog, offset)
	}
	line, pid, err := startDetached(wctx, u.stateDir, sw.self)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fail("the new node was not ready within %s", UpgradeWindow)
	case err != nil:
		return fail("the new node did not start: %v", err)
	case line.Error != "":
		return fail("the new node could not start: %s", line.Error)
	case !line.Started:
		return fail("the new node found another node running")
	}
	if !sw.restart {
		return pid, "", nil
	}

	exited := make(chan struct{})
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for !proc.Gone(pid) {
			select {
			case <-t.C:
			case <-wctx.Done():
				return
			}
		}
		close(exited)
	}()
	hello := make(chan error, 1)
	go func() { hello <- u.checkHello(wctx, sw.to) }()

	select {
	case err := <-hello:
		if err != nil {
			return fail("%v", err)
		}
		return pid, "", nil
	case <-exited:
		return fail("the new node exited")
	case <-wctx.Done():
		return fail("the new node did not answer hello within %s", UpgradeWindow)
	}
}

// checkHello sends the old node's own hello to the new node. The new node must answer, with the version the upgrade named.
func (u *upgrader) checkHello(ctx context.Context, want string) error {
	conn, err := Dial(ctx, u.stateDir)
	if err != nil {
		return fmt.Errorf("the new node does not answer: %w", err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	ours, err := protocol.Current()
	if err != nil {
		return err
	}
	w, r := protocol.NewWriter(conn), protocol.NewReader(conn)
	h := protocol.Hello{Version: ours, OpVersion: buildinfo.Version, Commit: buildinfo.Commit}
	raw, err := exchange(w, r, "1", "hello", "", h)
	var perr *protocol.Error
	switch {
	case errors.As(err, &perr):
		return fmt.Errorf("the new node refused hello (%s): %s", perr.Code, perr.Message)
	case err != nil:
		return fmt.Errorf("the new node did not answer hello: %w", err)
	}
	var res protocol.HelloResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return fmt.Errorf("the new node answered hello with something this node cannot read: %w", err)
	}
	if res.OpVersion != want {
		return fmt.Errorf("the new node answers version %s, not %s", res.OpVersion, want)
	}
	return nil
}

// logTail is the last lines of err.log written after offset, which is where the new node writes.
func logTail(path string, offset int64) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil
	}
	start := offset
	if start > fi.Size() {
		start = 0
	}
	if fi.Size()-start > logTailMaxBytes {
		start = fi.Size() - logTailMaxBytes
	}
	buf := make([]byte, fi.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
		return nil
	}
	var lines []string
	for _, l := range strings.Split(string(buf), "\n") {
		if l = strings.TrimRight(l, "\r"); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > logTailLines {
		lines = lines[len(lines)-logTailLines:]
	}
	return lines
}

// log writes the one node.upgrade line (§15): info for an upgrade, error for a rollback or a failed upgrade.
func (u *upgrader) log(level string, rec UpgradeRecord, err error) {
	msg := fmt.Sprintf("node.upgrade from %s to %s: %s", rec.From, rec.To, rec.Outcome)
	if rec.Reason != "" {
		msg += ": " + rec.Reason
	}
	u.logText(level, msg, err)
}

func (u *upgrader) logText(level, msg string, err error) {
	logNode(u.logger, "node.upgrade", level, msg, err)
}

// logNode writes one node entry: status ok, or error with err's text.
func logNode(logger telemetry.Logger, op, level, msg string, err error) {
	e := telemetry.Entry{Time: time.Now(), Level: level, Msg: msg, Op: op, Status: "ok", Trace: telemetry.NewTrace()}
	if err != nil {
		e.Status, e.Error = "error", err.Error()
	}
	_ = logger.Log(e)
}

// Upgrade states of a build a node fetched from its chief.
const (
	UpgradeWaiting  = "waiting"
	UpgradeSwapping = "swapping"
)

// UpgradeStatus is what op node top shows of a staged build.
type UpgradeStatus struct {
	Version string   `json:"version"`
	State   string   `json:"state"`
	Busy    []string `json:"busy"`
	Error   string   `json:"error,omitempty"`
}

// SelfUpgrade stages the build a node pulled from its chief and swaps it in when no session is busy,
// through the handover of a swap. The CLI makes one and hands it to the fleet service and to
// Options; Run binds it to its upgrader. Before that its methods fail.
type SelfUpgrade struct {
	stageMu sync.Mutex // held while a build is fetched or swapped in

	mu          sync.Mutex
	u           *upgrader
	staged      *release.Row
	status      UpgradeStatus
	downloading string
}

// Downloading is the version Stage is currently fetching, or empty.
func (s *SelfUpgrade) Downloading() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.downloading
}

func (s *SelfUpgrade) setDownloading(v string) { s.mu.Lock(); s.downloading = v; s.mu.Unlock() }

func (s *SelfUpgrade) bind(u *upgrader) {
	s.mu.Lock()
	s.u = u
	s.mu.Unlock()
}

func (s *SelfUpgrade) upgrader() (*upgrader, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.u == nil {
		return nil, errors.New("the node is not serving yet")
	}
	return s.u, nil
}

// Status is the staged build, or nil when none is staged.
func (s *SelfUpgrade) Status() *UpgradeStatus {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.staged == nil {
		return nil
	}
	st := s.status
	st.Busy = append([]string{}, st.Busy...)
	return &st
}

func (s *SelfUpgrade) setStaged(row *release.Row, state string, busy []string, errText string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.staged = row
	s.status = UpgradeStatus{State: state, Busy: busy, Error: errText}
	if row != nil {
		s.status.Version = row.Version
	}
}

func (s *SelfUpgrade) stagedRow() *release.Row {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.staged
}

// Stage fetches the build of row through open and holds it as op.new, checked, until Swap finds no
// session busy. It does nothing on a node that is the main process of a container, or for a build it already holds.
// A failure removes op.new and is returned.
func (s *SelfUpgrade) Stage(ctx context.Context, row release.Row, open func(context.Context) (io.ReadCloser, error)) error {
	u, err := s.upgrader()
	if err != nil {
		return err
	}
	if isContainerMain() || u.self == "" {
		return nil
	}
	if row.Size <= 0 || row.Size > maxBuildBytes || len(row.SHA256) != 64 {
		return fmt.Errorf("release %s %s: size %d and sha256 %q are not a build", row.Platform, row.Version, row.Size, row.SHA256)
	}
	s.stageMu.Lock()
	defer s.stageMu.Unlock()
	newPath := u.self + newSuffix
	if have := s.stagedRow(); have != nil && have.SHA256 == row.SHA256 && have.Version == row.Version {
		if _, err := os.Stat(newPath); err == nil {
			return nil
		}
	}
	if u.busy.Load() {
		return nil // a swap or an upgrade is running
	}
	s.setStaged(nil, "", nil, "")
	s.setDownloading(row.Version)
	defer s.setDownloading("")
	rc, err := open(ctx)
	if err != nil {
		return fmt.Errorf("release %s %s: %w", row.Platform, row.Version, err)
	}
	defer rc.Close()
	p := UpgradeParams{Size: row.Size, SHA256: row.SHA256, OpVersion: row.Version, OS: runtime.GOOS, Arch: runtime.GOARCH}
	fill := func(w io.Writer) (string, int64, error) {
		h := sha256.New()
		n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(rc, row.Size+1))
		return hex.EncodeToString(h.Sum(nil)), n, err
	}
	if serr := writeChecked(ctx, newPath, p, fill, nil); serr != nil {
		_ = os.Remove(newPath)
		var m *mismatchError
		if errors.As(serr.Err, &m) {
			return fmt.Errorf("release %s %s: %s %s, want %s", row.Platform, row.Version, m.Field, m.Got, m.Want)
		}
		return fmt.Errorf("release %s %s: %w", row.Platform, row.Version, serr.Err)
	}
	s.setStaged(&row, UpgradeWaiting, []string{}, "")
	return nil
}

// Swap is the job `upgrade`: with a build staged and no session busy it replaces op and hands the
// node over. A busy node keeps its op and its record names who it waits for.
func (s *SelfUpgrade) Swap(ctx context.Context) error {
	row := s.stagedRow()
	if row == nil {
		return nil
	}
	u, err := s.upgrader()
	if err != nil {
		return err
	}
	if !s.stageMu.TryLock() {
		return nil // a fetch is running; the next run finds its result
	}
	defer s.stageMu.Unlock()
	if row = s.stagedRow(); row == nil {
		return nil
	}
	busy, _, questions := u.busySnapshot()
	if len(busy) > 0 || questions > 0 {
		s.setStaged(row, UpgradeWaiting, busy, "")
		return nil
	}
	if !u.busy.CompareAndSwap(false, true) {
		return nil
	}
	handed := false
	defer func() {
		if !handed {
			u.busy.Store(false)
		}
	}()
	fail := func(err error) error {
		s.setStaged(row, UpgradeWaiting, []string{}, err.Error())
		return err
	}
	newPath := u.self + newSuffix
	if sum, err := fileSum(newPath); err != nil || sum != row.SHA256 {
		_ = os.Remove(newPath)
		s.setStaged(nil, "", nil, "")
		return fmt.Errorf("release %s %s: the staged build is gone or changed; the next sync fetches it again", row.Platform, row.Version)
	}
	id, perr := u.replaceSelf(newPath, "")
	if perr != nil {
		return fail(errors.New(perr.Message))
	}
	handed = true
	s.setStaged(row, UpgradeSwapping, []string{}, "")
	u.swaps <- swap{id: id, from: buildinfo.Version, to: row.Version, self: u.self}
	return nil
}

func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Waiting is the version of a staged build that waits for the swap and has not failed to start it;
// empty when there is none.
func (s *SelfUpgrade) Waiting() string {
	if st := s.Status(); st != nil && st.State == UpgradeWaiting && st.Error == "" {
		return st.Version
	}
	return ""
}

func (s *SelfUpgrade) SkipReason(version string) string {
	if isContainerMain() {
		return "skipped (container node)"
	}
	return "swap in progress"
}
