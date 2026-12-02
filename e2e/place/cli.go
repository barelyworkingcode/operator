package place

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/state"
)

// ensureImage builds the box image from Containerfile (tag from its hash) and, with browser, the browser image from
// Browser.Containerfile on top of it (tag from the hash of both). An image already present is reused. build is the
// runtime's build command with its flags; it returns the tag to run.
func ensureImage(ctx context.Context, base, build []string, browser, chromium bool) (string, error) {
	dir, err := findDir()
	if err != nil {
		return "", err
	}
	bx, err := os.ReadFile(filepath.Join(dir, "Containerfile"))
	if err != nil {
		return "", err
	}
	boxSum := sha256.Sum256(bx)
	tag := "optest-box:" + hex.EncodeToString(boxSum[:])[:12]
	if err := buildIfMissing(ctx, base, tag, append(append([]string{}, build...), "-t", tag, "-f", dir+"/Containerfile", dir)); err != nil {
		return "", err
	}
	if !browser {
		return tag, nil
	}
	br, err := os.ReadFile(filepath.Join(dir, "Browser.Containerfile"))
	if err != nil {
		return "", err
	}
	both := sha256.Sum256(append(append([]byte{}, bx...), br...))
	name, engines := "optest-box-browser", "webkit"
	if chromium {
		name, engines = "optest-box-browser-chromium", "webkit,chromium"
	}
	btag := name + ":" + hex.EncodeToString(both[:])[:12]
	err = buildIfMissing(ctx, base, btag, append(append([]string{}, build...), "--build-arg", "BASE="+tag, "--build-arg", "ENGINES="+engines, "-t", btag, "-f", dir+"/Browser.Containerfile", dir))
	return btag, err
}

func buildIfMissing(ctx context.Context, base []string, tag string, buildArgs []string) error {
	if _, err := run(ctx, base, "image", "inspect", tag); err == nil {
		return nil
	}
	fmt.Println("build", tag)
	_, err := run(ctx, base, buildArgs...)
	return err
}

func findDir() (string, error) {
	d, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		p := filepath.Join(d, "e2e", "image")
		if _, err := os.Stat(filepath.Join(p, "Containerfile")); err == nil {
			return p, nil
		}
		if n := filepath.Dir(d); n != d {
			d = n
			continue
		}
		return "", errors.New("e2e/image/Containerfile not found above the working directory")
	}
}

// cliBox is a running container driven through a CLI (docker or container).
type cliBox struct {
	base []string // command prefix, e.g. docker --context colima-<profile>
	id   string
	del  []string // args after base that remove a container
}

func (b *cliBox) ID() string { return b.id }

func (b *cliBox) Exec(ctx context.Context, argv, env []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	args := append([]string{}, b.base[1:]...)
	args = append(args, "exec")
	if stdin != nil {
		args = append(args, "-i")
	}
	for _, e := range env {
		args = append(args, "-e", e)
	}
	args = append(args, b.id)
	args = append(args, argv...)
	c := exec.CommandContext(ctx, b.base[0], args...)
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, stderr
	err := c.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	return 0, err
}

func (b *cliBox) Down(ctx context.Context) error {
	args := append(append([]string{}, b.base[1:]...), b.del...)
	args = append(args, b.id)
	out, err := exec.CommandContext(ctx, b.base[0], args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s remove: %v: %s", b.base[0], err, bytes.TrimSpace(out))
	}
	return nil
}

func run(ctx context.Context, base []string, args ...string) (string, error) {
	var o, e bytes.Buffer
	c := exec.CommandContext(ctx, base[0], append(append([]string{}, base[1:]...), args...)...)
	c.Stdout, c.Stderr = &o, &e
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %v: %s", base[0], strings.Join(args, " "), err, strings.TrimSpace(e.String()))
	}
	return strings.TrimSpace(o.String()), nil
}

func runArgs(s Spec, name string) []string {
	a := []string{"run", "-d", "--name", name, "--label", "optest.run=" + s.RunID, "--label", container.TestRunLabel + "=" + s.RunID}
	if dir, err := state.Dir(); err == nil {
		if raw, err := os.ReadFile(filepath.Join(dir, "authz", "node.id")); err == nil {
			if id := strings.TrimSpace(string(raw)); id != "" {
				a = append(a, "--label", container.NodeIDLabel+"="+id)
			}
		}
	}
	if topic := strings.TrimSpace(os.Getenv("OP_TOPIC")); topic != "" {
		a = append(a, "--label", container.TopicLabel+"="+topic)
	}
	for k, v := range s.Labels {
		a = append(a, "--label", k+"="+v)
	}
	for _, m := range s.Mounts {
		v := m.Host + ":" + m.Box
		if m.ReadOnly {
			v += ":ro"
		}
		a = append(a, "-v", v)
	}
	return a
}

// prune removes the containers labelled optest.run (=run when set) and returns the count.
func prune(ctx context.Context, base, ls, del []string, runID string) (int, error) {
	f := "label=optest.run"
	if runID != "" {
		f += "=" + runID
	}
	out, err := run(ctx, base, append(append([]string{}, ls...), "--filter", f)...)
	if err != nil {
		return 0, err
	}
	ids := strings.Fields(out)
	if len(ids) == 0 {
		return 0, nil
	}
	if _, err := run(ctx, base, append(append([]string{}, del...), ids...)...); err != nil {
		return 0, err
	}
	return len(ids), nil
}
