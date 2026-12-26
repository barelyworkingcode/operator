package cli

import (
	"testing"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/protocol"
)

func TestHelpScopeCoversVerbs(t *testing.T) {
	leaves := map[string]bool{}
	var walk func(prefix string, vs []base.Verb)
	walk = func(prefix string, vs []base.Verb) {
		for _, v := range vs {
			if v.Hidden {
				continue
			}
			path := v.Name
			if prefix != "" {
				path = prefix + " " + v.Name
			}
			if len(v.Subs) == 0 {
				leaves[path] = true
				continue
			}
			walk(path, v.Subs)
		}
	}
	walk("", Verbs(base.Deps{}))

	for path := range leaves {
		if _, ok := verbScopes[path]; !ok {
			t.Errorf("leaf verb %q missing from verbScopes", path)
		}
	}
	for path, scope := range verbScopes {
		if !leaves[path] {
			t.Errorf("stale verbScopes key %q", path)
		}
		if scope.Method != "" && !authz.Known(scope.Method) {
			t.Errorf("verbScopes[%q].Method = %q is not authz.Known", path, scope.Method)
		}
	}

	for _, tc := range []struct {
		caller  protocol.Caller
		methods []string
	}{
		{protocol.Caller{Role: protocol.RoleWorker}, []string{"ps", "send", "topic.members", "service.submit"}},
		{protocol.Caller{Role: protocol.RoleChief, Lead: true}, []string{"pairs", "usage", "peek", "wait"}},
	} {
		for _, m := range tc.methods {
			if !authz.Allows(tc.caller, m) {
				t.Errorf("authz.Allows(%+v, %q) = false, want true", tc.caller, m)
			}
		}
	}
}
