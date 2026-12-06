package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/cli"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/container/runtimes"
	"barelyworkingcode/operator/internal/fleet"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/peernet"
	"barelyworkingcode/operator/internal/peernet/loopnet"
	"barelyworkingcode/operator/internal/peernet/tsnet"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/state"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/transport"
)

// nudgeWait bounds the nudge after a verb: the node asks its peers within 10 s.
const nudgeWait = 15 * time.Second

func main() {
	if code, ok := vmInit(os.Args[1:]); ok {
		os.Exit(code)
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	stateDir, _ := state.Dir()
	resolve := runtimes.New()
	self := executablePath()
	local := secret.NewFileStore(stateDir)
	var deps base.Deps
	deps = base.Deps{
		Logger:     openLogger(),
		Runtimes:   resolve,
		StateDir:   stateDir,
		Stdin:      os.Stdin,
		Stdout:     stdout,
		LookupEnv:  os.LookupEnv,
		Transports: transport.NewFactory(transport.Options{Runtimes: resolve, Self: self, StateDir: stateDir, Dial: dialNode}),
		Secrets: fleet.Store(stateDir, local, func(ctx context.Context, names []string) ([]fleet.Value, error) {
			return chiefSecrets(ctx, deps, names)
		}),
		NewNet: newNet,
	}
	chiefpin.SetSource(func(ctx context.Context) (*chiefpin.Bundle, error) {
		// Ask a node that runs; reading config never starts one.
		if err := probeNode(ctx, stateDir); err != nil {
			return nil, err
		}
		conn, err := link.ConnectLocal(ctx, deps, telemetry.NewTrace())
		if err != nil {
			return nil, err
		}
		defer conn.Close()
		// The role table lets only the chief ask; a worker or lead reads this machine's files.
		if who := conn.Hello.Caller; who.Role == protocol.RoleWorker || who.Lead {
			return nil, nil
		}
		var b chiefpin.Bundle
		return &b, conn.Call(ctx, "config.get", struct{}{}, &b)
	})
	code := cli.Run(args, stdout, stderr, deps)
	if code == 0 && chiefpin.ChangedInProcess() {
		nudgePeers(deps)
	}
	return code
}

// nudgePeers asks the local node, when it runs, to tell its peers to pull. It is best effort: it prints nothing and
// a failure never fails the verb that changed the configuration.
func nudgePeers(deps base.Deps) {
	ctx, cancel := context.WithTimeout(context.Background(), nudgeWait)
	defer cancel()
	if probeNode(ctx, deps.StateDir) != nil {
		return
	}
	_ = callLocalNode(ctx, deps, "config.nudge", map[string]string{"node": ""}, nil)
}

func probeNode(ctx context.Context, stateDir string) error {
	probe, err := node.Dial(ctx, stateDir)
	if err != nil {
		return err
	}
	_ = probe.Close()
	return nil
}

// chiefSecrets reads the values of a pinned node from its copy: the node process holds it, and any other
// process asks its node.
func chiefSecrets(ctx context.Context, deps base.Deps, names []string) ([]fleet.Value, error) {
	if chiefpin.InNode() {
		return fleet.FromCopy(deps.StateDir, names)
	}
	var res struct {
		Secrets []fleet.Value `json:"secrets"`
	}
	err := callLocalNode(ctx, deps, "secret.get", map[string][]string{"names": names}, &res)
	return res.Secrets, err
}

func callLocalNode(ctx context.Context, deps base.Deps, method string, params, result any) error {
	conn, err := link.ConnectLocal(ctx, deps, telemetry.NewTrace())
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Call(ctx, method, params, result)
}

func openLogger() telemetry.Logger {
	path, err := state.EnsureLog()
	if err != nil {
		return telemetry.Unavailable(err)
	}
	return telemetry.NewJSONL(path)
}

// executablePath is "" when the running op cannot be found; a local host then fails to dial.
func executablePath() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}
	return p
}

func dialNode(ctx context.Context, stateDir string) (*net.UnixConn, error) {
	conn, err := node.Dial(ctx, stateDir)
	if errors.Is(err, node.ErrNotRunning) {
		return nil, node.NotRunning(stateDir)
	}
	return conn, err
}

func newNet(kind, loopDir string) (peernet.Network, error) {
	switch kind {
	case "", "tailscale":
		return tsnet.New(), nil
	case "loop":
		return loopnet.New(loopDir), nil
	}
	return nil, fmt.Errorf("unknown network %q", kind)
}
