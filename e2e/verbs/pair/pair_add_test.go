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
func has(t *testing.T, listed fx.Result, a, b string) bool {
	t.Helper()
	if listed.Exit != 0 {
		t.Fatalf("pairs: exit %d: %s%s", listed.Exit, listed.Stdout, listed.Stderr)
	}
	var doc pairDoc
	listed.JSON(t, &doc)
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
	if r := op1.Op(t, "pair", "add", a, b); r.Exit != 0 {
		t.Fatalf("pair: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if !has(t, op1.Op(t, "pair", "ls", "--json"), a, b) {
		t.Fatalf("pairs does not list %s and %s", a, b)
	}
	// A chief may be a party: with a worker, and with a topic lead.
	var topic struct {
		ID   string `json:"id"`
		Lead string `json:"lead"`
	}
	r := op1.Op(t, "topic", "new", fx.Name(t, "pair"), "--json")
	if r.Exit != 0 {
		t.Fatalf("topic new: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r.JSON(t, &topic)
	t.Cleanup(func() { op1.Op(t, "topic", "done", topic.ID) })
	for _, other := range []string{a, topic.Lead} {
		if r := op1.Op(t, "pair", "add", "chief", other); r.Exit != 0 {
			t.Fatalf("pair chief %s: exit %d: %s%s", other, r.Exit, r.Stdout, r.Stderr)
		}
		if !has(t, op1.Op(t, "pair", "ls", "--json"), "chief", other) {
			t.Fatalf("pairs does not list chief and %s", other)
		}
	}
}
