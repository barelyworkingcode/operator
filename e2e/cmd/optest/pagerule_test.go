package main

import "testing"

func TestPageRule(t *testing.T) {
	for _, c := range []struct {
		name    string
		changed []string
		want    bool
	}{
		{"docs only skips the page", []string{"docs/CLI.md"}, false},
		{"a fixture file runs the page", []string{"e2e/cmd/fixture/up.go"}, true},
		{"a session file runs the page", []string{"docs/CLI.md", "internal/session/chief.go"}, true},
		{"nothing to compare runs the page", nil, true},
	} {
		if got := pageRule(c.changed); got != c.want {
			t.Errorf("%s: pageRule(%v) = %v, want %v", c.name, c.changed, got, c.want)
		}
	}
	for _, c := range []struct {
		changed []string
		want    bool
	}{
		{[]string{"apps/ios-macos/NOTE"}, true},
		{[]string{"apps/ios-macos/NOTE", "internal/page/relay.go"}, false},
	} {
		if got := appsOnly(c.changed); got != c.want {
			t.Errorf("appsOnly(%v) = %v, want %v", c.changed, got, c.want)
		}
	}
}
