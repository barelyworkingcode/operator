package link

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"

	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
	"barelyworkingcode/operator/internal/state"
	"barelyworkingcode/operator/internal/telemetry"
)

// SessionTarget names a session by the host that runs it.
type SessionTarget struct{ Host, Name string }

func (t SessionTarget) String() string { return t.Host + "/" + t.Name }

// ParseSessionTarget reads "name", "local/name" or "<host>/name". It checks the form only;
// ConnectHost finds out whether the host exists.
func ParseSessionTarget(arg string) (SessionTarget, error) {
	host, name, found := strings.Cut(arg, "/")
	if !found {
		host, name = hosts.Local, arg
	}
	if host == "" {
		return SessionTarget{}, base.Usage("name a session as name, local/name or <host>/name", "%q is not a session name", arg)
	}
	if verr := session.ValidName(name); verr != nil {
		return SessionTarget{}, base.Usage(verr.Error(), "%q is not a session name", arg)
	}
	return SessionTarget{Host: host, Name: name}, nil
}

// ConnectLocal opens a connection to this machine's node; it starts none.
func ConnectLocal(ctx context.Context, deps base.Deps, trace string) (*client.Conn, error) {
	t, err := deps.Transports(hosts.Host{Name: hosts.Local, Kind: hosts.KindLocal})
	if err != nil {
		return nil, base.Failed("run: op help start", "%v", err)
	}
	session, err := SessionEnv(deps)
	if err != nil {
		return nil, err
	}
	conn, err := client.ConnectAs(ctx, t, trace, session)
	if err != nil {
		var se *node.StartError
		if errors.Is(err, node.ErrSocketTooLong) || errors.As(err, &se) {
			return nil, NodeError("run: op node up --foreground", err)
		}
		return nil, ConnectError(hosts.Local, t, err)
	}
	return conn, nil
}

type startKey struct{}

// WithStart marks a connect that may start a stopped worker host's container.
func WithStart(ctx context.Context) context.Context {
	return context.WithValue(ctx, startKey{}, true)
}

// ConnectHost opens a connection to the node of a host: an online tailnet peer of that name,
// else a container host, which must exist and run or be eligible to start.
func ConnectHost(ctx context.Context, deps base.Deps, host, trace string) (*client.Conn, error) {
	return ConnectHostVia(ctx, deps, host, trace, true)
}

// ConnectHostVia makes the name-peer step optional for non-node hosts.
// Container hosts with bound secrets use their direct carrier; node hosts always use the tailnet.
func ConnectHostVia(ctx context.Context, deps base.Deps, host, trace string, peerFirst bool) (*client.Conn, error) {
	if host == hosts.Local {
		return ConnectLocal(ctx, deps, trace)
	}
	file, loadErr := hostenv.HostLoad(deps)
	var h hosts.Host
	var found bool
	if loadErr == nil {
		h, found = file.Find(host)
	}
	if found && h.Kind == hosts.KindNode {
		conn, err := ReachNode(ctx, deps, h, trace)
		return conn, err
	}
	joined := peerFirst && found && joinedContainer(h)
	if peerFirst && !joined {
		if conn, err := ConnectPeer(ctx, deps, host, trace); conn != nil || err != nil {
			return conn, err
		}
	}
	if loadErr != nil {
		return nil, loadErr
	}
	if !found {
		return nil, hostenv.HostNotFound(host)
	}
	rt, err := hostenv.HostRuntime(deps, h)
	if err != nil {
		return nil, err
	}
	if err := hostenv.RuntimeCheck(ctx, rt); err != nil {
		return nil, err
	}
	state, err := hostenv.HostState(ctx, rt, host)
	if err != nil {
		return nil, err
	}
	switch state {
	case "missing":
		return nil, hostenv.MissingContainer(host)
	case "running":
	default:
		if state != "stopped" || h.Container == nil || !h.Container.Worker || ctx.Value(startKey{}) != true {
			return nil, base.Failed("run: op container up "+host, "host %q is not running", host)
		}
		if err := rt.Start(ctx, host); err != nil {
			return nil, hostenv.HostRuntimeError(rt, err)
		}
		if deps.Logger != nil {
			_ = deps.Logger.Log(telemetry.Entry{Time: time.Now(), Level: "info", Op: "worker.restart",
				Msg: "started worker host " + host, Status: "ok", Trace: trace})
		}
	}
	if joined {
		// Messages to a container worker go only over the tailnet through its node; exec is
		// bootstrap only. Do not add an exec message path.
		return ConnectPeerWait(ctx, deps, host, trace)
	}
	t, err := deps.Transports(h)
	if err != nil {
		return nil, base.Failed("run: op help host", "%v", err)
	}
	session, err := DirectCaller(ctx, deps, trace)
	if err != nil {
		return nil, err
	}
	conn, err := client.ConnectAs(ctx, t, trace, session)
	if err != nil {
		return nil, ConnectError(host, t, err)
	}
	return conn, nil
}

// peerRetryPause is the gap between two tries while a joined node has not yet answered as a peer.
const peerRetryPause = 500 * time.Millisecond

