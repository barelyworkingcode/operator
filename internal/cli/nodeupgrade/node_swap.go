package nodeupgrade

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"context"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"time"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/transport"
)

const (
	// upgradeReconnect is how long the CLI waits for a node to answer after the swap: the node's
	// own window plus its start, its kill and its rollback.
	upgradeReconnect = 90 * time.Second
	upgradeRetry     = 200 * time.Millisecond
	pollAttempt      = 10 * time.Second // one status poll of a node that may not answer
)

// silentSwap is the error of a node that said nothing, and whose record did not show, within upgradeReconnect.
func silentSwap(host string) *base.Error {
	return base.Failed("run: op ps "+host+"; read ~/.op/node/upgrade.json and err.log on that machine",
		"node %q did not report the outcome of the upgrade within %s; the files may have been swapped", host, upgradeReconnect)
}

// awaitSwap reads the stream of node.restart for the swap id. sent reports when the
// request is fully written (nil for a request with nothing to wait for); once it has, the record under
// id is polled too, and its arrival ends the wait with id. With no id, no error and no refusal the node
// closed the stream first; sendErr says why the request could not be written. The polling has its
// own window, upgradeReconnect from the end of the request; silent is true when it ran out.
func awaitSwap(ctx context.Context, deps base.Deps, host, trace, id string, stream *client.ByteStream, sent <-chan error) (swapID string, refused *protocol.Error, sendErr error, silent bool) {
	type outcome struct {
		id      string
		refused *protocol.Error
	}
	res := make(chan outcome, 1)
	go func() {
		for fr := range stream.Frames() {
			switch fr.Type {
			case protocol.TypeControl:
				var ph node.UpgradePhase
				if json.Unmarshal(fr.Control, &ph) == nil && ph.Phase == "swapping" {
					res <- outcome{id: ph.ID}
					return
				}
			case protocol.TypeError:
				if fr.Error == nil {
					fr.Error = &protocol.Error{}
				}
				res <- outcome{refused: fr.Error}
				return
			}
		}
		res <- outcome{}
	}()
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	recorded := make(chan struct{})
	var closed, polling bool
	var window <-chan time.Time
	for {
		select {
		case r := <-res:
			if r.id != "" || r.refused != nil {
				return r.id, r.refused, sendErr, false
			}
			// The stream ended with no word: the node may have swapped and dropped it. Once the
			// request is fully written, the record decides, until the window ends.
			res, closed = nil, true
		case err := <-sent:
			sent = nil
			if err != nil {
				sendErr = err
				if closed {
					return "", nil, sendErr, false
				}
				continue
			}
			polling = true
			window = time.After(upgradeReconnect)
			go pollRecord(pctx, deps, host, trace, id, recorded)
		case <-recorded:
			return id, nil, nil, false
		case <-window:
			return "", nil, sendErr, true
		}
		if closed && !polling && sent == nil {
			return "", nil, sendErr, false
		}
	}
}

// pollRecord closes done once a node answers node.upgrade_status with the record of id.
func pollRecord(ctx context.Context, deps base.Deps, host, trace, id string, done chan<- struct{}) {
	tick := time.NewTicker(upgradeRetry)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		// One attempt that hangs must not hold the next ones back.
		actx, cancel := context.WithTimeout(ctx, pollAttempt)
		_, conn, err := upgradeStatus(actx, deps, host, trace, id, "", "")
		if err == nil {
			closeAsync(conn)
			cancel()
			close(done)
			return
		}
		cancel()
	}
}

// awaitUpgrade reconnects until a node answers node.upgrade_status with this upgrade's record.
// The old node writes the record before the new one exits or the old one retakes the socket, but
// the new node can answer first, so a record of another id is not yet ours.
// The connection that answered is returned open, with the release that ends its context: the
// connection lives only as long as that context, so the caller closes it and then calls release.
// On the local node a poll that fails (a refusal, an unreachable socket) falls back to the record in
// upgrade.json with this upgrade's id; that outcome returns with no connection, so the caller checks for nil.
func awaitUpgrade(ctx context.Context, deps base.Deps, host, trace, id, from, want string) (node.UpgradeRecord, *client.Conn, func(), error) {
	ctx, cancel := context.WithTimeout(ctx, upgradeReconnect)
	tick := time.NewTicker(upgradeRetry)
	defer tick.Stop()
	var last error
	var refused *protocol.Error
	for {
		rec, conn, err := upgradeStatus(ctx, deps, host, trace, id, from, want)
		if err == nil {
			return rec, conn, cancel, nil
		}
		var perr *protocol.Error
		refused = nil
		if errors.As(err, &perr) && perr.Code == protocol.CodeForbidden {
			refused = perr
		}
		last = err
		if host == hosts.Local {
			// The new node rates a caller whose session the upgrade ended as a worker and refuses
			// the status poll. The old node wrote the outcome to disk before it left.
			if rec, rerr := node.ReadUpgrade(deps.StateDir); rerr == nil && rec.ID == id {
				return rec, nil, cancel, nil
			}
		}
		select {
		case <-ctx.Done():
			cancel()
			if refused != nil {
				return node.UpgradeRecord{}, nil, nil, base.Failed("run: op ps "+host+"; read ~/.op/node/upgrade.json on that machine for the outcome",
					"node %q refused the status of the upgrade: %s", host, refused.Message)
			}
			return node.UpgradeRecord{}, nil, nil, base.Failed("run: op ps "+host+"; read ~/.op/node/upgrade.json and err.log on that machine",
				"node %q did not report the outcome of the upgrade within %s: %v", host, upgradeReconnect, last)
		case <-tick.C:
		}
	}
}

