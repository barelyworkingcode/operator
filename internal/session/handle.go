package session

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"

	"barelyworkingcode/operator/internal/protocol"
)

const (
	// MaxNewNameLen caps a name given to a new session; ValidName still allows 41 for one that exists.
	MaxNewNameLen = 24

	handleRoleLen = 4
	handleDraws   = 5
)

// NameSource says which other nodes of the mesh hold a session name. joined is false on a node that
// is on no mesh: it then has nobody to ask and generates no handle. A peer that cannot be asked is
// left out of nodes.
type NameSource interface {
	Holders(ctx context.Context, name string) (nodes []string, joined bool)
}

// SetNames gives start the mesh to check names against; the mesh service is the source on a node that joined a tailnet.
func (m *Manager) SetNames(src NameSource) {
	m.namesMu.Lock()
	m.names = src
	m.namesMu.Unlock()
}

func (m *Manager) nameSource() NameSource {
	m.namesMu.Lock()
	defer m.namesMu.Unlock()
	return m.names
}

var handleWords = [...]string{
	"able", "acorn", "amber", "arrow", "aspen", "badge", "birch", "bison", "blaze", "brook",
	"cedar", "cliff", "cloud", "comet", "coral", "crane", "daisy", "delta", "dune", "eagle",
	"ember", "fern", "finch", "flint", "frost", "glade", "grove", "haven", "hazel", "heron",
	"iris", "ivory", "jade", "jewel", "kite", "lark", "lemon", "lilac", "maple", "marsh",
	"mesa", "moss", "north", "opal", "olive", "otter", "pearl", "pine", "plum", "quail",
	"raven", "reef", "ridge", "river", "robin", "sage", "slate", "swan", "tulip", "vale",
	"wren", "wheat", "yucca", "zinc",
}

// NewHandle is <role cut to 4 characters>-<word>-<word>. rng(n) returns a number in [0, n).
func NewHandle(role string, rng func(n int) int) string {
	role = strings.TrimRight(role[:min(len(role), handleRoleLen)], "-")
	return role + "-" + handleWords[rng(len(handleWords))] + "-" + handleWords[rng(len(handleWords))]
}

func checkNewNameLen(name string) error {
	if len(name) > MaxNewNameLen {
		return badParams("a new session name is at most %d characters; %q is %d", MaxNewNameLen, name, len(name))
	}
	return nil
}

func holderForms(nodes []string, name string) string {
	forms := make([]string, len(nodes))
	for i, n := range nodes {
		forms[i] = n + "/" + name
	}
	return strings.Join(forms, ", ")
}

// claimName settles the name of a new session before the start takes its lock: an explicit name must
// be free on the mesh, and an unnamed session on a joined node gets a handle free here and on the mesh.
// A node on no mesh keeps <tool>-<n>.
func (m *Manager) claimName(ctx context.Context, p *StartParams) error {
	src := m.nameSource()
	// A chief's name is the alias chief, and the one-chief rule is its own check.
	if src == nil || p.Role == SessionRoleChief {
		return nil
	}
	if p.Name != "" {
		nodes, _ := src.Holders(ctx, p.Name)
		if len(nodes) == 0 {
			return nil
		}
		return &protocol.Error{
			Code:    protocol.CodeExists,
			Message: fmt.Sprintf("session %q is already held on %s", p.Name, holderForms(nodes, p.Name)),
			Hint:    fmt.Sprintf("pass another --name, up to %d characters", MaxNewNameLen),
		}
	}
	used, err := m.folderNames()
	if err != nil {
		return failed(err)
	}
	role := p.Role
	if role == "" {
		role = p.Tool.Name
	}
	for range handleDraws {
		name := NewHandle(role, rand.IntN)
		if slices.Contains(used, name) {
			continue
		}
		nodes, joined := src.Holders(ctx, name)
		if !joined {
			return nil
		}
		if len(nodes) == 0 {
			p.Name = name
			return nil
		}
	}
	return &protocol.Error{Code: protocol.CodeFailed, Message: "no free session name", Hint: "pass --name"}
}
