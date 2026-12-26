package page

// verb: page counts
// owns: internal/cli/page/, internal/page/

import (
	"testing"

	"barelyworkingcode/operator/e2e/fx/pagews"
)

func TestPageCountsOK(t *testing.T) {
	t.Parallel()
	n := pageNode(t)
	c := pagews.SignIn(t, n)
	for _, name := range []string{"screen.mesh", "screen.triage", "screen.triage"} {
		if _, werr, _ := c.Call(t, "local", "count", map[string]string{"client": "web", "name": name}); werr != nil {
			t.Fatalf("count %s: %+v", name, werr)
		}
	}
	want := "screen.triage  web  2\nscreen.mesh  web  1\n"
	if out := n.MustOp(t, "page", "counts", "--days", "7").Stdout; out != want {
		t.Fatalf("op page counts --days 7 = %q, want %q", out, want)
	}
}
