package link

import (
	"barelyworkingcode/operator/internal/term"
	"os"
)

// IsTerminal is true for a file that is a terminal; /dev/null and other character devices are not.
func IsTerminal(v any) bool {
	f, ok := v.(*os.File)
	return ok && f != nil && term.IsTerminal(f)
}
