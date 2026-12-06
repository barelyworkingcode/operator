// Package sweep removes the containers, volumes and images this node's op made and no longer uses.
// It acts only on what carries the op label and this node's id; everything else is reported, never removed.
package sweep

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/projecthost"
)

type Options struct {
	StateDir  string
	NodeID    string
	OlderThan time.Duration
	DryRun    bool
	Now       func() time.Time
}

// Why an item was kept.
const (
	NotOp     = "not_op"
	OtherNode = "other_node"
	NoNode    = "no_node"
	HostRow   = "host_row"
	Running   = "running"
	Young     = "young"
	InUse     = "in_use"
	Newest    = "newest"
	Failed    = "failed"
)

type Item struct {
	Kind   string    `json:"kind"`
	Name   string    `json:"name"`
	ID     string    `json:"id,omitempty"`
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at,omitempty"`
}

type Result struct {
	DryRun     bool     `json:"dry_run"`
	OlderThan  string   `json:"older_than"`
	Runtime    string   `json:"runtime"`
	Containers []Item   `json:"containers"`
	Volumes    []Item   `json:"volumes"`
	Images     []Item   `json:"images"`
	Kept       []Item   `json:"kept"`
	Skipped    []string `json:"skipped,omitempty"`
}

// Removed is how many items the run removed, or would remove when it is dry.
func (r Result) Removed() int { return len(r.Containers) + len(r.Volumes) + len(r.Images) }

type run struct {
	rt  container.Runtime
	inv container.Inventory
	o   Options
	cut time.Time
	res Result

	rows    map[string]bool   // container names a hosts.json row holds
	records map[string]string // volume name -> HostRow, for the volumes hosts.json names
	gone    map[string]bool   // containers this run removed, or would remove
	all     []container.Held
}

// Run sweeps the node's own op resources: containers, then volumes, then images, so a removed
// container frees its volumes and image in the same run. It holds the launch lock throughout.
func Run(ctx context.Context, rt container.Runtime, inv container.Inventory, o Options) (Result, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.NodeID == "" {
		return Result{}, errors.New("sweep needs the node id")
	}
	if err := rt.Check(ctx); err != nil {
		return Result{}, err
	}
	unlock, err := projecthost.Lock(ctx, o.StateDir)
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	r := &run{rt: rt, inv: inv, o: o, cut: o.Now().Add(-o.OlderThan), gone: map[string]bool{}}
	r.res = Result{
		DryRun: o.DryRun, OlderThan: o.OlderThan.String(), Runtime: rt.Name(),
		Containers: []Item{}, Volumes: []Item{}, Images: []Item{}, Kept: []Item{},
	}
	if err := r.loadRecords(); err != nil {
		return Result{}, err
	}
	if r.all, err = inv.Containers(ctx, ""); err != nil {
		return Result{}, err
	}
	r.containers(ctx)
	if err := r.volumes(ctx); err != nil {
		return Result{}, err
	}
	if err := r.images(ctx); err != nil {
		return Result{}, err
	}
	return r.res, nil
}

func (r *run) loadRecords() error {
	file, err := hosts.Load(r.o.StateDir)
	if err != nil {
		return fmt.Errorf("read hosts.json: %w", err)
	}
	r.rows, r.records = map[string]bool{}, map[string]string{}
	hold := func(reason string, names ...string) {
		for _, n := range names {
			if n != "" {
				r.records[n] = reason
			}
		}
	}
	for _, h := range file.Hosts {
		c := h.Container
		if h.Kind != hosts.KindContainer || c == nil {
			continue
		}
		r.rows[h.Name] = true
		hold(HostRow, c.Volume, c.NodeVolume)
	}
	return nil
}

// opLabels are the labels op sets on a container itself. The recipe and built labels are left out: an
// engine copies them from the image into every container made from it.
var opLabels = []string{container.ProjectLabel, container.TopicLabel, container.NodeIDLabel}

func hasAny(labels map[string]string, keys ...string) bool {
	for _, k := range keys {
		if _, ok := labels[k]; ok {
			return true
		}
	}
	return false
}

func isOpContainer(labels map[string]string) bool { return hasAny(labels, opLabels...) }

func isOpVolume(labels map[string]string) bool {
	return labels[container.VolumeLabelKey] == container.VolumeLabelValue
}

func isOpImage(labels map[string]string) bool {
	return hasAny(labels, container.RecipeLabel, container.BuiltLabel, container.TemplateLabel, container.BuiltByLabel)
}

// owner says whether labels name this node: "" for its own, else the reason to keep.
func (r *run) owner(labels map[string]string, key string) string {
	switch id := labels[key]; {
	case id == "":
		return NoNode
	case id != r.o.NodeID:
		return OtherNode
	}
	return ""
}

func (r *run) keep(kind, name, reason string, at time.Time) {
	r.res.Kept = append(r.res.Kept, Item{Kind: kind, Name: name, Reason: reason, At: at})
}

