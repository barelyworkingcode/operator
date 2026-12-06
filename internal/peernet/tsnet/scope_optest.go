//go:build optest && !ts_omit_peerapiserver

package tsnet

import (
	"os"
	"strings"

	"barelyworkingcode/operator/internal/peernet"
)

// filterPeers scopes a tailscale optest lane to its own fixture devices when OPTEST_PEER_PREFIX is set.
func filterPeers(peers []peernet.Peer) []peernet.Peer {
	prefix := os.Getenv("OPTEST_PEER_PREFIX")
	if prefix == "" {
		return peers
	}
	want := "op-" + prefix
	out := make([]peernet.Peer, 0, len(peers))
	for _, p := range peers {
		if strings.HasPrefix(p.Device, want) {
			out = append(out, p)
		}
	}
	return out
}
