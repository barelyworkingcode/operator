package hostenv

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/projecthost"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

func HostRuntimeError(rt container.Runtime, err error) *base.Error {
	if errors.Is(err, container.ErrUnavailable) {
		return &base.Error{Message: err.Error(), Hint: UnavailableHint(rt, err), Code: base.CodeRuntimeUnavailable}
	}
	if errors.Is(err, container.ErrImageMissing) {
		return &base.Error{Message: err.Error(), Hint: "recreate it with a current image: op container rm <host>, then op container add container <host> --image <ref>", Code: base.CodeNotFound}
	}
	return base.Failed("run: op node ls", "%v", err)
}

// IsolationName is the isolation word an engine's report maps to: vm, else standard (a shared kernel).
func IsolationName(rt container.Runtime) string {
	if rt.Capabilities().Isolation == container.IsolationVM {
		return "vm"
	}
	return "standard"
}

func HostNotFound(name string) *base.Error {
	return &base.Error{Message: fmt.Sprintf("host %q: %v", name, hosts.ErrNotFound), Hint: "run: op node ls, or register a machine on the tailnet: op node add " + name, Code: base.CodeNotFound}
}

func HostLoad(deps base.Deps) (hosts.File, error) {
	if deps.StateDir == "" {
		return hosts.File{}, base.Failed("run: op help host", "cannot find the state folder: no home folder")
	}
	f, err := hosts.Load(deps.StateDir)
	var pe *protocol.Error
	if errors.As(err, &pe) {
		// A pinned node's own answer, such as waiting for its chief; its hint is the way on.
		return hosts.File{}, base.Failed(pe.Hint, "%s", pe.Message)
	}
	if err != nil {
		return hosts.File{}, base.Failed("fix "+hosts.Path(deps.StateDir)+", then run the command again", "%v", err)
	}
	return f, nil
}

// HostSetup runs the runtime check first, so a missing binary is code 5
// whatever else is wrong, then loads hosts.json.
func HostSetup(deps base.Deps, ctx context.Context, rt container.Runtime) (hosts.File, error) {
	if err := RuntimeCheck(ctx, rt); err != nil {
		return hosts.File{}, err
	}
	return HostLoad(deps)
}

// ReapProjects removes what a dead ephemeral project launch left behind (projecthost.Reconcile) and logs
// one info line per removal, naming the host and what went, never a value. Callers ignore an error
// that wraps container.ErrUnavailable.
func ReapProjects(ctx context.Context, deps base.Deps) (projecthost.Reaped, error) {
	if deps.StateDir == "" || deps.Runtimes == nil {
		return projecthost.Reaped{}, nil
	}
	reaped, err := projecthost.Reconcile(ctx, deps.StateDir, deps.Runtimes)
	if deps.Logger != nil {
		logged := func(what string, names []string) {
			for _, n := range names {
				_ = deps.Logger.Log(telemetry.Entry{Time: time.Now(), Level: "info", Msg: "reconcile removed " + what + " of host " + n,
					Op: "project.reconcile", Status: "ok", Trace: telemetry.NewTrace()})
			}
		}
		logged("container", reaped.Containers)
		logged("row", reaped.Rows)
	}
	return reaped, err
}

// HostSetupFor is HostSetup for a verb that names a host: a node or local host needs no container
// runtime, and a container host needs its own. A name with no row is host not found, with no engine probe.
func HostSetupFor(deps base.Deps, ctx context.Context, name string) (hosts.File, error) {
	f, err := HostLoad(deps)
	if err != nil {
		return hosts.File{}, err
	}
	h, ok := f.Find(name)
	if !ok {
		return hosts.File{}, HostNotFound(name)
	}
	if h.Kind == hosts.KindNode || h.Kind == hosts.KindLocal {
		return f, nil
	}
	rt, err := HostRuntime(deps, h)
	if err != nil {
		return hosts.File{}, err
	}
	if err := RuntimeCheck(ctx, rt); err != nil {
		return hosts.File{}, err
	}
	return f, nil
}

// HostFind returns a container host, or the error for an unknown, local or node one.
func HostFind(f hosts.File, name, verb string) (hosts.Host, error) {
	h, ok := f.Find(name)
	if !ok {
		return hosts.Host{}, HostNotFound(name)
	}
	if h.Kind == hosts.KindNode {
		if verb == "up" || verb == "down" {
			return hosts.Host{}, base.Usage("run: op container rm "+name+" to forget it", "host %q is a node host: up and down apply to container hosts", name)
		}
		return hosts.Host{}, base.Usage("run: op node ls", "host %q is a node host: %s applies to container hosts", name, verb)
	}
	if h.Kind != hosts.KindContainer {
		return hosts.Host{}, base.Usage("run: op node ls", "host %q is the machine itself: %s applies to container hosts", name, verb)
	}
	return h, nil
}

// HostState is "running", "stopped" or "missing" (no container of that name).
func HostState(ctx context.Context, rt container.Runtime, name string) (string, error) {
	c, err := rt.Inspect(ctx, name)
	switch {
	case err == nil:
		return c.State, nil
	case errors.Is(err, container.ErrNotFound):
		return "missing", nil
	}
	return "", HostRuntimeError(rt, err)
}

