package link

import (
	"barelyworkingcode/operator/internal/cli/base"

	"context"

	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/session"
)

// SessionEnv is the session this op runs in: "" for the operator at a shell.
func SessionEnv(deps base.Deps) (string, error) {
	name, _ := DepsEnv(deps, session.SessionEnv)
	if name == "" {
		return "", nil
	}
	if err := session.ValidName(name); err != nil {
		return "", base.Usage(err.Error(), "%s=%q is not a session name", session.SessionEnv, name)
	}
	return name, nil
}

// DirectCaller is the session name to send in the hello to a host reached by a direct carrier.
// The remote node does not own the caller's session and would not know its role, so the
// local node resolves the role: a session that is not a worker (operator or chief) acts as the
// operator at a shell and sends no name; a worker keeps its name, which the remote node rates against its own sessions.
func DirectCaller(ctx context.Context, deps base.Deps, trace string) (string, error) {
	name, err := SessionEnv(deps)
	if err != nil || name == "" {
		return "", err
	}
	conn, err := ConnectLocal(ctx, deps, trace)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	if conn.Hello.Caller.Role != protocol.RoleWorker {
		return "", nil
	}
	return name, nil
}
