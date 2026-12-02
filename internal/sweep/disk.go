package sweep

import (
	"context"
	"errors"

	"barelyworkingcode/operator/internal/container"
)

// Disk is the bytes this node's op containers, volumes and images hold in rt; ok is false when rt cannot measure.
func Disk(ctx context.Context, rt container.Runtime, nodeID string) (bytes int64, ok bool, err error) {
	inv, isInv := rt.(container.Inventory)
	du, isDU := rt.(container.DiskUser)
	if !isInv || !isDU {
		return 0, false, nil
	}
	if err := rt.Check(ctx); err != nil {
		if errors.Is(err, container.ErrUnavailable) {
			return 0, false, nil
		}
		return 0, false, err
	}
	held, err := du.DiskHeld(ctx)
	if err != nil {
		return 0, false, err
	}
	cs, err := inv.Containers(ctx, "")
	if err != nil {
		return 0, false, err
	}
	for _, c := range cs {
		if hasAny(c.Labels, opLabels...) && c.Labels[container.NodeIDLabel] == nodeID {
			bytes += held.Containers[c.Name]
		}
	}
	vs, err := inv.Volumes(ctx)
	if err != nil {
		return 0, false, err
	}
	for _, v := range vs {
		if v.Labels[container.VolumeLabelKey] == container.VolumeLabelValue && v.Labels[container.NodeIDLabel] == nodeID {
			bytes += held.Volumes[v.Name]
		}
	}
	ims, err := inv.Images(ctx)
	if err != nil {
		return 0, false, err
	}
	for _, im := range ims {
		if hasAny(im.Labels, container.RecipeLabel, container.BuiltLabel, container.TemplateLabel, container.BuiltByLabel) && im.Labels[container.BuiltByLabel] == nodeID {
			bytes += held.Images[im.ID]
		}
	}
	return bytes, true, nil
}