// joinedContainer reports a persistent container host that recorded a tailnet device id: its node is reached
// as a peer. An ephemeral host records an id too, for rm --destroy, but keeps the exec carrier.
func joinedContainer(h hosts.Host) bool {
	return h.Kind == hosts.KindContainer && h.Container != nil && h.Container.Lifetime != hosts.Ephemeral && h.Container.DeviceID != ""
}

// ConnectPeerWait is ConnectPeer for a node that has just joined: a peer that is listed but does not
// answer the forwarded hello yet is retried until it does or hostenv.HostReadyTimeout passes.
func ConnectPeerWait(ctx context.Context, deps base.Deps, host, trace string) (*client.Conn, error) {
	deadline := time.Now().Add(hostenv.HostReadyTimeout)
	for {
		conn, err := ConnectPeer(ctx, deps, host, trace)
		if conn != nil || (err != nil && !silentPeer(err)) {
			return conn, err
		}
		if time.Now().After(deadline) {
			return nil, base.Failed("run: op node ls", "host %q joined the tailnet but did not answer as a peer within %s", host, hostenv.HostReadyTimeout)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(peerRetryPause):
		}
	}
}

// silentPeer reports the forwarder's answer for a peer that is on the tailnet but has not yet
// answered the forwarded hello. A node that has just joined answers late, so it counts as a miss.
func silentPeer(err error) bool {
	var be *base.Error
	return errors.As(err, &be) && be.Code == base.CodeFailed && strings.Contains(be.Message, "does not answer")
}

// peerMiss says why no tailnet peer answered. Err holds the failure a person acts on, when there is
// one; it is nil when the node has not joined or no peer has the name.
type peerMiss struct {
	Reason string
	Err    *base.Error
}

// ConnectPeer reaches a tailnet peer through this machine's node. It returns nothing at all when
// this node has not joined or no peer has that name, and the caller goes on to hosts.json.
func ConnectPeer(ctx context.Context, deps base.Deps, host, trace string) (*client.Conn, error) {
	conn, miss, err := peerAttempt(ctx, deps, host, trace)
	switch {
	case err != nil:
		return nil, err
	case miss != nil && miss.Err != nil:
		return nil, miss.Err
	}
	return conn, nil
}

// peerAttempt dials the tailnet peer named name. A hard error is a problem of this machine's own
// node, which no other transport mends; a miss is the peer not answering.
func peerAttempt(ctx context.Context, deps base.Deps, name, trace string) (*client.Conn, *peerMiss, error) {
	if deps.StateDir == "" {
		return nil, &peerMiss{Reason: "no state folder"}, nil
	}
	if _, joined, err := mesh.LoadConfig(deps.StateDir); err != nil || !joined {
		return nil, &peerMiss{Reason: "this node has not joined a tailnet"}, nil
	}
	local, err := deps.Transports(hosts.Host{Name: hosts.Local, Kind: hosts.KindLocal})
	if err != nil {
		return nil, nil, base.Failed("run: op help start", "%v", err)
	}
	session, err := SessionEnv(deps)
	if err != nil {
		return nil, nil, err
	}
	conn, err := client.ConnectAs(ctx, client.Through(local, name, session, trace), trace, session)
	if err == nil {
		return conn, nil, nil
	}
	var lerr *client.LocalNodeError
	if errors.As(err, &lerr) {
		var se *node.StartError
		if errors.Is(lerr.Err, node.ErrSocketTooLong) || errors.As(lerr.Err, &se) {
			return nil, nil, NodeError("run: op node up --foreground", lerr.Err)
		}
		return nil, nil, ConnectError(hosts.Local, local, lerr.Err)
	}
	var perr *protocol.Error
	miss := func(reason string, e *base.Error) (*client.Conn, *peerMiss, error) {
		return nil, &peerMiss{Reason: reason, Err: e}, nil
	}
	switch {
	case errors.As(err, &perr) && perr.Code == protocol.CodeNotFound:
		return miss("no peer named "+name, nil)
	case errors.As(err, &perr) && perr.Code == protocol.CodeFailed:
		return miss(perr.Message, base.Failed(hintOr(perr.Hint, "run: op node ls"), "%s", perr.Message))
	case errors.As(err, &perr) && perr.Code == protocol.CodeCallerOutdated:
		return miss(perr.Message, base.Failed("update op on this machine", "node %q refuses this op: %s", name, perr.Message))
	case errors.Is(err, client.ErrHostOutdated):
		return miss(err.Error(), base.Failed("run on the chief: op release add <build>", "host %q runs an older op: %v", name, err))
	}
	return miss(err.Error(), base.Failed("run: op node ls", "cannot talk to the op on node %q: %v", name, err))
}

