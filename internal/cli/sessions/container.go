package sessions

import (
	"strings"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/peerworkers"
	"barelyworkingcode/operator/internal/session"
)

type ContainerBrief struct {
	Image   string       `json:"image,omitempty"`
	Node    string       `json:"node,omitempty"`
	Name    string       `json:"name"`
	Runtime string       `json:"runtime"`
	Mounts  []MountBrief `json:"mounts"`
}

type MountBrief = session.WorkerMount

func BriefOfRecord(r peerworkers.Record) *ContainerBrief {
	return &ContainerBrief{Name: r.Name, Image: r.Image, Node: r.Node, Runtime: r.Runtime, Mounts: r.Mounts}
}

// BriefOf returns nil for a host row with no Container block. node is the node that runs the container.
func BriefOf(h hosts.Host, node string) *ContainerBrief {
	if h.Container == nil {
		return nil
	}
	mounts := make([]MountBrief, 0, len(h.Container.Mounts))
	for _, m := range h.Container.Mounts {
		mounts = append(mounts, MountBrief{Source: m.Source, Target: m.Target, ReadOnly: m.Mode == "ro"})
	}
	return &ContainerBrief{Name: h.Name, Node: node, Runtime: h.Container.RuntimeName(), Mounts: mounts}
}

// MountsText formats the ordered mounts for the worker start log.
func MountsText(mounts []MountBrief) string {
	parts := make([]string, 0, len(mounts))
	for _, m := range mounts {
		mode := "rw"
		if m.ReadOnly {
			mode = "ro"
		}
		parts = append(parts, m.Source+":"+m.Target+":"+mode)
	}
	return strings.Join(parts, ",")
}
