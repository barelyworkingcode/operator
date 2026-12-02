package cloudhv

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"barelyworkingcode/operator/internal/container"
)

var _ container.Inventory = (*Runtime)(nil)

func (r *Runtime) instances() ([]instance, error) {
	entries, err := os.ReadDir(filepath.Join(r.dir, "instances"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []instance
	for _, e := range entries {
		if inst, err := r.load(e.Name()); err == nil {
			out = append(out, inst)
		}
	}
	return out, nil
}

// Containers lists the VMs that carry the label key ("" lists all), running or not. A VM whose VMM has
// ended is settled first, so its TAP is free and it shows as exited with the time it ended.
func (r *Runtime) Containers(_ context.Context, label string) ([]container.Held, error) {
	insts, err := r.instances()
	if err != nil {
		return nil, err
	}
	var held []container.Held
	for _, inst := range insts {
		if _, ok := inst.Labels[label]; label != "" && !ok {
			continue
		}
		st := "running"
		if !r.alive(inst.Name) {
			if err := r.settle(inst.Name, false); err != nil {
				return nil, err
			}
			if inst, err = r.load(inst.Name); err != nil {
				continue
			}
			st = "exited"
		}
		held = append(held, container.Held{Name: inst.Name, Image: inst.Image, State: st, Labels: inst.Labels, FinishedAt: inst.Finished})
	}
	return held, nil
}

// Volumes: the engine holds none.
func (r *Runtime) Volumes(context.Context) ([]container.HeldVolume, error) { return nil, nil }

// Images lists every image; an image's id is its ref, and none is dangling.
func (r *Runtime) Images(context.Context) ([]container.HeldImage, error) {
	images, err := r.images()
	var held []container.HeldImage
	for _, im := range images {
		held = append(held, container.HeldImage{ID: im.Ref, Refs: []string{im.Ref}, Labels: im.Labels})
	}
	return held, err
}

func (r *Runtime) RemoveImageID(ctx context.Context, id string) error { return r.RemoveImage(ctx, id) }