func (r *run) containers(ctx context.Context) {
	for _, c := range r.all {
		switch {
		case !isOpContainer(c.Labels):
			r.keep("container", c.Name, NotOp, c.FinishedAt)
			continue
		case r.owner(c.Labels, container.NodeIDLabel) != "":
			r.keep("container", c.Name, r.owner(c.Labels, container.NodeIDLabel), c.FinishedAt)
			continue
		case c.State != "exited":
			r.keep("container", c.Name, Running, c.FinishedAt)
			continue
		case c.FinishedAt.After(r.cut):
			r.keep("container", c.Name, Young, c.FinishedAt)
			continue
		case r.rows[c.Name]:
			r.keep("container", c.Name, HostRow, c.FinishedAt)
			continue
		}
		if !r.o.DryRun {
			if err := r.rt.Destroy(ctx, c.Name); err != nil && !errors.Is(err, container.ErrNotFound) {
				r.keep("container", c.Name, Failed, c.FinishedAt)
				continue
			}
		}
		r.gone[c.Name] = true
		r.res.Containers = append(r.res.Containers, Item{Kind: "container", Name: c.Name, At: c.FinishedAt})
	}
}

func (r *run) volumes(ctx context.Context) error {
	vols, err := r.inv.Volumes(ctx)
	if err != nil {
		return err
	}
	used := map[string]bool{}
	for _, c := range r.all {
		if r.gone[c.Name] {
			continue
		}
		for _, v := range c.Mounts {
			used[v] = true
		}
	}
	for _, v := range vols {
		owner := r.owner(v.Labels, container.NodeIDLabel)
		switch {
		case !isOpVolume(v.Labels):
			r.keep("volume", v.Name, NotOp, v.CreatedAt)
			continue
		// Legacy op-* volumes created before node-id labelling fall through to host_row/in_use/young.
		case owner != "" && !(owner == NoNode && strings.HasPrefix(v.Name, "op-")):
			r.keep("volume", v.Name, owner, v.CreatedAt)
			continue
		case r.records[v.Name] != "":
			r.keep("volume", v.Name, r.records[v.Name], v.CreatedAt)
			continue
		case used[v.Name]:
			r.keep("volume", v.Name, InUse, v.CreatedAt)
			continue
		case v.CreatedAt.After(r.cut):
			r.keep("volume", v.Name, Young, v.CreatedAt)
			continue
		}
		if !r.o.DryRun {
			if err := r.rt.RemoveVolume(ctx, v.Name); err != nil && !errors.Is(err, container.ErrNotFound) {
				r.keep("volume", v.Name, Failed, v.CreatedAt)
				continue
			}
		}
		r.res.Volumes = append(r.res.Volumes, Item{Kind: "volume", Name: v.Name, At: v.CreatedAt})
	}
	return nil
}

func (r *run) images(ctx context.Context) error {
	imgs, err := r.inv.Images(ctx)
	if err != nil {
		return err
	}
	var ours []container.HeldImage
	for _, im := range imgs {
		switch {
		case !isOpImage(im.Labels):
			r.keep("image", imageName(im), NotOp, time.Time{})
		case r.owner(im.Labels, container.BuiltByLabel) != "":
			r.keep("image", imageName(im), r.owner(im.Labels, container.BuiltByLabel), builtAt(im))
		case im.Labels[container.TemplateLabel] == "":
			r.keep("image", imageName(im), NotOp, builtAt(im))
		default:
			ours = append(ours, im)
		}
	}
	byTemplate := map[string][]container.HeldImage{}
	for _, im := range ours {
		t := im.Labels[container.TemplateLabel]
		byTemplate[t] = append(byTemplate[t], im)
	}
	names := make([]string, 0, len(byTemplate))
	for t := range byTemplate {
		names = append(names, t)
	}
	sort.Strings(names)
	for _, t := range names {
		list := byTemplate[t]
		sort.Slice(list, func(i, j int) bool {
			bi, bj := list[i].Labels[container.BuiltLabel], list[j].Labels[container.BuiltLabel]
			if bi != bj {
				return bi > bj
			}
			return list[i].ID > list[j].ID
		})
		for i, im := range list {
			r.image(ctx, im, i < KeepImages)
		}
	}
	return nil
}

// KeepImages is how many images of a template the sweep and the build keep: the current and the previous.
const KeepImages = 2

func (r *run) image(ctx context.Context, im container.HeldImage, newest bool) {
	item := Item{Kind: "image", Name: imageName(im), ID: im.ID, At: builtAt(im)}
	if newest {
		item.Reason = Newest
		r.res.Kept = append(r.res.Kept, item)
		return
	}
	if r.imageUsed(im) {
		item.Reason = InUse
		r.res.Kept = append(r.res.Kept, item)
		return
	}
	if !r.o.DryRun {
		if err := r.inv.RemoveImageID(ctx, im.ID); err != nil && !errors.Is(err, container.ErrNotFound) {
			item.Reason = Failed
			if msg := strings.ToLower(err.Error()); strings.Contains(msg, "being used") || strings.Contains(msg, "in use") {
				item.Reason = InUse
			}
			r.res.Kept = append(r.res.Kept, item)
			return
		}
	}
	r.res.Images = append(r.res.Images, item)
}

func (r *run) imageUsed(im container.HeldImage) bool {
	for _, c := range r.all {
		if r.gone[c.Name] {
			continue
		}
		if c.Image == im.ID || strings.HasPrefix(im.ID, "sha256:"+c.Image) && c.Image != "" {
			return true
		}
		for _, ref := range im.Refs {
			if c.Image == ref {
				return true
			}
		}
	}
	return false
}

func imageName(im container.HeldImage) string {
	if len(im.Refs) > 0 {
		return im.Refs[0]
	}
	return im.ID
}

func builtAt(im container.HeldImage) time.Time {
	t, _ := time.Parse(time.RFC3339, im.Labels[container.BuiltLabel])
	return t
}
