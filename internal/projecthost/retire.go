package projecthost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/transport"
)

// UnsafeError names the work that would be lost by removing a worker.
// Running is true only when a live session blocks retirement.
type UnsafeError struct {
	Reason  string
	Running bool
}

func (e *UnsafeError) Error() string { return e.Reason }

var workerCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

type workerRef struct {
	sha, subject string
}

// WorkSafe checks a worker's sessions and checkout before a removal can discard its work.
func WorkSafe(ctx context.Context, rt container.Runtime, h hosts.Host) error {
	_, _, err := checkWork(ctx, rt, h, "", true)
	return err
}

// WorkTreeSafe checks a worker's /work checkout without blocking on running sessions.
func WorkTreeSafe(ctx context.Context, rt container.Runtime, h hosts.Host) error {
	_, _, err := checkWork(ctx, rt, h, "", false)
	return err
}

// CheckOrArchiveWork checks a worker's sessions and checkout. When archiveDir is non-empty and /work
// has unpushed or dirty work with no live session, it streams worker.archive to
// <archiveDir>/<host>-<UTCstamp>.tar.gz and returns (savedPath, reason, nil).
func CheckOrArchiveWork(ctx context.Context, rt container.Runtime, h hosts.Host, archiveDir string) (savedPath, reason string, err error) {
	return checkWork(ctx, rt, h, archiveDir, true)
}

func checkWork(ctx context.Context, rt container.Runtime, h hosts.Host, archiveDir string, checkSessions bool) (string, string, error) {
	info, err := rt.Inspect(ctx, h.Name)
	if err != nil {
		return "", "", err
	}
	if c := h.Container; c.Worker && c.Project != "" && info.Labels[container.ProjectLabel] != c.Project {
		return "", "", fmt.Errorf("container %s does not match its worker row", h.Name)
	}
	stopOnReturn := false
	if info.State == "stopped" {
		if err := rt.Start(ctx, h.Name); err != nil {
			return "", "", err
		}
		stopOnReturn = true
	}
	// Registered before defer release() so LIFO order closes the channel before Stop.
	defer func() {
		if stopOnReturn {
			_ = rt.Stop(context.WithoutCancel(ctx), h.Name)
		}
	}()
	conn, release, err := workerConn(ctx, rt, h)
	if err != nil {
		return "", "", err
	}
	defer release()
	if checkSessions {
		if err := checkWorkerSessions(ctx, conn, h.Name); err != nil {
			return "", "", err
		}
	} else if conn.Hello.Caller.Role != protocol.RoleOperator {
		return "", "", fmt.Errorf("cannot check host %q: its node rates this door %s, not operator", h.Name, conn.Hello.Caller.Role)
	}
	workErr := checkWorkerCheckout(ctx, conn, h)
	if workErr == nil {
		return "", "", nil
	}
	var unsafe *UnsafeError
	if archiveDir == "" || !errors.As(workErr, &unsafe) || unsafe.Running {
		return "", "", workErr
	}
	savedPath, err := saveWorkerArchive(ctx, conn, h.Name, archiveDir)
	if err != nil {
		stopOnReturn = true
		return "", "", err
	}
	return savedPath, unsafe.Reason, nil
}

func checkWorkerCheckout(ctx context.Context, conn *client.Conn, h hosts.Host) error {
	if WorkMount(h) != "" {
		return nil // the files are the host's own and stay when the container goes
	}
	ctx, cancel := context.WithTimeout(ctx, workerCallBound)
	defer cancel()
	if h.Container.Project == "" || h.Container.Project == project.Default {
		var st node.WorkerStatus
		if err := conn.Call(ctx, "worker.status", node.WorkerStatusParams{Want: node.WorkerWantFiles}, &st); err != nil || st.Files == 0 {
			return err
		}
		return &UnsafeError{Reason: "/work has files"}
	}
	var st node.WorkerStatus
	if err := conn.Call(ctx, "worker.status", node.WorkerStatusParams{Want: node.WorkerWantGit}, &st); err != nil {
		return err
	}
	if st.Changed != "" {
		n := strings.Count(st.Changed, "\n") + 1
		return &UnsafeError{Reason: fmt.Sprintf("%d changed or untracked %s", n, fileNoun(n))}
	}
	if n := len(strings.Fields(st.Stash)); n != 0 {
		return &UnsafeError{Reason: fmt.Sprintf("%d stash entries", n)}
	}
	if !st.Checked {
		return &UnsafeError{Reason: "guest image predates unpushed-work check"}
	}
	if !st.NoOrigin {
		if st.Unmerged != "" {
			return &UnsafeError{Reason: "unmerged commits in /work"}
		}
		return nil
	}
	dir := h.Container.Dir
	if dir == "" {
		return &UnsafeError{Reason: "/work has no origin remote"}
	}
	var refs []workerRef
	for _, line := range strings.Split(st.Branches, "\n") {
		if line == "" {
			continue
		}
		sha, name, ok := strings.Cut(line, " ")
		if !ok || !workerCommit.MatchString(sha) {
			return &UnsafeError{Reason: "HEAD of /work is not a commit"}
		}
		refs = append(refs, workerRef{sha, "branch " + name})
	}
	if !workerCommit.MatchString(st.Head) {
		return &UnsafeError{Reason: "HEAD of /work is not a commit"}
	}
	return workerRefsSafe(ctx, dir, append(refs, workerRef{st.Head, "HEAD " + st.Head[:7]}))
}

