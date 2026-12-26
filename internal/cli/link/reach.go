package link

import (
	"context"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
)

// viaTailnet names the transport every connection to a host uses.
const viaTailnet = "tailnet"

// ReachNode dials a node host's tailnet name.
func ReachNode(ctx context.Context, deps base.Deps, h hosts.Host, trace string) (*client.Conn, error) {
	conn, miss, err := peerAttempt(ctx, deps, h.TailnetName(), trace)
	switch {
	case err != nil:
		return nil, err
	case miss != nil:
		e := base.Failed("run: op node ls", "cannot reach %s on the tailnet: %s", h.Name, miss.Reason)
		e.Silent = miss.Silent
		return nil, e
	}
	return conn, nil
}
