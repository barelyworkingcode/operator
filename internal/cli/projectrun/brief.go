package projectrun

import (
	"fmt"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/protocol"
)

// admitText fails early when the container's node would refuse the first message. The node still
// enforces the rule on send; this keeps a refused brief from leaving a session behind.
func admitText(conn *client.Conn, host string) error {
	switch role := conn.Hello.Caller.Role; role {
	case protocol.RoleChief, protocol.RoleOperator:
		return nil
	default:
		return &base.Error{
			Message: fmt.Sprintf("host %q rates this caller %s: only the operator or a chief may brief a session", host, role),
			Hint:    "run: op help project launch", Code: base.CodeForbidden,
		}
	}
}
