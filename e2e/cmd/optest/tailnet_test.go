package main

import (
	"strings"
	"testing"
)

func TestParseTailnetMarker(t *testing.T) {
	for name, text := range map[string]string{
		"two lines": "base_domain=example.ts.net\ntailnet_id=T123\n",
		"one line":  "tailnet_id=T123\n",
	} {
		if got, err := parseTailnetMarker(text); err != nil || got != "T123" {
			t.Errorf("%s: got %q, %v; want T123", name, got, err)
		}
	}
	_, err := parseTailnetMarker("base_domain=example.ts.net\n")
	if err == nil || !strings.Contains(err.Error(), "dev-tailnet") {
		t.Errorf("no tailnet_id line: got %v; want an error naming the marker file", err)
	}
}
