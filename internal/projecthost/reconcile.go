package projecthost

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
)

// Reaped is what one Reconcile removed: host rows, and containers (by name).
type Reaped struct{ Rows, Containers []string }

// Reconcile removes stale project host rows and stopped ephemeral containers. It acts only on
// hosts.json rows for ephemeral project hosts and workers, inspecting the container named by each row:
//
//	missing                          drop the row; keep a worker row with a device id
//	other project label, or none     leave the container, drop the row
//	stopped ephemeral               destroy the container, drop the row
//	stopped worker                  leave both
//	running (or any live state)      leave both
//
// It does nothing while a launch holds the launch lock. It returns an error wrapping
// container.ErrUnavailable when the runtime does not answer; callers ignore that one. A row that fails does
// not stop the others: the errors of all failed rows come back joined.
func Reconcile(ctx context.Context, stateDir string, rts container.Resolver) (Reaped, error) {
	var out Reaped
	file, err := hosts.Load(stateDir)
	if err != nil {
		return out, err
	}
	if !slices.ContainsFunc(file.Hosts, reconcileRow) {
		return out, nil
	}
	unlock, ok := TryLock(stateDir)
	if !ok {
		return out, nil
	}
	defer unlock()
	// A launch that finished between the load above and the lock may have written a row; read again.
	if file, err = hosts.Load(stateDir); err != nil {
		return out, err
	}
	var errs []error
	for _, h := range file.Hosts {
		if !reconcileRow(h) {
			continue
		}
		if err := reapRow(ctx, stateDir, rts, h, &out); err != nil {
			errs = append(errs, err)
		}
	}
	return out, errors.Join(errs...)
}

func reconcileRow(h hosts.Host) bool {
	return h.Kind == hosts.KindContainer && h.Container != nil && h.Container.Project != "" &&
		(h.Container.Worker || h.Container.Lifetime == hosts.Ephemeral)
}

func reapRow(ctx context.Context, stateDir string, rts container.Resolver, h hosts.Host, out *Reaped) error {
	rt, err := rts(h.Container.RuntimeName())
	if err != nil {
		return fmt.Errorf("host %s: %w", h.Name, err)
	}
	c, err := rt.Inspect(ctx, h.Name)
	switch {
	case errors.Is(err, container.ErrNotFound):
		if h.Container.Worker && h.Container.DeviceID != "" {
			return nil // the row is the only record of the tailnet device: a relaunch or container rm deletes both
		}
	case err != nil:
		return fmt.Errorf("host %s: %w", h.Name, err)
	case c.Labels[container.ProjectLabel] != h.Container.Project:
		// Not the container this launch made: leave it alone, drop the stale row.
	case c.State == "stopped" && !h.Container.Worker:
		if err := rt.Destroy(ctx, h.Name); err != nil && !errors.Is(err, container.ErrNotFound) {
			return fmt.Errorf("host %s: %w", h.Name, err)
		}
		out.Containers = append(out.Containers, h.Name)
	default:
		return nil
	}
	if err := hosts.Remove(stateDir, h.Name); err != nil && !errors.Is(err, hosts.ErrNotFound) {
		return fmt.Errorf("host %s: %w", h.Name, err)
	}
	out.Rows = append(out.Rows, h.Name)
	return nil
}
