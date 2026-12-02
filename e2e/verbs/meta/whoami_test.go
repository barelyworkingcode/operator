package meta

// verb: whoami
// owns: internal/cli/whoami/, internal/session/token.go

import (
	"regexp"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestWhoamiOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).Node(0)
	r := n.Op(t, "whoami", "--json")
	if r.Exit != 0 {
		t.Fatalf("exit %d: %s", r.Exit, r.Stderr)
	}
	var w map[string]any
	r.JSON(t, &w)
	for _, key := range []string{"role", "session"} {
		if _, ok := w[key]; !ok {
			t.Fatalf("no %s in %s", key, r.Stdout)
		}
	}
	for _, key := range []string{"proof", "channel"} {
		if _, ok := w[key]; ok {
			t.Fatalf("whoami still has %s: %s", key, r.Stdout)
		}
	}
	// Inside a session the node names the caller from OP_TOKEN, even with OP_SESSION unset.
	s := n.Session(t, fx.Message("standin sh OP_SESSION= "+fx.Bin("op")+" whoami --json"))
	if r := n.Op(t, "wait", s, "--timeout", "30s"); r.Exit != 0 {
		t.Fatalf("wait %s: exit %d: %s", s, r.Exit, r.Stderr)
	}
	p := n.Op(t, "peek", s, "-n", "20")
	if p.Exit != 0 || !strings.Contains(p.Stdout, `"session":"`+s+`"`) || !regexp.MustCompile(`"guid":"[^"]+"`).MatchString(p.Stdout) {
		t.Fatalf("whoami in session %s does not name it with a guid: peek exit %d: %s", s, p.Exit, p.Stdout)
	}
}
