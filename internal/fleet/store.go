package fleet

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
)

// Value is a secret value from the chief.
type Value = chiefpin.Secret

// ownName is a secret that belongs to this machine and never moves: the page keys and the krun channel keys.
func ownName(name string) bool {
	return name == "page-key" || name == "page-session-key" || strings.HasPrefix(name, "op-channel-")
}

type store struct {
	stateDir string
	local    secret.Store
	get      func(ctx context.Context, names []string) ([]Value, error)
}

// Store reads every secret of a pinned node from the chief, through get, and keeps the node's own names
// in local. A node that is not pinned reads local for all names. Writes of a name that is not the node's
// own are refused on a pinned node, because the chief holds them.
func Store(stateDir string, local secret.Store, get func(ctx context.Context, names []string) ([]Value, error)) secret.Store {
	return &store{stateDir: stateDir, local: local, get: get}
}

// chiefOf is the chief of a pinned node and "" for any other.
func (s *store) chiefOf() (string, error) {
	chief, _, err := chiefpin.Pinned(s.stateDir)
	return chief, err
}

func (s *store) Get(name string) (string, error) {
	chief, err := s.chiefOf()
	if err != nil {
		return "", err
	}
	if chief == "" || ownName(name) {
		return s.local.Get(name)
	}
	vals, err := s.get(context.Background(), []string{name})
	if err != nil {
		var pe *protocol.Error
		if errors.As(err, &pe) && pe.Code == protocol.CodeNotFound {
			return "", fmt.Errorf("secret %q: %w", name, secret.ErrNotFound)
		}
		return "", err
	}
	if len(vals) != 1 || vals[0].Name != name {
		return "", fmt.Errorf("secret %q: %w", name, secret.ErrNotFound)
	}
	return vals[0].Value, nil
}

func (s *store) guarded(name string) error {
	chief, err := s.chiefOf()
	if err != nil {
		return err
	}
	if chief == "" || ownName(name) {
		return nil
	}
	return &chiefpin.ManagedError{Chief: chief}
}

func (s *store) Put(name, value string) error {
	if err := s.guarded(name); err != nil {
		return err
	}
	return changed(name, s.local.Put(name, value))
}

func (s *store) AddPath(name, path string) error {
	if err := s.guarded(name); err != nil {
		return err
	}
	return changed(name, s.local.AddPath(name, path))
}

func (s *store) Delete(name string) error {
	if err := s.guarded(name); err != nil {
		return err
	}
	return changed(name, s.local.Delete(name))
}

// List on a pinned node is the node's own names and the names the chief's configuration binds.
func (s *store) List() ([]secret.Info, error) {
	chief, err := s.chiefOf()
	if err != nil {
		return nil, err
	}
	all, err := s.local.List()
	if err != nil || chief == "" {
		return all, err
	}
	own := all[:0:0]
	for _, i := range all {
		if ownName(i.Name) {
			own = append(own, i)
		}
	}
	b, err := chiefpin.Current(s.stateDir)
	if err != nil {
		return nil, err
	}
	for _, sec := range b.Secrets {
		own = append(own, secret.Info{Name: sec.Name})
	}
	slices.SortFunc(own, func(a, b secret.Info) int { return strings.Compare(a.Name, b.Name) })
	return own, nil
}

// changed tells the chiefpin hook about a write that succeeded; a name of this machine's own is not the chief's.
func changed(name string, err error) error {
	if err == nil && !ownName(name) {
		chiefpin.Changed()
	}
	return err
}
