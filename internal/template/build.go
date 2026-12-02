package template

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/container"
)

func BuildLogPath(stateDir, name string) string {
	return filepath.Join(Dir(stateDir), name+".build.log")
}

type Built struct {
	Revision, Image, Containerfile, Log string
}

// BuildError keeps the build log's path so the caller can name it.
type BuildError struct {
	Log string
	Err error
}

func (e *BuildError) Error() string {
	return fmt.Sprintf("build failed: %v (full output: %s)", e.Err, e.Log)
}
func (e *BuildError) Unwrap() error { return e.Err }

// lockedWriter keeps the runtime's stdout and stderr copies from interleaving mid-write.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// opFile is the name of the op build in the build context. The Containerfile copies it by name,
// so the revision, which hashes the Containerfile text, never sees the binary's bytes.
const opFile = "op"

func copyOp(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("open the op build for the image: %w", err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return fmt.Errorf("create build context: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return fmt.Errorf("copy %s into the build context: %w", src, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("copy %s into the build context: %w", src, err)
	}
	return os.Chmod(dst, 0o755)
}

// Build regenerates the Containerfile, so a hand edit never builds stale, and
// builds it from a context folder that holds only the op build. The build log gets all output; live,
// when set, gets a copy.
func Build(ctx context.Context, rt container.Runtime, stateDir string, t Template, opPath string, live io.Writer, now func() time.Time) (Built, error) {
	return build(ctx, rt, stateDir, t, opPath, live, now, false)
}

// BuildNoCache is Build with every layer built again, so an unchanged recipe still yields a fresh image.
func BuildNoCache(ctx context.Context, rt container.Runtime, stateDir string, t Template, opPath string, live io.Writer, now func() time.Time) (Built, error) {
	return build(ctx, rt, stateDir, t, opPath, live, now, true)
}

func build(ctx context.Context, rt container.Runtime, stateDir string, t Template, opPath string, live io.Writer, now func() time.Time, noCache bool) (Built, error) {
	if err := rt.Check(ctx); err != nil {
		return Built{}, err
	}
	arch, err := rt.Arch(ctx)
	if err != nil {
		return Built{}, err
	}
	cf, err := Containerfile(stateDir, t, arch)
	if err != nil {
		return Built{}, err
	}
	if err := os.MkdirAll(Dir(stateDir), dirMode); err != nil {
		return Built{}, fmt.Errorf("create %s: %w", Dir(stateDir), err)
	}
	res := Built{
		Revision: Revision(t, cf), Containerfile: ContainerfilePath(stateDir, t.Name),
		Log: BuildLogPath(stateDir, t.Name),
	}
	res.Image = Image(t.Name, res.Revision)
	if err := atomicfile.Write(res.Containerfile, []byte(cf), fileMode); err != nil {
		return Built{}, err
	}
	logf, err := os.OpenFile(res.Log, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, fileMode)
	if err != nil {
		return Built{}, fmt.Errorf("open build log: %w", err)
	}
	defer logf.Close()
	if err := logf.Chmod(fileMode); err != nil {
		return Built{}, fmt.Errorf("open build log: %w", err)
	}
	var out io.Writer = logf
	if live != nil {
		out = io.MultiWriter(logf, live)
	}
	empty, err := os.MkdirTemp("", "op-build-")
	if err != nil {
		return Built{}, fmt.Errorf("create build context: %w", err)
	}
	defer os.RemoveAll(empty)
	if err := copyOp(opPath, filepath.Join(empty, opFile)); err != nil {
		return Built{}, err
	}
	nodeID, err := authz.NodeID(stateDir)
	if err != nil {
		return Built{}, err
	}
	err = rt.Build(ctx, container.BuildSpec{
		ContextDir: empty, File: res.Containerfile, Tag: res.Image,
		Labels: map[string]string{
			container.RecipeLabel: Recipe(t), container.BuiltLabel: now().UTC().Format(time.RFC3339),
			container.BuiltByLabel: nodeID, container.TemplateLabel: t.Name,
		},
		Output: &lockedWriter{w: out}, NoCache: noCache,
	})
	if err != nil {
		return Built{}, &BuildError{Log: res.Log, Err: err}
	}
	return res, nil
}
