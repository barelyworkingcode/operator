// Package pair holds the verb tests of internal/cli/pair.
package pair

// verb: pair add
// owns: internal/cli/pair/pair.go, internal/session/pair.go, internal/authz/pairs.go

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type pairDoc struct {
	Pairs []struct {
		A struct {
			Name string `json:"name"`
		} `json:"a"`
		B struct {
			Name string `json:"name"`
		} `json:"b"`
	} `json:"pairs"`
}

// has reports whether the node's pairs hold a pair of a and b, in either order.
func has(t *testing.T, n *fx.Node, a, b string) bool {
	t.Helper()
	var doc pairDoc
	n.MustOpJSON(t, &doc, "pair", "ls", "--json")
	for _, p := range doc.Pairs {
		if (p.A.Name == a && p.B.Name == b) || (p.A.Name == b && p.B.Name == a) {
			return true
		}
	}
	return false
}

func TestPairAddOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	a, b := op1.Session(t), op1.Session(t)
	op1.MustOp(t, "pair", "add", a, b)
	if !has(t, op1, a, b) {
		t.Fatalf("pairs does not list %s and %s", a, b)
	}
	// A chief may be a party: with a worker, and with a topic lead.
	var topic struct {
		ID   string `json:"id"`
		Lead string `json:"lead"`
	}
	op1.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "pair"), "--json")
	t.Cleanup(func() { op1.Op(t, "topic", "done", topic.ID) })
	for _, other := range []string{a, topic.Lead} {
		op1.MustOp(t, "pair", "add", "chief", other)
		if !has(t, op1, "chief", other) {
			t.Fatalf("pairs does not list chief and %s", other)
		}
	}
}
