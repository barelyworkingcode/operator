package nodemesh

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/cli/vault"

	"context"
	"fmt"

	"barelyworkingcode/operator/internal/mesh"
)

type nodeLeft struct {
	Left          bool   `json:"left"`
	Device        string `json:"device"`
	DeviceDeleted bool   `json:"device_deleted"`
}

func LeaveVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "leave",
		Summary: "take this machine's node off the tailnet and remove its tailnet state",
		Usage:   "op node leave [--json]",
		Handler: nodeLeave(deps),
	}
}

// nodeLeave asks the node to drop its tailnet state, then deletes the device record when this
// machine holds the OAuth secret. The secret is read here and goes no further than the token request.
func nodeLeave(deps base.Deps) func(base.Call) (base.Result, error) {
	return func(c base.Call) (base.Result, error) {
		cfg, _, err := mesh.LoadConfig(deps.StateDir)
		if err != nil {
			return base.Result{}, base.Failed("fix "+deps.StateDir+"/mesh.json, then run: op node leave", "%v", err)
		}
		ctx := context.Background()
		conn, err := link.ConnectLocal(ctx, deps, c.Trace)
		if err != nil {
			return base.Result{}, err
		}
		defer conn.Close()
		var res mesh.LeaveResult
		if err := link.AskedCall(conn, "mesh.leave", struct{}{}, &res); err != nil {
			return base.Result{}, err
		}
		out := nodeLeft{Left: res.Left, Device: res.Device}
		if !res.Left {
			return base.Result{Text: "this node had not joined\n", Data: out}, nil
		}
		note := ""
		switch {
		case res.DeviceID == "":
			note = "the device record stays: delete " + res.Device + " in the admin console"
		default:
			held, err := vault.SecretStored(deps, vault.OAuthSecret)
			if err != nil {
				return base.Result{}, err
			}
			if !held {
				note = "the device record stays for the controller: run op container rm --destroy, or delete it in the admin console"
				break
			}
			if err := vault.DeleteOwnDevice(ctx, deps, cfg.APIURL, res.DeviceID); err != nil {
				note = "the device record stays: " + err.Error() + "; delete " + res.Device + " in the admin console"
				break
			}
			out.DeviceDeleted = true
		}
		text := fmt.Sprintf("left the tailnet as %s", res.Device)
		if out.DeviceDeleted {
			text += "; the device record is deleted\n"
		} else {
			text += "; " + note + "\n"
		}
		return base.Result{Text: text, Data: out}, nil
	}
}
