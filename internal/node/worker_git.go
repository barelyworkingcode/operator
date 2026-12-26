package node

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// workerWork is where a worker's checkout sits in its guest.
const workerWork = "/work"

// cloneScript clones the mirror into the image's empty /work and sets up the checkout.
// It configures GitHub authentication before the session receives any credentials.
// Arguments are branch (empty when detached), commit, origin URL, user name and email.
const cloneScript = `set -e
git config --global --add safe.directory /mirror
git clone --quiet /mirror /work
cd /work
git fetch --quiet /mirror '+refs/remotes/origin/*:refs/remotes/origin/*'
if [ -n "$1" ]; then git checkout --quiet -B "$1" "$2"; else git checkout --quiet --detach "$2"; fi
if [ -n "$3" ]; then git remote set-url origin "$3"; else git remote remove origin; fi
git config --global --replace-all credential.helper ''
git config --global credential.https://github.com.helper '!op git-credential'
git config --global url.https://github.com/.insteadOf git@github.com:
git config --global --add url.https://github.com/.insteadOf ssh://git@github.com/
if [ -n "$4" ]; then git config user.name "$4"; fi
if [ -n "$5" ]; then git config user.email "$5"; fi`

// WorkerCloneParams are the params of worker.clone: the checkout the worker's /work is made from.
type WorkerCloneParams struct {
	Branch string `json:"branch,omitempty"` // "" checks Commit out detached
	Commit string `json:"commit"`
	Origin string `json:"origin,omitempty"` // "" removes origin
	Name   string `json:"name,omitempty"`
	Email  string `json:"email,omitempty"`
}

// What worker.status reports.
const (
	WorkerWantBranch = "branch" // the branch /work is on
	WorkerWantFiles  = "files"  // how many entries /work holds
	WorkerWantGit    = "git"    // what a removal of the worker would discard
)

type WorkerStatusParams struct {
	Want string `json:"want"`
}

// WorkerStatus is the result of worker.status; only the fields of the Want asked for are set.
// The git fields are the trimmed output of git status --porcelain, for-each-ref refs/heads, stash list, rev-parse HEAD,
// and rev-list --branches --tags HEAD --not --remotes=origin (local inside guest, zero network), with Checked true when
// unmerged was computed and NoOrigin true when /work has no origin remote.
type WorkerStatus struct {
	Branch   string `json:"branch,omitempty"`
	Files    int    `json:"files"`
	Changed  string `json:"changed,omitempty"`
	Branches string `json:"branches,omitempty"`
	Stash    string `json:"stash,omitempty"`
	Head     string `json:"head,omitempty"`
	Unmerged string `json:"unmerged,omitempty"`
	Checked  bool   `json:"checked,omitempty"`
	NoOrigin bool   `json:"no_origin,omitempty"`
}

// workerGit answers worker.clone and worker.status: git in this worker's /work, for the node that made the worker.
type workerGit struct {
	container func() bool
	work      string
}

// door admits only the operator on this worker node's own host door: the host key's holder, never a session,
// a worker, a lead or any tailnet caller. Its authz row is the chief's; the check here narrows it.
func (g workerGit) door(c protocol.Caller, method string) error {
	if g.container() && c.Role == protocol.RoleOperator && !c.Remote() {
		return nil
	}
	return &protocol.Error{
		Code:    protocol.CodeForbidden,
		Message: method + " answers only the host door of a worker container node",
		Hint:    "the node that made the worker calls it as it starts or retires the worker",
	}
}

