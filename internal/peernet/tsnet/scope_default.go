//go:build !optest || ts_omit_peerapiserver

package tsnet

import "barelyworkingcode/operator/internal/peernet"

func filterPeers(peers []peernet.Peer) []peernet.Peer { return peers }
