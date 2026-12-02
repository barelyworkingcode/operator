package credslot

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
)

const putMethod = "credential.put"

// refreshable lists the names of the slots a harness rewrites while it runs.
func refreshable() []string {
	var names []string
	for _, a := range adapter.Names() {
		for _, s := range adapter.SlotsOf(a) {
			if s.Refreshable && !slices.Contains(names, s.Name) {
				names = append(names, s.Name)
			}
		}
	}
	return names
}

// apply replaces a stored credential. A path secret's file is rewritten; a value secret's value is replaced.
// A name that is not stored is not_found: a refresh never creates a secret.
func apply(store secret.Store, name, value string) error {
	if err := secret.ValidatePathValue(value); err != nil {
		return &protocol.Error{Code: protocol.CodeBadParams, Message: fmt.Sprintf("credential %s: %v", name, err)}
	}
	infos, err := store.List()
	if err != nil {
		return &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("read credential %s: %v", name, err)}
	}
	i := slices.IndexFunc(infos, func(x secret.Info) bool { return x.Name == name })
	if i < 0 {
		return &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("the store holds no credential %s", name)}
	}
	if infos[i].Path != "" {
		err = secret.WritePath(infos[i].Path, value)
	} else {
		err = store.Put(name, value)
	}
	if err != nil {
		return &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("write credential %s: %v", name, err)}
	}
	return nil
}

// Put sends a refreshed credential to the node that holds the store, or writes it here when this node holds it.
func (r *Resolver) Put(ctx context.Context, name, value string) error {
	chief, pinned, err := chiefpin.Pinned(r.StateDir)
	if err != nil {
		return err
	}
	if !pinned {
		if _, err := r.Store.Get(name); err == nil || !errors.Is(err, secret.ErrNotFound) {
			return apply(r.Store, name, value)
		}
		if chief, err = r.Find(ctx, ""); err != nil {
			return err
		}
	}
	return r.callChief(ctx, chief, putMethod, map[string]string{"name": name, "value": value}, nil)
}
