package link

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/tools"
	"barelyworkingcode/operator/internal/transport"
	"context"
	"errors"
	"fmt"
	"time"
)

// ProbeQueries asks for every tool op knows.
func ProbeQueries() []protocol.ToolQuery {
	var queries []protocol.ToolQuery
	for _, t := range tools.Known() {
		queries = append(queries, protocol.ToolQuery{Name: t.Name})
	}
	return queries
}

// RecordFacts keeps what a probe found, stamped now.
func RecordFacts(deps base.Deps, h hosts.Host, res protocol.ProbeResult) (hosts.Facts, error) {
	facts := hosts.Facts{ProbeResult: res, ProbedAt: time.Now().UTC().Truncate(time.Second)}
	if err := hosts.SetFacts(deps.StateDir, h.Name, facts); err != nil {
		return hosts.Facts{}, base.Failed("fix "+hosts.Path(deps.StateDir)+", then run the command again", "record the facts of host %q: %v", h.Name, err)
	}
	return facts, nil
}

// ProbeConn asks the node on conn to probe.
func ProbeConn(ctx context.Context, conn *client.Conn, name string, queries []protocol.ToolQuery) (protocol.ProbeResult, error) {
	var res protocol.ProbeResult
	if err := conn.Call(ctx, "probe", protocol.ProbeParams{Tools: queries}, &res); err != nil {
		return res, base.Failed("run: op container show "+name, "host %q did not answer probe: %v", name, err)
	}
	return res, nil
}

// ProbeHost finds the host, checks that its container runs, connects and asks
// it to probe. It returns the host's transport kind.
func ProbeHost(ctx context.Context, deps base.Deps, trace, name string, queries []protocol.ToolQuery) (hosts.Host, string, protocol.ProbeResult, error) {
	h, carrier, conn, err := DialHost(ctx, deps, trace, name)
	if err != nil {
		return hosts.Host{}, "", protocol.ProbeResult{}, err
	}
	defer conn.Close()
	res, err := ProbeConn(ctx, conn, name, queries)
	if err != nil {
		return hosts.Host{}, "", res, err
	}
	return h, carrier, res, nil
}

// SetTailnet records the tailnet block of a node host; nil clears it.
func SetTailnet(deps base.Deps, host string, tn *hosts.Tailnet) error {
	err := hosts.SetNode(deps.StateDir, host, func(n *hosts.Node) { n.Tailnet = tn })
	if err != nil {
		return base.Failed("fix "+hosts.Path(deps.StateDir)+", then run the command again", "record the tailnet name of host %q: %v", host, err)
	}
	return nil
}

// DialHost checks the host is running and opens a connection to its node.
// The string is the carrier: the transport the connection used.
func DialHost(ctx context.Context, deps base.Deps, trace, name string) (hosts.Host, string, *client.Conn, error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return hosts.Host{}, "", nil, err
	}
	h, ok := file.Find(name)
	if !ok {
		return hosts.Host{}, "", nil, hostenv.HostNotFound(name)
	}
	if h.Kind == hosts.KindContainer {
		rt, err := hostenv.HostRuntime(deps, h)
		if err != nil {
			return hosts.Host{}, "", nil, err
		}
		if err := hostenv.RuntimeCheck(ctx, rt); err != nil {
			return hosts.Host{}, "", nil, err
		}
		state, err := hostenv.HostState(ctx, rt, name)
		if err != nil {
			return hosts.Host{}, "", nil, err
		}
		switch state {
		case "missing":
			return hosts.Host{}, "", nil, hostenv.MissingContainer(name)
		case "stopped":
			return hosts.Host{}, "", nil, base.Failed("run: op container up "+name, "host %q is not running", name)
		}
	}
	if h.Kind == hosts.KindNode {
		conn, err := ReachNode(ctx, deps, h, trace)
		if err != nil {
			return hosts.Host{}, "", nil, err
		}
		return h, viaTailnet, conn, nil
	}
	t, err := deps.Transports(h)
	if err != nil {
		return hosts.Host{}, "", nil, base.Failed("run: op container show "+name, "%v", err)
	}
	conn, err := client.ConnectHello(ctx, t, trace, protocol.Hello{})
	if err != nil {
		return hosts.Host{}, "", nil, ConnectError(name, t, err)
	}
	return h, t.Kind(), conn, nil
}

func ConnectError(name string, t transport.Transport, err error) *base.Error {
	upgrade := "run on the chief: op release add <build>"
	if t.Kind() == "container-exec" {
		upgrade = "recreate it with a current image: op container rm <host>, then op container add container <host> --image <ref>"
	}
	var perr *protocol.Error
	switch {
	case errors.Is(err, node.ErrSocketTooLong):
		return NodeError("", err)
	case errors.Is(err, transport.ErrNoOp):
		return &base.Error{Message: fmt.Sprintf("host %q has no op: %v", name, err), Hint: upgrade, Code: base.CodeInstallNeeded}
	case errors.Is(err, client.ErrHostOutdated):
		return &base.Error{Message: fmt.Sprintf("host %q: %v", name, err), Hint: upgrade, Code: base.CodeInstallNeeded}
	case errors.As(err, &perr) && perr.Code == protocol.CodeCallerOutdated:
		return base.Failed("update op on this machine", "host %q refuses this op: %s", name, perr.Message)
	}
	return base.Failed("run: op container shell "+name+" -- /usr/local/bin/op version", "cannot talk to the op in host %q: %v", name, err)
}
