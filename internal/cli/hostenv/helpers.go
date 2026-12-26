package hostenv

import (
	"context"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/tools"
)

// NodeStateTarget is where a host's node volume sits: the node keeps Tailscale's state there.
const NodeStateTarget = "/home/dev/.op/node/tailnet"

const MountForm = "host:container:ro|rw"

// AdapterHint is the flag a free tool name needs when it is recorded; claude, codex, pi and agy need none.
func AdapterHint(tool string) string {
	if t, ok := tools.Lookup(tool); ok && t.AdapterOnly {
		return " --adapter " + tool
	} else if ok {
		return ""
	}
	return " --adapter claude|codex|pi|agy|terminal"
}

// RunningOp is the local transport's answer to Install: the running op with
// symlinks resolved, which main.go found once.
func RunningOp(deps base.Deps) (string, error) {
	t, err := deps.Transports(hosts.Host{Name: hosts.Local, Kind: hosts.KindLocal})
	if err != nil {
		return "", base.Failed("run: op help node", "%v", err)
	}
	inst, err := t.Install(context.Background(), nil, "")
	if err != nil {
		return "", base.Failed("run: op help node", "%v", err)
	}
	return inst.Path, nil
}
