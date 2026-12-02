package page

import (
	"bytes"
	"context"
	"encoding/json"
	"time"
)

const (
	nodesEvery    = time.Second
	nodesBackstop = 30 * time.Second
)

// Stamper is an optional Source capability. Stamp is cheap (it dials no peer) and changes when a peer appears,
// leaves or flips its online flag. "" means no tailnet.
type Stamper interface {
	Stamp(ctx context.Context) (string, error)
}

// followNodes sends the list, then the list again each time it differs, until ctx ends or send fails.
// Each `every` it asks the Stamp (when src has one) and reads Nodes only when the stamp moved;
// it reads Nodes at least every `backstop`. A read error after the first keeps the last list.
// A first-read error is returned.
func followNodes(ctx context.Context, src Source, every, backstop time.Duration, send func([]Node) error) error {
	read := func() ([]Node, []byte, error) {
		rctx, cancel := context.WithTimeout(ctx, nodesWait)
		defer cancel()
		nodes, err := src.Nodes(rctx)
		if err != nil {
			return nil, nil, err
		}
		if nodes == nil {
			nodes = []Node{}
		}
		b, err := json.Marshal(nodes)
		return nodes, b, err
	}
	nodes, last, err := read()
	if err != nil {
		return err
	}
	if err := send(nodes); err != nil {
		return nil
	}
	stamper, _ := src.(Stamper)
	var stamp string
	if stamper != nil {
		stamp, _ = stamper.Stamp(ctx)
	}
	readAt := time.Now()
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		moved := time.Since(readAt) >= backstop
		if stamper != nil {
			if s, err := stamper.Stamp(ctx); err == nil && s != stamp {
				stamp, moved = s, true
			}
		}
		if !moved {
			continue
		}
		readAt = time.Now()
		nodes, b, err := read()
		if err != nil || bytes.Equal(b, last) {
			continue
		}
		last = b
		if err := send(nodes); err != nil {
			return nil
		}
	}
}