const workerArchiveBound = 2 * time.Minute

func saveWorkerArchive(ctx context.Context, conn *client.Conn, host, archiveDir string) (string, error) {
	if err := os.MkdirAll(archiveDir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(archiveDir, host+"-*.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	keep := false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, workerArchiveBound)
	defer cancel()
	var total int64
	var res node.WorkerArchiveResult
	err = conn.Stream(ctx, "worker.archive", struct{}{}, func(raw json.RawMessage) error {
		var chunk node.WorkerArchiveChunk
		if err := json.Unmarshal(raw, &chunk); err != nil {
			return err
		}
		total += int64(len(chunk.Data))
		if total > node.WorkerArchiveMaxBytes {
			return fmt.Errorf("worker archive of %s exceeds %d bytes", host, node.WorkerArchiveMaxBytes)
		}
		_, err := tmp.Write(chunk.Data)
		return err
	}, &res)
	if err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	dst := filepath.Join(archiveDir, fmt.Sprintf("%s-%s.tar.gz", host, stamp))
	if _, err := os.Stat(dst); err == nil {
		dst = filepath.Join(archiveDir, fmt.Sprintf("%s-%s.tar.gz", host, time.Now().UTC().Format("20060102T150405.000000000Z")))
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return "", err
	}
	keep = true
	return dst, nil
}

// workerCallBound bounds the connect to a worker's node and its ps.
const workerCallBound = 30 * time.Second

// workerConn connects to a worker's node over its host door: the channel the runtime opens, rated operator there.
// The connection lives until release; its node must answer hello within workerCallBound.
func workerConn(ctx context.Context, rt container.Runtime, h hosts.Host) (*client.Conn, func(), error) {
	factory := transport.NewFactory(transport.Options{Runtimes: func(string) (container.Runtime, error) { return rt, nil }})
	t, err := factory(h)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	cause := fmt.Errorf("the node of host %q did not answer hello within %s", h.Name, workerCallBound)
	timer := time.AfterFunc(workerCallBound, func() { cancel(cause) })
	conn, err := client.Connect(ctx, t, "")
	if !timer.Stop() || err != nil {
		cancel(nil)
		if conn != nil {
			conn.Close()
		}
		if errors.Is(context.Cause(ctx), cause) {
			return nil, nil, cause
		}
		return nil, nil, err
	}
	return conn, func() { conn.Close(); cancel(nil) }, nil
}

func checkWorkerSessions(ctx context.Context, conn *client.Conn, host string) error {
	ctx, cancel := context.WithTimeout(ctx, workerCallBound)
	defer cancel()
	// A container made before host keys rates this door a worker, and a worker's ps shows no sessions of the owner's: that is not "none".
	if conn.Hello.Caller.Role != protocol.RoleOperator {
		return fmt.Errorf("cannot check the sessions of host %q: its node rates this door %s, not operator (a container made before host keys); run: op container rm %s, then start again", host, conn.Hello.Caller.Role, host)
	}
	var rows struct {
		Sessions []struct {
			Name  string         `json:"name"`
			State protocol.State `json:"state"`
		} `json:"sessions"`
	}
	if err := conn.Call(ctx, "ps", struct{}{}, &rows); err != nil {
		return err
	}
	for _, row := range rows.Sessions {
		if !row.State.Ended() {
			return &UnsafeError{Reason: "a session is running: " + row.Name, Running: true}
		}
	}
	return nil
}

// workerRefsSafe checks worker refs against local refs only: the host sweep makes no git network calls.
func workerRefsSafe(ctx context.Context, dir string, refs []workerRef) error {
	target := "HEAD"
	_, originErr := git(ctx, dir, "remote", "get-url", "origin")
	if originErr == nil {
		if _, err := git(ctx, dir, "rev-parse", "--verify", "--quiet", "origin/HEAD^{commit}"); err == nil {
			target = "origin/HEAD"
		}
	}
	for _, ref := range refs {
		var merged bool
		if originErr == nil {
			pushed, _ := git(ctx, dir, "for-each-ref", "--contains="+ref.sha, "--format=%(refname)", "refs/remotes/origin")
			if pushed == "" {
				return &UnsafeError{Reason: ref.subject + " is not pushed to origin"}
			}
			merged = slices.Contains(strings.Fields(pushed), "refs/remotes/origin/HEAD")
		}
		if target == "HEAD" {
			_, err := git(ctx, dir, "merge-base", "--is-ancestor", ref.sha, target)
			merged = err == nil
		}
		if !merged {
			return &UnsafeError{Reason: ref.subject + " is not on " + target}
		}
	}
	return nil
}

func fileNoun(n int) string {
	if n == 1 {
		return "file"
	}
	return "files"
}
