package link

import (
	"barelyworkingcode/operator/internal/cli/base"
)

// AllowSensitive asks this machine's node for the owner's Allow before a sensitive verb acts. The owner (a
// login or the page) is allowed at once; the chief waits for the owner's answer, and a no is exit 13. command
// is the op command line the owner's card shows.
func AllowSensitive(deps base.Deps, c base.Call, command string) error {
	return AskedLocal(deps, c, "owner.allow", map[string]string{"command": command}, &struct{}{})
}