func (g workerGit) clone(ctx context.Context, req serve.Request) (any, error) {
	if err := g.door(req.Caller, req.Method); err != nil {
		return nil, err
	}
	var p WorkerCloneParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.Commit == "" {
		return nil, &protocol.Error{Code: protocol.CodeBadParams,
			Message: `worker.clone params are {"branch": "...", "commit": "...", "origin": "...", "name": "...", "email": "..."}; commit is required`,
			Hint:    "see docs/PROTOCOL.md"}
	}
	if _, err := g.run(ctx, "sh", "-c", cloneScript, "sh", p.Branch, p.Commit, p.Origin, p.Name, p.Email); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

func (g workerGit) status(ctx context.Context, req serve.Request) (any, error) {
	if err := g.door(req.Caller, req.Method); err != nil {
		return nil, err
	}
	var p WorkerStatusParams
	_ = json.Unmarshal(req.Params, &p)
	var st WorkerStatus
	var err error
	switch p.Want {
	case WorkerWantBranch:
		st.Branch, err = g.git(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	case WorkerWantFiles:
		st.Files, err = countEntries(g.work)
	case WorkerWantGit:
		for _, q := range []struct {
			out  *string
			args []string
		}{
			{&st.Changed, []string{"status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none"}},
			{&st.Branches, []string{"for-each-ref", "--format=%(objectname) %(refname:lstrip=2)", "refs/heads"}},
			{&st.Stash, []string{"stash", "list", "--format=%H"}},
			{&st.Head, []string{"rev-parse", "--verify", "HEAD^{commit}"}},
		} {
			if *q.out, err = g.git(ctx, q.args...); err != nil {
				break
			}
		}
		if err == nil {
			if _, oerr := g.git(ctx, "remote", "get-url", "origin"); oerr != nil {
				st.NoOrigin = true
				st.Checked = true
			} else if unmerged, uerr := g.git(ctx, "rev-list", "--branches", "--tags", "HEAD", "--not", "--remotes=origin"); uerr != nil {
				st.Unmerged = "unmerged check failed"
				st.Checked = true
			} else {
				st.Unmerged = unmerged
				st.Checked = true
			}
		}
	default:
		return nil, &protocol.Error{Code: protocol.CodeBadParams,
			Message: fmt.Sprintf(`worker.status params are {"want": %q, %q or %q}`, WorkerWantBranch, WorkerWantFiles, WorkerWantGit),
			Hint:    "see docs/PROTOCOL.md"}
	}
	if err != nil {
		return nil, err
	}
	return st, nil
}

// WorkerArchiveMaxBytes bounds the archive payload streamed by worker.archive.
const (
	WorkerArchiveMaxBytes = 64 << 20
	workerArchiveChunk    = 256 << 10
)

// WorkerArchiveChunk is one streamed event of worker.archive.
type WorkerArchiveChunk struct {
	Data []byte `json:"data"`
}

// WorkerArchiveResult is the final response of worker.archive.
type WorkerArchiveResult struct {
	Bytes int64 `json:"bytes"`
	Git   bool  `json:"git"`
}

var errArchiveTooLarge = errors.New("worker /work archive exceeds 64 MiB limit")

func (g workerGit) archive(ctx context.Context, req serve.Request, st *serve.Stream) (any, error) {
	if err := g.door(req.Caller, req.Method); err != nil {
		return nil, err
	}
	_, gitErr := g.git(ctx, "rev-parse", "--git-dir")
	isGit := gitErr == nil

	cw := &archiveChunkWriter{st: st, max: WorkerArchiveMaxBytes}
	gz := gzip.NewWriter(cw)
	tw := tar.NewWriter(&limitWriter{w: gz, max: WorkerArchiveMaxBytes})

	var err error
	if isGit {
		err = g.writeGitArchive(ctx, tw)
	} else {
		err = writeDirArchive(tw, g.work, "work")
	}
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = gz.Close()
	}
	if err == nil {
		err = cw.Flush()
	}
	if err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) {
			return nil, perr
		}
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
	}
	return WorkerArchiveResult{Bytes: cw.total, Git: isGit}, nil
}

func (g workerGit) writeGitArchive(ctx context.Context, tw *tar.Writer) error {
	status, err := g.gitRaw(ctx, "status", "--porcelain", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if err := writeTarBytes(tw, "status.txt", status); err != nil {
		return err
	}
	patch, _ := g.gitRaw(ctx, "diff", "HEAD")
	if err := writeTarBytes(tw, "changes.patch", patch); err != nil {
		return err
	}
	tmpDir, err := os.MkdirTemp("", "op-archive-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	bundlePath := filepath.Join(tmpDir, "bundle.git")
	if _, berr := g.git(ctx, "bundle", "create", bundlePath, "--branches", "--tags", "HEAD", "--not", "--remotes=origin"); berr != nil {
		_, berr = g.git(ctx, "bundle", "create", bundlePath, "--all")
		if berr == nil {
			if err := writeTarFile(tw, bundlePath, "bundle.git"); err != nil {
				return err
			}
		}
	} else if err := writeTarFile(tw, bundlePath, "bundle.git"); err != nil {
		return err
	}
	untracked, err := g.gitRaw(ctx, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return err
	}
	for _, entry := range bytes.Split(untracked, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		rel := filepath.Clean(filepath.FromSlash(string(entry)))
		if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if err := writeTarEntry(tw, filepath.Join(g.work, rel), "untracked/"+filepath.ToSlash(rel)); err != nil {
			return err
		}
	}
	return nil
}

func writeDirArchive(tw *tar.Writer, root, prefix string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		return writeTarEntry(tw, path, prefix+"/"+filepath.ToSlash(rel))
	})
}

