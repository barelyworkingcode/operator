package fleet

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
)

// maxProbeTools is how many tools one serve.Probe call takes.
const maxProbeTools = 16

// ToolVersions returns the tools that are present, with the version serve.Probe finds; a tool that is not
// present is left out. tools are the queries (name and path).
func ToolVersions(ctx context.Context, tools []protocol.ToolQuery) []protocol.NodeTool {
	out := []protocol.NodeTool{}
	for chunk := range slices.Chunk(tools, maxProbeTools) {
		raw, err := json.Marshal(protocol.ProbeParams{Tools: chunk})
		if err != nil {
			continue
		}
		v, err := serve.Probe(ctx, serve.Request{Params: raw})
		if err != nil {
			continue
		}
		res, ok := v.(protocol.ProbeResult)
		if !ok {
			continue
		}
		for _, t := range res.Tools {
			if t.Present {
				out = append(out, protocol.NodeTool{Name: t.Name, Version: t.Version, Path: t.Path})
			}
		}
	}
	return out
}

// recordFacts keeps the facts a node sent in config.pull, under its device without the op- prefix.
func (s *Service) recordFacts(device string, f protocol.NodeFacts) {
	node := callerNode(device)
	if node == "" {
		return
	}
	f.ReportedAt = s.o.Now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.facts == nil {
		s.facts = map[string]protocol.NodeFacts{}
	}
	s.facts[node] = f
}

type factsNode struct {
	Node string `json:"node"`
	protocol.NodeFacts
}

// factsList is config.facts: what each pulling node last reported, by node name.
func (s *Service) factsList(_ context.Context, req serve.Request) (any, error) {
	if err := s.pinnedPipe(req); err != nil {
		return nil, err
	}
	s.mu.Lock()
	nodes := make([]factsNode, 0, len(s.facts))
	for n, f := range s.facts {
		nodes = append(nodes, factsNode{Node: n, NodeFacts: f})
	}
	s.mu.Unlock()
	slices.SortFunc(nodes, func(a, b factsNode) int { return strings.Compare(a.Node, b.Node) })
	return map[string]any{"nodes": nodes}, nil
}

// callerNode is a calling device's node name: the device without the op- prefix.
func callerNode(device string) string { return strings.TrimPrefix(device, mesh.DevicePrefix) }
