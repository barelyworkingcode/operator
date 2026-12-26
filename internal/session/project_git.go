package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/workers"
)

const (
	checkoutLimit = 2 << 30
	fetchBound    = 60 * time.Second
)

var errCheckoutSize = errors.New("Git checkout exceeds 2 GiB")

func projectCheckout(ctx context.Context, state, name, dir string, source project.Git, secrets []Secret) (string, bool, bool, error) {
	work, err := workers.WorkDir(state)
	if err != nil {
		return "", false, false, err
	}
	dest := filepath.Join(work, name)
	if dir != "" && !filepath.IsAbs(dir) {
		return dir, false, false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, fetchBound)
	defer cancel()
	unlock, err := projecthost.Lock(ctx, state)
	if err != nil {
		return "", false, false, err
	}
	defer unlock()

	if dir != "" && filepath.Clean(dir) != dest {
		if _, err := os.Lstat(dir); err == nil {
			cloned, err := useExistingCheckout(ctx, dir, source, secrets)
			return dir, false, cloned, err
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", false, false, err
		}
	}

	if err := os.MkdirAll(work, 0o700); err != nil {
		return "", false, false, err
	}
	if err := os.Mkdir(dest, 0o700); errors.Is(err, os.ErrExist) {
		cloned, err := useExistingCheckout(ctx, dest, source, secrets)
		return dest, true, cloned, err
	} else if err != nil {
		return "", false, false, err
	}
	created, err := os.Lstat(dest)
	if err != nil {
		return "", false, false, err
	}
	if err := cloneProject(ctx, dest, source, secrets); err != nil {
		if current, statErr := os.Lstat(dest); statErr == nil && os.SameFile(created, current) {
			_ = os.RemoveAll(dest)
		}
		return "", false, false, err
	}
	return dest, true, true, nil
}

func useExistingCheckout(ctx context.Context, dest string, source project.Git, secrets []Secret) (bool, error) {
	// Resolved so a symlinked folder (macOS /work) is used and the size walk reads its contents.
	dest, err := filepath.EvalSymlinks(dest)
	if err != nil {
		return false, err
	}
	info, err := os.Stat(dest)
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, fmt.Errorf("%s exists and is not a Git checkout directory", dest)
	}
	folder, err := os.Open(dest)
	if err != nil {
		return false, err
	}
	_, err = folder.Readdirnames(1)
	_ = folder.Close()
	if errors.Is(err, io.EOF) {
		err := cloneProject(ctx, dest, source, secrets)
		return err == nil, err
	}
	if err != nil {
		return false, err
	}
	origin, err := projecthost.CheckoutOrigin(ctx, dest)
	if err != nil {
		return false, fmt.Errorf("%s exists and is not a Git checkout", dest)
	}
	if want := GitHubRepo(source.URL); want != "" {
		if GitHubRepo(origin) != want {
			return false, fmt.Errorf("%s exists but its origin is not this project's GitHub repository", dest)
		}
	} else if cleanGitURL(origin) != cleanGitURL(source.URL) {
		return false, fmt.Errorf("%s exists but its origin is not this project's Git repository", dest)
	}
	return false, nil
}

func cleanGitURL(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimRight(s, "/")
	s = strings.TrimSuffix(s, ".git")
	return s
}

// configureGuestClone sets the guest's global GitHub and Azure DevOps credential helpers so agent
// commands use the session's GH_TOKEN and ADO_PAT.
func configureGuestClone(ctx context.Context, dir string) error {
	for _, args := range [][]string{
		{"config", "--global", "--replace-all", "credential.helper", ""},
		{"config", "--global", "--replace-all", "credential.https://github.com.helper", "!op git-credential"},
		{"config", "--global", "--replace-all", "credential.https://dev.azure.com.helper", "!op git-credential --env ADO_PAT --host dev.azure.com"},
		{"config", "--global", "--replace-all", "url.https://github.com/.insteadOf", "git@github.com:"},
		{"config", "--global", "--add", "url.https://github.com/.insteadOf", "ssh://git@github.com/"},
	} {
		if _, err := git(ctx, dir, args...); err != nil {
			return err
		}
	}
	return nil
}

