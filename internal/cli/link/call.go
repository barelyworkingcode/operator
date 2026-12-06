package link

import (
	"barelyworkingcode/operator/internal/cli/base"

	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/mesh"
	"barelyworkingcode/operator/internal/owner"
	"barelyworkingcode/operator/internal/protocol"
)

const LsTimeout = 30 * time.Second

// AskedCall calls a method the node may hold for the owner's answer. The node's event names the ask; it goes
// to stderr, so stdout stays the verb's own output.
func AskedCall(conn *client.Conn, method string, params, out any) error {
	onEvent := func(ev json.RawMessage) error {
		var e struct {
			Ask *owner.Ask `json:"ask"`
		}
		if json.Unmarshal(ev, &e) == nil && e.Ask != nil {
			fmt.Fprintf(os.Stderr, "asked the owner: %s %s\n", e.Ask.ID, e.Ask.Command)
		}
		return nil
	}
	if err := conn.Stream(context.Background(), method, params, onEvent, out); err != nil {
		return NodeCallError(hosts.Local, err)
	}
	return nil
}

// AskedLocal connects to the local node and runs AskedCall.
func AskedLocal(deps base.Deps, c base.Call, method string, params, out any) error {
	conn, err := ConnectLocal(context.Background(), deps, c.Trace)
	if err != nil {
		return err
	}
	defer conn.Close()
	return AskedCall(conn, method, params, out)
}

func CallLocal(deps base.Deps, c base.Call, method string, params, res any) error {
	conn, err := ConnectLocal(context.Background(), deps, c.Trace)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.Call(context.Background(), method, params, res); err != nil {
		return NodeCallError(hosts.Local, fmt.Errorf("%s: %w", method, err))
	}
	return nil
}

// CallPeer connects to a named tailnet peer, makes one call, and closes.
func CallPeer(deps base.Deps, host, trace, method string, params, res any) error {
	conn, err := ConnectPeerNamed(context.Background(), deps, host, trace)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.Call(context.Background(), method, params, res); err != nil {
		return NodeCallError(host, fmt.Errorf("%s: %w", method, err))
	}
	return nil
}

func AskPeers(ctx context.Context, deps base.Deps, trace string) (mesh.PeersResult, error) {
	var res mesh.PeersResult
	conn, err := ConnectLocal(ctx, deps, trace)
	if err != nil {
		return res, err
	}
	defer conn.Close()
	if conn.Hello.Caller.Role == protocol.RoleWorker {
		// A worker may not list peers; the hello says so, and asking would leave a refusal on the page.
		return res, &protocol.Error{Code: protocol.CodeForbidden, Message: "a worker may not list peers"}
	}
	err = conn.Call(ctx, "mesh.peers", struct{}{}, &res)
	return res, err
}
