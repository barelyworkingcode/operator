package place

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Docker runs boxes on the current docker, or the Colima profile optest when none answers.
type Docker struct{}

var (
	dockerBaseOnce sync.Once
	dockerBaseCmd  []string
)

// DockerBase is the docker command prefix, resolved once per process: the
// OPTEST_DOCKER_CONTEXT override, else the current docker if its daemon
// answers, else the Colima profile optest if it exists, else plain docker.
// optest's fake engine (e2e/cmd/fakeengine) is never the place: it stands in for op's engine and runs no box.
// With only the fake on PATH the prefix names a missing command, so every call fails as with no docker.
func DockerBase(ctx context.Context) []string {
	dockerBaseOnce.Do(func() {
		colima := "colima-" + "optest"
		docker := placeDocker(ctx)
		switch {
		case docker == "":
			dockerBaseCmd = []string{"docker-place-missing"}
		case os.Getenv("OPTEST_DOCKER_CONTEXT") != "":
			dockerBaseCmd = []string{docker, "--context", os.Getenv("OPTEST_DOCKER_CONTEXT")}
		case exec.CommandContext(ctx, docker, "version", "--format", "{{.Server.Version}}").Run() == nil:
			dockerBaseCmd = []string{docker}
		case exec.CommandContext(ctx, docker, "context", "inspect", colima).Run() == nil:
			dockerBaseCmd = []string{docker, "--context", colima}
		default:
			dockerBaseCmd = []string{docker}
		}
	})
	return dockerBaseCmd
}

// placeDocker is the first docker on PATH that is not the fake engine (its server version ends in -fake), or "".
func placeDocker(ctx context.Context) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		p := filepath.Join(dir, "docker")
		if fi, err := os.Stat(p); err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
			continue
		}
		out, _ := exec.CommandContext(ctx, p, "version", "--format", "{{.Server.Version}}").Output()
		if !strings.HasSuffix(strings.TrimSpace(string(out)), "-fake") {
			return p
		}
	}
	return ""
}

func (Docker) Name() string { return "docker" }

func (Docker) EnsureImage(ctx context.Context, browser, chromium bool) (string, error) {
	return ensureImage(ctx, DockerBase(ctx), []string{"build", "-q"}, browser, chromium)
}

func (Docker) Up(ctx context.Context, s Spec) (Box, error) {
	tag, err := (Docker{}).EnsureImage(ctx, s.Browser, s.Chromium)
	if err != nil {
		return nil, err
	}
	a := runArgs(s, "optest-"+s.RunID)
	if s.Browser {
		a = append(a, "--shm-size", "1g", "--memory", "4g")
	}
	a = append(a, tag, "sleep", "infinity")
	id, err := run(ctx, DockerBase(ctx), a...)
	if err != nil {
		return nil, err
	}
	return &cliBox{base: DockerBase(ctx), id: strings.TrimSpace(id), del: []string{"rm", "-f"}}, nil
}

func (Docker) Prune(ctx context.Context, runID string) (int, error) {
	return prune(ctx, DockerBase(ctx), []string{"ps", "-aq"}, []string{"rm", "-f"}, runID)
}

func (Docker) ImageSize(ctx context.Context, tag string) (int64, error) {
	out, err := run(ctx, DockerBase(ctx), "image", "inspect", "-f", "{{.Size}}", tag)
	if err != nil {
		return 0, err
	}
	return strconv.ParseInt(out, 10, 64)
}
