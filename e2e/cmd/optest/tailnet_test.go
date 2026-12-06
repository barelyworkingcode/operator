package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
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

func TestReleaseBuildHasNoPeerFilter(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	for _, tags := range []string{"ts_omit_peerapiserver", "optest,ts_omit_peerapiserver"} {
		cmd := exec.Command("go", "list", "-tags", tags, "-f", "{{.GoFiles}}", "./internal/peernet/tsnet")
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list -tags %s: %v: %s", tags, err, out)
		}
		got := string(out)
		if !strings.Contains(got, "scope_default.go") || strings.Contains(got, "scope_optest.go") {
			t.Fatalf("-tags %s GoFiles = %q; want scope_default.go and no scope_optest.go", tags, strings.TrimSpace(got))
		}
	}
	bin := filepath.Join(t.TempDir(), "op")
	cmd := exec.Command("go", "build", "-tags", "ts_omit_peerapiserver", "-o", bin, "./cmd/op")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build release binary: %v: %s", err, out)
	}
	data, err := os.ReadFile(bin)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("OPTEST_PEER_PREFIX")) {
		t.Fatal("release binary contains OPTEST_PEER_PREFIX")
	}
}
