package projectrun

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	tmplcli "barelyworkingcode/operator/internal/cli/template"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/install"
	"barelyworkingcode/operator/internal/template"
	"barelyworkingcode/operator/internal/transport"
)

// BuildImage builds t's image for rt once it is known absent. It prints one line on stderr and leaves the
// build output in the template's build log. first names the caller in that line ("start" or "launch");
// other maps an error the build does not name.
func BuildImage(ctx context.Context, deps base.Deps, rt container.Runtime, t template.Template, arch, image, first string, other func(error) error) error {
	self, err := hostenv.RunningOp(deps)
	if err != nil {
		return err
	}
	opPath, err := install.FindForImage(self, transport.Platform{OS: "linux", Arch: arch})
	if err != nil {
		return base.Failed("run: scripts/build.sh", "the image needs a Linux op: %v", err)
	}
	fmt.Fprintf(os.Stderr, "building image %s for template %s (first %s of this template; log: %s)\n",
		image, t.Name, first, template.BuildLogPath(deps.StateDir, t.Name))
	_, err = template.Build(ctx, rt, deps.StateDir, t, opPath, nil, time.Now)
	var be *template.BuildError
	switch {
	case errors.Is(err, container.ErrUnavailable):
		return hostenv.HostRuntimeError(rt, err)
	case errors.As(err, &be):
		return base.Failed("read "+be.Log+", fix the software that failed, then "+"run: op template build "+t.Name, "%v", err)
	case err != nil:
		return other(err)
	}
	tmplcli.PruneOld(ctx, deps, rt, t.Name)
	return nil
}
