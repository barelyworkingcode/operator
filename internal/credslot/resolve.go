package credslot

import (
	"context"
	"errors"
	"time"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/secret"
)

const callTimeout = 20 * time.Second

// Dialer opens an operator connection to a named peer; *mesh.Service satisfies it.
type Dialer interface {
	DialPeer(ctx context.Context, name string) (*client.Conn, error)
}

// Resolver finds the values of slot names: this node's own store when it is not pinned and holds the name,
// else the chief's.
type Resolver struct {
	StateDir string
	Store    secret.Store
	Dial     Dialer
	// Find names the chief when this node is not pinned to one.
	Find func(ctx context.Context, held string) (string, error)
}

// Pinned reports whether this node takes its configuration from a chief.
func (r *Resolver) Pinned() bool {
	_, ok, err := chiefpin.Pinned(r.StateDir)
	return err == nil && ok
}

// Get returns the values of the names that are stored. A name nobody stores is left out.
func (r *Resolver) Get(ctx context.Context, names []string) ([]chiefpin.Secret, error) {
	chief, pinned, err := chiefpin.Pinned(r.StateDir)
	if err != nil {
		return nil, err
	}
	var out []chiefpin.Secret
	var rest []string
	for _, n := range names {
		if !pinned {
			v, err := r.Store.Get(n)
			if err == nil {
				out = append(out, chiefpin.Secret{Name: n, Value: v})
				continue
			}
			if !errors.Is(err, secret.ErrNotFound) {
				return nil, err
			}
		}
		rest = append(rest, n)
	}
	if len(rest) == 0 {
		return out, nil
	}
	if !pinned {
		if chief, err = r.Find(ctx, ""); err != nil {
			return out, err
		}
	}
	var res struct {
		Credentials []chiefpin.Secret `json:"credentials"`
	}
	if err := r.callChief(ctx, chief, method, map[string][]string{"names": rest}, &res); err != nil {
		return out, err
	}
	return append(out, res.Credentials...), nil
}

func (r *Resolver) callChief(ctx context.Context, chief, method string, params, out any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	conn, err := r.Dial.DialPeer(ctx, chief)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Call(ctx, method, params, out)
}
