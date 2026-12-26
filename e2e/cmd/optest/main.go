// Command optest is the host runner for the e2e tests: build, box up, run, box down.
package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"barelyworkingcode/operator/e2e/image"
	"barelyworkingcode/operator/e2e/place"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	exit := 0
	switch os.Args[1] {
	case "build":
		err = cmdBuild(os.Args[2:])
	case "run":
		exit, err = cmdRun(os.Args[2:])
	case "box":
		if len(os.Args) < 3 {
			usage()
		}
		switch os.Args[2] {
		case "smoke":
			exit, err = cmdScript(os.Args[3:], true)
		case "script":
			exit, err = cmdScript(os.Args[3:], false)
		case "prune":
			err = cmdPrune(os.Args[3:])
		default:
			usage()
		}
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "optest:", err)
		if exit != 2 {
			exit = 1
		}
	}
	os.Exit(exit)
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: optest run (--pkg <pkg>[,<pkg>...] [--run re] | --full) [--in-place [--lanes 1-3]] [--net loop|tailscale] [--cover] [--keep] [--place p] | build [--run id] [--cover] | box smoke [--browser [--n k]] [--place p] | box script [--place p] <file> | box prune [--sweep run] [--place p]")
	os.Exit(2)
}

func secs(t time.Time) string { return fmt.Sprintf("%.1fs", time.Since(t).Seconds()) }

func newRunID() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func pick(name string) (place.Place, error) {
	if name == "" {
		name = os.Getenv("OPTEST_PLACE")
	}
	switch name {
	case "", "docker":
		return place.Docker{}, nil
	case "apple":
		return place.Apple{}, nil
	}
	return nil, fmt.Errorf("unknown place %q (docker|apple)", name)
}

// build cross-compiles op and the stand-in claude for the box (same arch as the host: both places run native).
func build(ctx context.Context, run string, next, cover bool) (string, error) {
	// Colima shares only $HOME with its VM, so the default is under it; the Mac's $TMPDIR is not mountable.
	root := os.Getenv("OPTEST_TMP")
	if root == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(h, ".cache", "optest")
	}
	dir := filepath.Join(root, run, "bin")
	return dir, buildInto(ctx, dir, next, cover, false)
}

// releaseSigner writes a throwaway release key to dir for the tests to sign with and returns its public key, which
// the fixture op trusts in place of the pinned one.
func releaseSigner(dir string) (string, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", err
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", err
	}
	// The box user reads it through a read-only mount.
	err = os.WriteFile(filepath.Join(dir, "release-signer.key"), x509.MarshalPKCS1PrivateKey(key), 0o644)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub})), err
}

func buildInto(ctx context.Context, dir string, next, cover, optestTag bool) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	signer, err := releaseSigner(dir)
	if err != nil {
		return err
	}
	targets := [][3]string{{"op", "./cmd/op", "-X 'barelyworkingcode/operator/internal/release.linkedSigner=" + signer + "'"}, {"claude", "./e2e/standin", ""}, {"fixture", "./e2e/cmd/fixture", ""}, {"docker", "./e2e/cmd/fakeengine", ""}}
	if next {
		// op-next differs from op by its build stamp only: the second build the install and upgrade journey upgrades to.
		targets = append(targets, [3]string{"op-next", "./cmd/op", "-X barelyworkingcode/operator/internal/buildinfo.Version=next"})
		// op-zero is a protocol jump: a chief on it refuses every hello from the current build.
		targets = append(targets, [3]string{"op-zero", "./cmd/op", "-X barelyworkingcode/operator/internal/buildinfo.Version=zero -X barelyworkingcode/operator/internal/protocol.stampProto=99 -X barelyworkingcode/operator/internal/protocol.stampMinProto=99"})
	}
	var tags []string
	if optestTag {
		tags = append(tags, "optest")
	}
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	work := make(chan [3]string, len(targets))
	for _, t := range targets {
		work <- t
	}
	close(work)
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		firstErr error
	)
	for range min(len(targets), 4) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range work {
				if pctx.Err() != nil {
					return
				}
				a := []string{"build"}
				if len(tags) > 0 && strings.HasPrefix(t[0], "op") {
					a = append(a, "-tags", strings.Join(tags, ","))
				}
				if cover && strings.HasPrefix(t[0], "op") {
					// Only the op binaries are measured, not the stand-in, the fixture or the tests.
					a = append(a, "-cover", "-coverpkg=./...")
				}
				if t[2] != "" {
					a = append(a, "-ldflags", t[2])
				}
				c := exec.CommandContext(pctx, "go", append(a, "-o", filepath.Join(dir, t[0]), t[1])...)
				c.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
				c.Stdout, c.Stderr = os.Stderr, os.Stderr
				if err := c.Run(); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("go build %s: %w", t[1], err)
						cancel()
					}
					mu.Unlock()
					return
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return firstErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The install journey and the node upgrade tests run scripts/node-setup.sh from the bin folder.
	b, err := os.ReadFile("scripts/node-setup.sh")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "node-setup.sh"), b, 0o755)
}

