package link

import (
	"context"

	"barelyworkingcode/operator/internal/cli/base"
)

// AllowSensitive asks this machine's node for the owner's Allow before a sensitive verb acts. The owner (a
// login or the page) is allowed at once; the chief waits for the owner's answer, and a no is exit 13. command
// is the op command line the owner's card shows.
func AllowSensitive(deps base.Deps, c base.Call, command string) error {
	conn, err := ConnectLocal(context.Background(), deps, c.Trace)
	if err != nil {
		return err
	}
	defer conn.Close()
	var out struct{}
	return AskedCall(conn, "owner.allow", map[string]string{"command": command}, &out)
}