// HostOwnedState is HostState for a call that will destroy the container. It
// refuses a container op did not label as its own: a
// container with the host's name is not proof that op made it.
func HostOwnedState(ctx context.Context, rt container.Runtime, h hosts.Host) (string, error) {
	c, err := rt.Inspect(ctx, h.Name)
	switch {
	case errors.Is(err, container.ErrNotFound):
		return "missing", nil
	case err != nil:
		return "", HostRuntimeError(rt, err)
	}
	owned := c.Labels[container.NodeIDLabel] != ""
	if h.Container != nil && h.Container.Worker && h.Container.Project != "" {
		owned = owned && c.Labels[container.ProjectLabel] == h.Container.Project
	}
	if !owned {
		return "", base.Failed(fmt.Sprintf("the container was not created by op; remove it yourself with: %s, or pick another host name", rt.Advice(container.AdviceRemoveContainer, c.Name)),
			"container %s lacks op ownership labels", c.Name)
	}
	return c.State, nil
}

func MissingContainer(name string) *base.Error {
	return base.Failed("run: op container rm "+name+", then op container add again", "host %q has no container in the runtime", name)
}

// HostOwnNode hands the node volume's root-owned top folder to dev, so the node can keep its
// tailnet state there. A container made before the volume was mounted has no such folder: it
// is skipped, and the state stays on the container's own disk.
func HostOwnNode(ctx context.Context, rt container.Runtime, name string) error {
	if !rt.Capabilities().Exec {
		return nil // no exec to chown with; the image makes the node's folders dev's
	}
	var errb bytes.Buffer
	code, err := rt.Exec(ctx, name, container.ExecSpec{
		Args: []string{"sh", "-c", `[ -d "$1" ] || exit 0; chown ` + HostUser + ":" + HostUser + ` "$1" && chmod 0700 "$1"`, "sh", NodeStateTarget},
		User: "root", Stdout: &errb, Stderr: &errb,
	})
	if err != nil {
		return HostRuntimeError(rt, err)
	}
	if code != 0 {
		return base.Failed("run: op container down "+name+", then op container up "+name,
			"cannot give %s to %s in host %q (exit %d): %s", NodeStateTarget, HostUser, name, code, strings.TrimSpace(errb.String()))
	}
	return nil
}

// HostReadyTimeout bounds the wait for a started node to answer hello.
const HostReadyTimeout = 30 * time.Second

// HostConnect waits for the node of a node_main host to answer hello and keeps the connection. release ends it and stops its exec: the
// exec lives as long as the context given to Dial, so only the wait for hello carries the timeout.
func HostConnect(ctx context.Context, deps base.Deps, h hosts.Host, trace string) (*client.Conn, func(), error) {
	t, err := deps.Transports(h)
	if err != nil {
		return nil, nil, base.Failed("run: op help container up", "%v", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	timedOut := make(chan struct{})
	timer := time.AfterFunc(HostReadyTimeout, func() { close(timedOut); cancel() })
	conn, err := client.Connect(ctx, t, trace)
	if !timer.Stop() || err != nil {
		cancel()
	}
	if err != nil {
		select {
		case <-timedOut:
			return nil, nil, base.Failed("run: container logs "+h.Name, "host %q started but its node did not answer hello within %s: %v",
				h.Name, HostReadyTimeout, err)
		default:
		}
		return nil, nil, base.Failed("recreate it with a current image: op container rm <host>, then op container add container <host> --image <ref>", "host %q started but its node refused the connection: %v", h.Name, err)
	}
	return conn, cancel, nil
}

// HostNodeDown asks the node of a node_main host to end its sessions and exit, and returns how many
// sessions it ended. A node that cannot be reached or refuses is logged and counted as zero:
// the stop that follows ends the node with SIGTERM. A refusal for want of a login also warns on stderr.
func HostNodeDown(ctx context.Context, deps base.Deps, h hosts.Host, op, trace string) int {
	warn := func(err error) {
		_ = deps.Logger.Log(telemetry.Entry{
			Time: time.Now(), Level: "warn", Msg: "node.down failed; stopping the host", Op: op,
			Status: "error", Trace: trace, Error: fmt.Sprintf("host %s: %v", h.Name, err),
		})
		var perr *protocol.Error
		if errors.As(err, &perr) && perr.Code == protocol.CodeLoginNeeded {
			fmt.Fprintf(os.Stderr, "warning: host %s refused node.down because this caller has no login, so its sessions end uncounted with the container. run: op owner login\n", h.Name)
		}
	}
	t, err := deps.Transports(h)
	if err != nil {
		warn(err)
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, HostReadyTimeout)
	defer cancel()
	conn, err := client.Connect(ctx, t, trace)
	if err != nil {
		warn(err)
		return 0
	}
	defer conn.Close()
	var res node.DownResult
	if err := conn.Call(ctx, "node.down", nil, &res); err != nil {
		warn(err)
	}
	return res.SessionsStopped
}

const (
	HostWork = "/work"
	HostUser = "dev"
)

// NodeLabels is the label every container and volume this node makes carries.
func NodeLabels(deps base.Deps) (map[string]string, error) {
	id, err := authz.NodeID(deps.StateDir)
	if err != nil {
		return nil, base.Failed("check the node's authz folder in "+deps.StateDir, "%v", err)
	}
	return map[string]string{container.NodeIDLabel: id}, nil
}
