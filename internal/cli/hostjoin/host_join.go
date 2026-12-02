package hostjoin

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/vault"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/protocol"
)

const (
	hostJoinWait = 90 * time.Second
	notOnTailnet = "not on the tailnet; run op setup"
)

// HostTailnet is the tailnet part of the answer of op container up.
type HostTailnet struct {
	Device string `json:"device,omitempty"`
	Joined bool   `json:"joined"`
	Reason string `json:"reason,omitempty"`

	Fresh    bool   `json:"-"` // this call joined it
	DeviceID string `json:"-"` // the tailnet id of the device, for the container record
}

func (t HostTailnet) Text() string {
	switch {
	case !t.Joined && strings.HasPrefix(t.Reason, "not confirmed"):
		return "could not confirm that the node is on the tailnet (" + strings.TrimPrefix(t.Reason, "not confirmed: ") + "); run: op node join in the host, or op container down, then op container up\n"
	case !t.Joined:
		return notOnTailnet + "\n"
	case !t.Fresh:
		return fmt.Sprintf("on the tailnet as %s\n", t.Device)
	}
	return fmt.Sprintf("joined the tailnet as %s\n", t.Device)
}

// JoinWant is what a join must leave: the device name, the tag its key asks for, and what to run again.
type JoinWant struct {
	Name, Tag string
	Ephemeral bool
	Retry     string // the command named in hints: "op container down <h>, then op container up <h>"
	Key       string // a join key supplied by the initiating node
}

// HostJoinTailnet is the handoff (§11) for a container: it joins with a minted key and records the device id.
func HostJoinTailnet(ctx context.Context, deps base.Deps, h hosts.Host, conn *client.Conn) (HostTailnet, error) {
	want := JoinWant{
		Name: h.Name, Tag: tagFor(h), Ephemeral: h.Container.Lifetime == hosts.Ephemeral,
		Retry: "op container down " + h.Name + ", then op container up " + h.Name,
	}
	tn, err := JoinNode(ctx, deps, h.Name, want, conn)
	if tn.DeviceID != "" && h.Container.DeviceID != tn.DeviceID {
		// rm --destroy deletes the device by this id.
		if uerr := hosts.Update(deps.StateDir, h.Name, func(c *hosts.Container) { c.DeviceID = tn.DeviceID }); uerr != nil {
			return HostTailnet{}, base.Failed("check that "+hosts.Path(deps.StateDir)+" is writable; rm --destroy cannot delete a device with no recorded id, so remove the device "+tn.Device+" in the admin console, run: op container rm "+h.Name+", then add the host again",
				"host %q is on the tailnet as %s but its device id was not recorded: %v", h.Name, tn.Device, uerr)
		}
	}
	return tn, err
}

// JoinNode is the handoff (§11). Without a supplied key, it confirms an existing join or
// mints a key if mesh.json and the OAuth secret are available. A key goes to the node only
// in mesh.join on conn, the pipe's stdin. A failed tag check still returns the device ID.
func JoinNode(ctx context.Context, deps base.Deps, host string, want JoinWant, conn *client.Conn) (HostTailnet, error) {
	ephemeral := want.Ephemeral
	params := mesh.JoinParams{Name: conn.Hello.Name}
	joined := params.Name != ""
	key := want.Key
	if !joined || key != "" {
		cfg, ok, err := mesh.LoadConfig(deps.StateDir)
		if err != nil {
			return HostTailnet{}, base.Failed("fix "+deps.StateDir+"/mesh.json, then run: "+want.Retry, "%v", err)
		}
		if !ok {
			return HostTailnet{Reason: "not set up"}, nil
		}
		if key == "" {
			stored, err := vault.SecretStored(deps, vault.OAuthSecret)
			if err != nil {
				return HostTailnet{}, err
			}
			if !stored {
				return HostTailnet{Reason: "not set up"}, nil
			}
			key, err = vault.MintHostKey(ctx, deps, cfg.APIURL, want.Tag, ephemeral)
			if err != nil {
				hint := "run: op setup to check the OAuth client, then op container down " + host + " and op container up " + host
				return HostTailnet{}, hostJoinFailure(host, err, hint)
			}
		}
		params = mesh.JoinParams{
			Name: want.Name, ControlURL: cfg.ControlURL, Key: key, Tags: []string{want.Tag},
			Ephemeral: ephemeral, OwnerLogin: cfg.OwnerLogin,
		}
	}
	ctx, cancel := context.WithTimeout(ctx, hostJoinWait)
	defer cancel()
	var res mesh.JoinResult
	err := conn.Stream(ctx, "mesh.join", params, func(json.RawMessage) error { return nil }, &res)
	if err != nil {
		var perr *protocol.Error
		if errors.As(err, &perr) {
			err = errors.New(perr.Message)
		}
		msg := err.Error()
		if key != "" {
			msg = strings.ReplaceAll(msg, key, "[key]")
		}
		if key == "" {
			// A node that joined before cannot confirm now: say so, and leave the host as it is.
			return HostTailnet{Reason: "not confirmed: " + msg}, nil
		}
		hint := "check that the container reaches the control server, then run: op container down " + host + ", then op container up " + host
		return HostTailnet{}, hostJoinFailure(host, errors.New(msg), hint)
	}
	tn := HostTailnet{Device: res.Device, Joined: true, Fresh: key != "", DeviceID: res.DeviceID}
	return tn, nil
}

func hostJoinFailure(host string, err error, hint string) *base.Error {
	return base.Failed(hint, "host %q is running but did not join the tailnet: %v", host, err)
}

// tagFor is tag:op-worker for a project or worker container, whose node runs --end-with-session and never
// pulls config, and tag:op for a node host, which fills itself with config.pull.
func tagFor(h hosts.Host) string {
	if h.Container.Project != "" {
		return vault.WorkerTag
	}
	return vault.JoinTag
}
