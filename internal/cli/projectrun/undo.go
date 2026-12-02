package projectrun

import (
	"context"
	"errors"
	"fmt"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/vault"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
)

// Made is what one start or launch created; Undo removes exactly that.
// A host row or container that was there before is never touched.
type Made struct {
	Row, Ctr bool   // this run added the host row / created the container
	Device   string // tailnet device this run joined fresh
}

// Undo removes the container, the device and the row this run made and returns the error to report: the
// cause, with what could not be removed added to its message. The code of the cause stays. A row stays
// while its container is there, so op container rm can clean both. alwaysDestroy: the hint ends
// "--destroy --yes" even with no device (op start); false adds it only when Device is set (op project launch).
func (m Made) Undo(deps base.Deps, rt container.Runtime, host string, alwaysDestroy bool, cause error) error {
	if !m.Row && !m.Ctr && m.Device == "" {
		return cause
	}
	ctx := context.Background()
	var left []string
	if m.Ctr {
		if err := rt.Destroy(ctx, host); err != nil && !errors.Is(err, container.ErrNotFound) {
			left = append(left, fmt.Sprintf("container %s: %v", host, err))
		}
	}
	if m.Device != "" {
		if err := vault.HostDeleteDevice(ctx, deps, host, m.Device); err != nil {
			left = append(left, fmt.Sprintf("tailnet device %s: %v", m.Device, err))
		}
	}
	if m.Row && len(left) == 0 {
		if err := hosts.Remove(deps.StateDir, host); err != nil && !errors.Is(err, hosts.ErrNotFound) {
			left = append(left, fmt.Sprintf("host row %s: %v", host, err))
		}
	}
	if len(left) == 0 {
		return cause
	}
	hint := "remove it with: op container rm " + host
	if alwaysDestroy || m.Device != "" {
		hint += " --destroy --yes"
	}
	note := fmt.Sprintf("; could not remove: %s", left[0])
	var be *base.Error
	if errors.As(cause, &be) {
		return &base.Error{Message: be.Message + note, Hint: hint, Code: be.Code}
	}
	return base.Failed(hint, "%v%s", cause, note)
}
