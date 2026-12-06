package authz_test

import (
	"testing"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/protocol"
)

func TestTailnetAdmit(t *testing.T) {
	human := []string{protocol.TagHuman}
	for _, tc := range []struct {
		name, owner string
		peer        authz.TailnetPeer
		reason      string
	}{
		{"tagged human listed, no owner login", "", authz.TailnetPeer{Device: "human-phone", Tags: human}, ""},
		{"untagged owner listed in another case", "me@acme", authz.TailnetPeer{Device: "MAC", Login: "me@acme"}, ""},
		{"tagged human not listed", "me@acme", authz.TailnetPeer{Device: "human-tablet", Tags: human}, "device not listed"},
		{"tagged human with a second tag", "me@acme", authz.TailnetPeer{Device: "human-phone", Tags: []string{protocol.TagHuman, protocol.TagHost}}, "tagged device"},
		{"tagged human shared in", "me@acme", authz.TailnetPeer{Device: "human-phone", Tags: human, Shared: true}, "shared-in device"},
		{"untagged with another login", "me@acme", authz.TailnetPeer{Device: "mac", Login: "x@acme"}, "login is not the owner's"},
	} {
		p := authz.TailnetPolicy{Mode: authz.TailnetRequire, Devices: []string{"human-phone", "Mac"}, OwnerLogin: tc.owner}
		ok, reason := authz.TailnetAdmit(p, tc.peer)
		if ok != (tc.reason == "") || reason != tc.reason {
			t.Errorf("%s: TailnetAdmit = %v %q, want reason %q", tc.name, ok, reason, tc.reason)
		}
	}
}
