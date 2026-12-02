package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	gitCheckTimeout = 5 * time.Second
	gitFetchTimeout = 30 * time.Second
	fetchConfigFile = "release-fetch.json"
)

var (
	gitDescribeRE = regexp.MustCompile(`-g([0-9a-f]{7,40})$`)
	bareCommitRE  = regexp.MustCompile(`^([0-9a-f]{7,40})$`)
	fullCommitRE  = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// CommitOf extracts the commit hash from a build version stamp, rejecting empty, "dev", and "-dirty" builds.
func CommitOf(version string) (string, bool) {
	if version == "" || version == "dev" || strings.HasSuffix(version, "-dirty") {
		return "", false
	}
	if m := gitDescribeRE.FindStringSubmatch(version); m != nil {
		return m[1], true
	}
	if m := bareCommitRE.FindStringSubmatch(version); m != nil {
		return m[1], true
	}
	return "", false
}

// CheckOnOriginMain verifies locally (zero network) that commit exists in repo and is an ancestor of
// refs/remotes/origin/main. A stale local ref fails closed.
func CheckOnOriginMain(ctx context.Context, repo, commit string) (string, error) {
	if repo == "" || !bareCommitRE.MatchString(commit) {
		return "", errors.New("invalid repo or commit")
	}
	ctx, cancel := context.WithTimeout(ctx, gitCheckTimeout)
	defer cancel()
	env := cleanGitEnv()
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "--verify", "--quiet", commit+"^{commit}")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("commit %s not found in %s: %w", commit, repo, err)
	}
	full := strings.TrimSpace(string(out))
	if !fullCommitRE.MatchString(full) {
		return "", fmt.Errorf("unexpected rev-parse output for %s", commit)
	}
	check := exec.CommandContext(ctx, "git", "-C", repo, "merge-base", "--is-ancestor", full, "refs/remotes/origin/main")
	check.Env = env
	if err := check.Run(); err != nil {
		return "", fmt.Errorf("commit %s is not on refs/remotes/origin/main: %w", full[:12], err)
	}
	return full, nil
}

func cleanGitEnv() []string {
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") {
			env = append(env, e)
		}
	}
	return env
}

type fetchConfig struct {
	Repo    string `json:"repo"`
	KeyPath string `json:"key_path"`
}

// FetchOriginMain refreshes refs/remotes/origin/main in the owner-configured repo when
// <stateDir>/release-fetch.json exists and the node is not a container node. The deploy key
// (when configured) is passed to ssh by path only and never read, written, copied, or logged.
func FetchOriginMain(ctx context.Context, stateDir string) error {
	if os.Getenv("OP_CONTAINER") == "1" || stateDir == "" {
		return nil
	}
	cfgPath := filepath.Join(stateDir, fetchConfigFile)
	b, err := os.ReadFile(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", cfgPath, err)
	}
	var cfg fetchConfig
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return fmt.Errorf("decode %s: %w", cfgPath, err)
	}
	repo, err := expandCleanAbs(cfg.Repo)
	if err != nil {
		return fmt.Errorf("release-fetch repo: %w", err)
	}
	fi, err := os.Stat(repo)
	if err != nil || !fi.IsDir() {
		return fmt.Errorf("release-fetch repo %q is not an existing directory", repo)
	}
	sshCmd := "false"
	if cfg.KeyPath != "" {
		keyPath, err := validateKeyPath(cfg.KeyPath)
		if err != nil {
			return fmt.Errorf("release-fetch key_path: %w", err)
		}
		sshCmd = "ssh -i '" + strings.ReplaceAll(keyPath, "'", `'\''`) + "' -o IdentitiesOnly=yes -o BatchMode=yes"
	}
	fctx, cancel := context.WithTimeout(ctx, gitFetchTimeout)
	defer cancel()
	cmd := exec.CommandContext(fctx, "git", "-C", repo, "fetch", "--quiet", "--no-tags", "origin", "refs/heads/main:refs/remotes/origin/main")
	cmd.Env = append(cleanGitEnv(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND="+sshCmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("fetch origin/main: %v: %s", err, msg)
		}
		return fmt.Errorf("fetch origin/main: %w", err)
	}
	return nil
}

func expandCleanAbs(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("empty path")
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return "", errors.New("cannot expand ~")
		}
		if raw == "~" {
			raw = home
		} else {
			raw = filepath.Join(home, raw[2:])
		}
	}
	if !filepath.IsAbs(raw) {
		return "", errors.New("must be an absolute path")
	}
	return filepath.Clean(raw), nil
}

func validateKeyPath(raw string) (string, error) {
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("contains control characters")
		}
	}
	p, err := expandCleanAbs(raw)
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(p)
	if err != nil {
		return "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return "", errors.New("must be a regular non-symlink file")
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		return "", fmt.Errorf("must be mode 0600 (got %04o)", fi.Mode().Perm())
	}
	return p, nil
}
