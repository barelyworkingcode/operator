package link

import (
	"errors"
	"fmt"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/node"
	"runtime"
)

// NodeError maps an error of the node package to the exit code and hint a person acts on.
func NodeError(hint string, err error) *base.Error {
	var se *node.StartError
	switch {
	case errors.Is(err, node.ErrSocketTooLong):
		return base.Failed(fmt.Sprintf("the node socket must be at most %d bytes on %s; use a shorter home folder",
			node.MaxSocketPath, runtime.GOOS), "%v", err)
	case errors.As(err, &se):
		return base.Failed(se.Hint, "%s", se.Message)
	}
	return base.Failed(hint, "%v", err)
}