func upgradeStatus(ctx context.Context, deps base.Deps, host, trace, id, from, want string) (node.UpgradeRecord, *client.Conn, error) {
	conn, err := reconnect(ctx, deps, host, trace)
	if err != nil {
		return node.UpgradeRecord{}, nil, err
	}
	var rec node.UpgradeRecord
	if conn.Hello.Caller.Role == protocol.RoleWorker {
		// The hello already says the node refuses this call; asking would leave a refusal on the page.
		closeAsync(conn)
		return node.UpgradeRecord{}, nil, &protocol.Error{Code: protocol.CodeForbidden, Message: "the node rates this caller a worker"}
	}
	err = conn.Call(ctx, "node.upgrade_status", nil, &rec)
	var perr *protocol.Error
	if errors.As(err, &perr) && perr.Code == protocol.CodeUnknownMethod && conn.Hello.OpVersion == want {
		// A new build with no status method still answers its version: the upgrade took.
		return node.UpgradeRecord{ID: id, Outcome: node.OutcomeUpgraded, From: from, To: want}, conn, nil
	}
	if err == nil && rec.ID != id {
		err = errors.New("the node has not written this upgrade's record yet")
	}
	if err != nil {
		closeAsync(conn)
		return node.UpgradeRecord{}, nil, err
	}
	return rec, conn, nil
}

// reconnect is link.ConnectHost for after a swap. The local node is dialed and never started: the one
// that runs next is the new node, or the old one taking its socket back, and a node started here
// would hold the socket against both.
func reconnect(ctx context.Context, deps base.Deps, host, trace string) (*client.Conn, error) {
	if host != hosts.Local {
		return link.ConnectHost(ctx, deps, host, trace)
	}
	session, err := link.SessionEnv(deps)
	if err != nil {
		return nil, err
	}
	return client.ConnectAs(ctx, dialOnly{deps.StateDir}, trace, session)
}

// dialOnly is the local transport without its start of a node.
type dialOnly struct{ stateDir string }

func (dialOnly) Kind() string { return "local" }

func (dialOnly) Platform(context.Context) (transport.Platform, error) {
	return transport.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}, nil
}

func (dialOnly) Install(context.Context, io.Reader, string) (transport.Installed, error) {
	return transport.Installed{}, errors.New("dialOnly installs nothing")
}

func (d dialOnly) Dial(ctx context.Context) (io.ReadWriteCloser, error) {
	c, err := node.Dial(ctx, d.stateDir)
	if err != nil {
		return nil, err
	}
	return sockEnd{c}, nil
}

// sockEnd ends the way a pipe does: the node answers what it has read, then closes.
type sockEnd struct {
	c interface {
		io.ReadWriteCloser
		CloseWrite() error
	}
}

func (s sockEnd) Read(b []byte) (int, error)  { return s.c.Read(b) }
func (s sockEnd) Write(b []byte) (int, error) { return s.c.Write(b) }
func (s sockEnd) Close() error {
	_ = s.c.CloseWrite()
	_, _ = io.Copy(io.Discard, s.c)
	return s.c.Close()
}

// noSend is the sent channel of a request with nothing to write: already done.
func noSend() <-chan error {
	c := make(chan error, 1)
	c <- nil
	return c
}

// closeAsync closes a connection to a node that may be mid-swap. Over a tailnet, Close of a forwarded
// connection waits for the forwarding node to end the stream, and a peer that swapped never ends it:
// the wait would outlast every deadline here. The process ends the connection when it exits.
func closeAsync(conn *client.Conn) {
	go func() { _ = conn.Close() }()
}