func cmdBuild(args []string) error {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	run := fs.String("run", newRunID(), "run id")
	cover := fs.Bool("cover", false, "build op with coverage instrumentation (-cover -coverpkg=./...)")
	fs.Parse(args)
	t := time.Now()
	dir, err := build(context.Background(), *run, true, *cover)
	if err != nil {
		return err
	}
	fmt.Println(dir)
	fmt.Println("build", secs(t))
	return nil
}

// cmdScript returns the script's exit status; every error path has already torn the box down.
func cmdScript(args []string, smoke bool) (int, error) {
	fs := flag.NewFlagSet("box", flag.ExitOnError)
	pl := fs.String("place", "", "docker|apple")
	browser := fs.Bool("browser", false, "box smoke: use the browser image and launch WebKit in it")
	n := fs.Int("n", 1, "box smoke --browser: WebKit launches at once")
	fs.Parse(args)
	if *browser && !smoke {
		usage()
	}
	p, err := pick(*pl)
	if err != nil {
		return 0, err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	run := newRunID()

	var script string
	if smoke {
		f, err := os.CreateTemp("", "optest-smoke-*.sh")
		if err != nil {
			return 0, err
		}
		defer os.Remove(f.Name())
		f.WriteString("uname -sm\n")
		if *browser {
			// memory.peak is the cgroup's high-water mark; the file is absent on a cgroup v1 runtime.
			fmt.Fprintf(f, "pids=; for i in $(seq %d); do node /opt/optest/browsercheck.js & pids=\"$pids $!\"; done; rc=0; for p in $pids; do wait $p || rc=1; done\n", *n)
			f.WriteString("cat /sys/fs/cgroup/memory.peak 2>/dev/null | awk '{printf \"peak-memory %.0f MiB\\n\", $1/1048576}'\n")
		}
		f.Close()
		script = f.Name()
	} else {
		if fs.NArg() != 1 {
			usage()
		}
		script = fs.Arg(0)
	}
	script, err = filepath.Abs(script)
	if err != nil {
		return 0, err
	}
	if _, err := os.Stat(script); err != nil {
		return 0, err
	}

	bin, err := build(ctx, run, false, false)
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(filepath.Dir(bin))
	if *browser {
		if err := os.WriteFile(filepath.Join(bin, "browsercheck.js"), []byte(image.BrowserCheck), 0o644); err != nil {
			return 0, err
		}
	}

	t := time.Now()
	tag, err := p.EnsureImage(ctx, *browser, false)
	if err != nil {
		return 0, err
	}
	fmt.Println("image", secs(t))
	if sz, ok := p.(interface {
		ImageSize(context.Context, string) (int64, error)
	}); ok {
		if b, err := sz.ImageSize(ctx, tag); err == nil {
			fmt.Printf("image-size %s %.0f MiB\n", tag, float64(b)/1048576)
		}
	}

	t = time.Now()
	code := 0
	err = place.WithBox(ctx, p, place.Spec{
		RunID:   run,
		Browser: *browser,
		Labels:  map[string]string{"optest.place": p.Name()},
		Mounts:  []place.Mount{{Host: bin, Box: "/opt/optest", ReadOnly: true}},
	}, func(box place.Box) error {
		fmt.Println("up", secs(t))
		t = time.Now()
		sf, err := os.Open(script)
		if err != nil {
			return err
		}
		defer sf.Close()
		code, err = box.Exec(ctx, []string{"/bin/sh", "-s"},
			[]string{"PATH=/opt/optest:/usr/local/node/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"}, sf, os.Stdout, os.Stderr)
		fmt.Println("script", secs(t))
		return err
	})
	if err != nil {
		return 0, err
	}
	if ctx.Err() != nil {
		return 130, nil
	}
	return code, nil
}

func cmdPrune(args []string) error {
	fs := flag.NewFlagSet("prune", flag.ExitOnError)
	pl := fs.String("place", "", "docker|apple")
	sweep := fs.String("sweep", "", "also delete the dev tailnet devices of this run id (a --keep tailscale run)")
	fs.Parse(args)
	p, err := pick(*pl)
	if err != nil {
		return err
	}
	n, err := p.Prune(context.Background(), "")
	if err != nil {
		return err
	}
	fmt.Println("pruned", n)
	if *sweep != "" {
		dev, err := guardDevTailnet(context.Background())
		if err != nil {
			return err
		}
		if left, err := dev.sweepDevices(*sweep); err != nil || left > 0 {
			return fmt.Errorf("devices left %d: %v", left, err)
		}
	}
	return nil
}