func writeTarBytes(tw *tar.Writer, name string, data []byte) error {
	hdr := &tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: time.Now().UTC()}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

func writeTarFile(tw *tar.Writer, srcPath, name string) error {
	fi, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	hdr := &tar.Header{Name: name, Mode: int64(fi.Mode().Perm()), Size: fi.Size(), ModTime: fi.ModTime().UTC()}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err = io.Copy(tw, io.LimitReader(f, fi.Size()))
	return err
}

func writeTarEntry(tw *tar.Writer, srcPath, name string) error {
	fi, err := os.Lstat(srcPath)
	if err != nil {
		return err
	}
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		target, err := os.Readlink(srcPath)
		if err != nil {
			return err
		}
		return tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: target, Mode: 0o777, ModTime: fi.ModTime().UTC()})
	case fi.Mode().IsRegular():
		return writeTarFile(tw, srcPath, name)
	default:
		return nil
	}
}

type limitWriter struct {
	w       io.Writer
	written int64
	max     int64
}

func (l *limitWriter) Write(p []byte) (int, error) {
	if l.written+int64(len(p)) > l.max {
		return 0, errArchiveTooLarge
	}
	n, err := l.w.Write(p)
	l.written += int64(n)
	return n, err
}

type archiveChunkWriter struct {
	st    *serve.Stream
	buf   []byte
	total int64
	max   int64
}

func (w *archiveChunkWriter) Write(p []byte) (int, error) {
	if w.total+int64(len(p)) > w.max {
		return 0, errArchiveTooLarge
	}
	w.buf = append(w.buf, p...)
	w.total += int64(len(p))
	for len(w.buf) >= workerArchiveChunk {
		chunk := make([]byte, workerArchiveChunk)
		copy(chunk, w.buf[:workerArchiveChunk])
		if err := w.st.Event(WorkerArchiveChunk{Data: chunk}); err != nil {
			return 0, err
		}
		w.buf = w.buf[workerArchiveChunk:]
	}
	return len(p), nil
}

func (w *archiveChunkWriter) Flush() error {
	if len(w.buf) == 0 {
		return nil
	}
	chunk := make([]byte, len(w.buf))
	copy(chunk, w.buf)
	w.buf = w.buf[:0]
	return w.st.Event(WorkerArchiveChunk{Data: chunk})
}

func (g workerGit) git(ctx context.Context, args ...string) (string, error) {
	return g.run(ctx, "git", append([]string{"-C", g.work}, args...)...)
}

func (g workerGit) gitRaw(ctx context.Context, args ...string) ([]byte, error) {
	return g.runRaw(ctx, "git", append([]string{"-C", g.work}, args...)...)
}

// run runs one command as this node's user and returns its trimmed stdout; a failure carries the first line of its stderr.
func (g workerGit) run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := g.runRaw(ctx, name, args...)
	return strings.TrimSpace(string(out)), err
}

func (g workerGit) runRaw(ctx context.Context, name string, args ...string) ([]byte, error) {
	var out, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		first, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		if first == "" {
			first = err.Error()
		}
		return nil, &protocol.Error{Code: protocol.CodeFailed, Message: first}
	}
	return out.Bytes(), nil
}

// countEntries counts every file and folder under dir, dir itself left out.
func countEntries(dir string) (int, error) {
	n := -1
	err := filepath.WalkDir(dir, func(_ string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		n++
		return nil
	})
	if err != nil {
		return 0, &protocol.Error{Code: protocol.CodeFailed, Message: err.Error()}
	}
	return n, nil
}
