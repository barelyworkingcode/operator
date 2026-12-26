package projecthost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ErrNotGit is a folder that is not in a git repository.
var ErrNotGit = errors.New("not a git repository")

// ErrNoCommits is a repository whose HEAD has no commit yet.
var ErrNoCommits = errors.New("no commits")

// SyncMirror makes or updates <stateDir>/mirrors/<key>.git from dir and returns its path.
// A dir outside a git repository returns ErrNotGit.
func SyncMirror(ctx context.Context, stateDir, key, dir string) (string, error) {
	if _, err := git(ctx, dir, "rev-parse", "--git-dir"); err != nil {
		return "", fmt.Errorf("%w: %s", ErrNotGit, dir)
	}
	mirror := filepath.Join(stateDir, "mirrors", key+".git")
	if _, err := os.Stat(mirror); err == nil {
		if _, err := git(ctx, mirror, "fetch", "--prune", dir, "+refs/*:refs/*"); err != nil {
			return "", fmt.Errorf("update mirror of %s: %w", dir, err)
		}
		return mirror, nil
	}
	if err := os.MkdirAll(filepath.Dir(mirror), 0o700); err != nil {
		return "", fmt.Errorf("create %s: %w", filepath.Dir(mirror), err)
	}
	if _, err := git(ctx, "", "clone", "--mirror", dir, mirror); err != nil {
		_ = os.RemoveAll(mirror)
		return "", fmt.Errorf("mirror %s: %w", dir, err)
	}
	return mirror, nil
}

// Checkout is what the container clone checks out: the branch, or "" and the commit when detached, and origin's URL or "".
// A dir outside a git repository returns ErrNotGit; a repository with no commit, ErrNoCommits.
func Checkout(ctx context.Context, dir string) (branch, commit, origin string, err error) {
	if _, err = git(ctx, dir, "rev-parse", "--git-dir"); err != nil {
		return "", "", "", fmt.Errorf("%w: %s", ErrNotGit, dir)
	}
	if commit, err = git(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err != nil {
		return "", "", "", fmt.Errorf("%w: %s", ErrNoCommits, dir)
	}
	// A failure here is a detached HEAD: symbolic-ref exits non-zero.
	branch, _ = git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	origin, _ = git(ctx, dir, "remote", "get-url", "origin")
	return branch, commit, stripUserinfo(origin), nil
}

// CheckoutOrigin reads the origin of a checkout rooted at dir.
func CheckoutOrigin(ctx context.Context, dir string) (string, error) {
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", ErrNotGit
	}
	root, rootErr := os.Stat(top)
	here, hereErr := os.Stat(dir)
	if rootErr != nil || hereErr != nil || !os.SameFile(root, here) {
		return "", ErrNotGit
	}
	origin, _ := git(ctx, dir, "config", "--local", "--get", "remote.origin.url")
	return origin, nil
}

// Identity returns the folder's effective Git user name and email, or empty values when unset.
func Identity(ctx context.Context, dir string) (name, email string) {
	name, _ = git(ctx, dir, "config", "--get", "user.name")
	email, _ = git(ctx, dir, "config", "--get", "user.email")
	return name, email
}

// git runs in dir (when set) without inherited GIT_* variables or terminal prompts.
// An error carries git's first stderr line.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	// A missing object of a partial clone makes git fetch it, with the ssh command its .git/config names. A mounted
	// worker may have written that file.
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1")
	// A transport child can hold the output pipes open after the Git process is killed.
	cmd.WaitDelay = time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		first, _, _ := strings.Cut(strings.TrimSpace(errb.String()), "\n")
		if first == "" {
			first = err.Error()
		}
		return "", errors.New(first)
	}
	return strings.TrimSpace(out.String()), nil
}

// stripUserinfo removes the user and password of a URL, which a worker must not read from its clone's config.
// An address it cannot parse as a URL, but that holds a scheme and an @, is dropped.
func stripUserinfo(origin string) string {
	if !strings.Contains(origin, "://") {
		return origin // a path, or user@host:path (an ssh login name, not a secret)
	}
	u, err := url.Parse(origin)
	if err != nil {
		return ""
	}
	u.User = nil
	return u.String()
}