// NodeCallError maps an answer of the node to the exit code and hint a person acts on.
// A node names its sessions local/<name>; for another host the text shows <host>/<name>.
func NodeCallError(host string, err error) *base.Error {
	var perr *protocol.Error
	if !errors.As(err, &perr) {
		return base.Failed("run: op node up --foreground to see the node's own output", "%v", err)
	}
	if host == hosts.Local {
		return MapNodeError(perr, "run: op ps")
	}
	e := MapNodeError(perr, "run: op ps "+host)
	e.Message = ShowHost(host, e.Message)
	e.Hint = ShowHost(host, e.Hint)
	return e
}

// ShowHost rewrites the targets a node names local/<name> to <host>/<name>, and the host word of
// its "op tool add local" hint to the host. A "local/" inside a
// path (/usr/local/proj, ~/.local/bin) is not a target, so only one at the start of the text or
// after a space, quote, backtick or "(" is rewritten.
func ShowHost(host, text string) string {
	if host == hosts.Local {
		return text
	}
	text = toolAddHint(host, text)
	const prefix = hosts.Local + "/"
	var b strings.Builder
	for i := 0; i < len(text); {
		if strings.HasPrefix(text[i:], prefix) && (i == 0 || strings.ContainsRune(" \"'`(", rune(text[i-1]))) {
			b.WriteString(host + "/")
			i += len(prefix)
			continue
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

// toolAddHint points a node's "op tool add local" hint at the right place: with a row for the host on this machine the
// chief records the tool there, so it names the host; for a peer with no row the tool is added on the peer itself.
func toolAddHint(host, text string) string {
	const local = "op tool add " + hosts.Local + " "
	if !strings.Contains(text, local) {
		return text
	}
	if dir, err := state.Dir(); err == nil {
		if f, err := hosts.Load(dir); err == nil {
			if _, ok := f.Find(host); ok {
				return strings.ReplaceAll(text, local, "op tool add "+host+" ")
			}
		}
	}
	text = strings.ReplaceAll(text, "run: "+local, local)
	return strings.ReplaceAll(text, local, "run on "+host+": "+local)
}

func MapNodeError(perr *protocol.Error, psHint string) *base.Error {
	hint := perr.Hint
	switch perr.Code {
	case protocol.CodeNotFound:
		return &base.Error{Message: perr.Message, Hint: hintOr(hint, psHint), Code: base.CodeNotFound}
	case protocol.CodeExists:
		return &base.Error{Message: perr.Message, Hint: hintOr(hint, psHint), Code: base.CodeExists}
	case protocol.CodeSessionExited, protocol.CodeSessionDead:
		return &base.Error{Message: perr.Message, Hint: hintOr(hint, psHint), Code: base.CodeNotRunning}
	case protocol.CodeForbidden:
		return &base.Error{Message: perr.Message, Hint: hintOr(hint, "ask your operator: op ask \"…\""), Code: base.CodeForbidden}
	case protocol.CodeLoginNeeded:
		return &base.Error{Message: perr.Message, Hint: hintOr(hint, "ask the operator to run op owner login"), Code: base.CodeLoginNeeded}
	case protocol.CodeTimedOut:
		return &base.Error{Message: perr.Message, Hint: hintOr(hint, psHint), Code: base.CodeTimedOut}
	case protocol.CodeWorkerLimit:
		return &base.Error{Message: perr.Message, Hint: hint, Code: base.CodeRuntimeUnavailable, Wire: perr.Code}
	case protocol.CodeTopicElsewhere:
		return &base.Error{Message: perr.Message, Hint: hintOr(hint, psHint), Code: base.CodeNotFound, Node: perr.Node}
	case protocol.CodeSessionRunning:
		return base.Failed(hintOr(hint, psHint), "%s", perr.Message)
	case protocol.CodeBadParams:
		return base.Usage(hintOr(hint, "run: op help"), "%s", perr.Message)
	}
	return base.Failed(hintOr(hint, "run: op help"), "%s", perr.Message)
}

func hintOr(hint, fallback string) string {
	if hint == "" {
		return fallback
	}
	return hint
}

// CallNode connects, makes one call and closes.
func CallNode(deps base.Deps, host, trace, method string, params, result any) error {
	return callNode(context.Background(), deps, host, trace, method, params, result)
}

// CallNodeStarting is CallNode with WithStart.
func CallNodeStarting(deps base.Deps, host, trace, method string, params, result any) error {
	return callNode(WithStart(context.Background()), deps, host, trace, method, params, result)
}

func callNode(ctx context.Context, deps base.Deps, host, trace, method string, params, result any) error {
	conn, err := ConnectHost(ctx, deps, host, trace)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.Call(ctx, method, params, result); err != nil {
		callErr := NodeCallError(host, fmt.Errorf("%s: %w", method, err))
		if callErr.Code == base.CodeLoginNeeded && host != hosts.Local && !conn.Hello.Caller.Remote() {
			if file, loadErr := hostenv.HostLoad(deps); loadErr == nil {
				if h, found := file.Find(host); found && h.Kind == hosts.KindContainer {
					callErr.SkipLoginOffer = true
					callErr.Hint = "this container's node is reached by exec, not the tailnet, so it cannot see your login: run op container down " + host + " to end the worker, or join the tailnet with op node join"
				}
			}
		}
		return callErr
	}
	return nil
}
