package link

import (
	"context"
	"slices"
	"time"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
)

// OnChiefNode is true when the local node's hello lists the chief role; false when no local node answers.
func OnChiefNode(deps base.Deps, trace string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, ok := ProbeLocal(ctx, deps, trace)
	if !ok {
		return false
	}
	defer conn.Close()
	return slices.Contains(conn.Hello.Roles, protocol.NodeRoleChief)
}

type NodeLeg[T any] struct {
	Node    string
	Offline bool  // no connection
	Err     error // the call's error, other than a refusal
	Value   T     // what do returned
}

// EachNode calls do for each node row of hosts.json in file order and returns one leg per row. A node that
// refuses the caller ends the run with that refusal (exit 13); an unreadable hosts.json is returned as it is.
func EachNode[T any](ctx context.Context, deps base.Deps, trace string, do func(ctx context.Context, conn *client.Conn) (T, error)) ([]NodeLeg[T], error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return nil, err
	}
	var legs []NodeLeg[T]
	for _, h := range file.Hosts {
		if h.Kind != hosts.KindNode {
			continue
		}
		leg := NodeLeg[T]{Node: h.Name}
		conn, err := ConnectPeer(ctx, deps, h.TailnetName(), trace)
		if conn == nil || err != nil {
			leg.Offline = true
			legs = append(legs, leg)
			continue
		}
		leg.Value, err = do(ctx, conn)
		_ = conn.Close()
		if err != nil {
			be := NodeCallError(h.Name, err)
			if be.Code == base.CodeForbidden {
				return nil, be
			}
			leg.Err = be
		}
		legs = append(legs, leg)
	}
	return legs, nil
}