// git runs git in dir with no prompt and no stdin, and returns its trimmed stdout.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if !sshConfigured(dir) {
		cmd.Env = append(cmd.Env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	// git's children keep stderr open after git is killed; WaitDelay stops Run waiting on them.
	cmd.WaitDelay = 3 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := runGit(cmd); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			return "", err
		}
		return "", errors.New(msg)
	}
	return strings.TrimSpace(out.String()), nil
}

// sshConfigured reports whether the user already chose how git runs ssh; BatchMode must not override it.
func sshConfigured(dir string) bool {
	if os.Getenv("GIT_SSH_COMMAND") != "" || os.Getenv("GIT_SSH") != "" {
		return true
	}
	out, err := exec.Command("git", "-C", dir, "config", "core.sshCommand").Output()
	return err == nil && strings.TrimSpace(string(out)) != ""
}

// GitHubRepo returns the normalized path of a GitHub remote.
func GitHubRepo(remote string) string {
	if rest, ok := strings.CutPrefix(remote, "git@github.com:"); ok {
		remote = "ssh://git@github.com/" + rest
	}
	u, err := url.Parse(remote)
	if err != nil || !strings.EqualFold(u.Host, "github.com") || (u.Scheme != "https" && u.Scheme != "ssh") {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(strings.TrimRight(u.Path, "/"), ".git"))
}

func gitProtocol(raw string) string {
	if i := strings.Index(raw, "://"); i > 0 {
		return strings.ToLower(raw[:i])
	}
	return "ssh"
}

// gitCredentials pairs each Git host op authenticates with the variable that holds its token.
var gitCredentials = []struct{ env, host string }{
	{"GH_TOKEN", "github.com"},
	{"ADO_PAT", "dev.azure.com"},
}

func hardenedGitConfig(checkout, sourceURL string, secrets []Secret) (args, env []string, err error) {
	proto := gitProtocol(sourceURL)
	args = []string{
		"-c", "core.hooksPath=/dev/null",
		"-c", "protocol.allow=never", "-c", "protocol." + proto + ".allow=always",
		"-c", "http.followRedirects=false",
		"-c", "credential.helper=",
	}
	var credentialEnv []string
	for _, c := range gitCredentials {
		for _, s := range secrets {
			if s.Deliver != DeliverEnv || s.Env != c.env {
				continue
			}
			op, err := os.Executable()
			if err != nil {
				return nil, nil, errors.New("cannot locate the Git credential helper")
			}
			quoted := "'" + strings.ReplaceAll(filepath.ToSlash(op), "'", "'\\''") + "'"
			args = append(args, "-c", "credential.https://"+c.host+".helper=!"+quoted+" git-credential --env "+c.env+" --host "+c.host)
			credentialEnv = append(credentialEnv, c.env+"="+s.Value)
			break
		}
	}
	env = append(credentialEnv, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_TERMINAL_PROMPT=0", "GIT_CEILING_DIRECTORIES="+filepath.Dir(checkout))
	for _, key := range []string{"PATH", "SystemRoot", "WINDIR", "TEMP", "TMP", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return args, env, nil
}

func cloneProject(ctx context.Context, checkout string, source project.Git, secrets []Secret) error {
	args, env, err := hardenedGitConfig(checkout, source.URL, secrets)
	if err != nil {
		return err
	}
	args = append(args, "clone", "--template=")
	if source.Branch != "" {
		args = append(args, "--branch="+source.Branch)
	}
	args = append(args, "--", source.URL, checkout)
	return runBoundedGit(ctx, checkout, args, env, "Git clone failed")
}

func runBoundedGit(ctx context.Context, checkout string, args, env []string, failMsg string) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = checkout
	cmd.Env = env
	// Git's stderr can contain transport details. Keep it out of replies and logs.
	cmd.WaitDelay = time.Second
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := checkCheckoutSize(ctx, checkout); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	err := runGit(cmd)
	cause := context.Cause(ctx)
	cancel(nil)
	<-done
	if cause != nil {
		return cause
	}
	if err != nil {
		return errors.New(failMsg)
	}
	return checkCheckoutSize(context.WithoutCancel(ctx), checkout)
}

func checkCheckoutSize(ctx context.Context, dir string) error {
	var size int64
	return filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil // Git moves temporary pack files during the walk.
		}
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("cannot measure checkout size: %w", err)
		}
		if info.Size() > checkoutLimit-size {
			return errCheckoutSize
		}
		size += info.Size()
		return nil
	})
}
