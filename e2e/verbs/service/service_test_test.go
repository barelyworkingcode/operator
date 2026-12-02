package service

// verb: service test
// owns: internal/cli/service/, internal/service/

import (
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/services/tts"
)

func TestServiceTestOK(t *testing.T) {
	// Serial: it registers a service, and services.json is one file per node.
	op1 := fx.Load(t).Node(0)
	iface := fx.Name(t, "stst") + "/1"
	add(t, op1, iface)
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.txt"), filepath.Join(dir, "out.txt")
	if err := os.WriteFile(in, []byte("hello operator\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := op1.Op(t, "service", "test", iface, in, "--out", out); r.Exit != 0 {
		t.Fatalf("service test: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	b, err := os.ReadFile(out)
	if err != nil || string(b) != "HELLO OPERATOR\n" {
		t.Fatalf("output file %q (%v), want upper-case input", b, err)
	}
}

// evidence: tts/1 has no provider.
func TestServiceTestTTSProvider(t *testing.T) {
	// Serial: it registers a service, and services.json is one file per node.
	op1 := fx.Load(t).Node(0)
	iface := fx.Name(t, "tts") + "/1"
	dir := t.TempDir()
	run, piper, voice := filepath.Join(dir, "run.sh"), filepath.Join(dir, "piper"), filepath.Join(dir, "voice.onnx")
	fake := `#!/bin/sh
model=; outf=
while [ $# -gt 0 ]; do
  case $1 in --model) model=$2 ;; --output_file) outf=$2 ;; esac
  shift
done
[ "$model" = "` + voice + `" ] || exit 3
{ printf RIFF; cat; } > "$outf"
`
	if err := os.WriteFile(run, tts.Script, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(piper, []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	r := op1.Op(t, "service", "add", iface, "--in", "text/plain", "--out", "audio/wav",
		"--cmd", run, "--arg", "--piper", "--arg", piper, "--arg", "--voice", "--arg", voice)
	if r.Exit != 0 {
		t.Fatalf("service add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "service", "rm", iface) })
	in, out := filepath.Join(dir, "in.txt"), filepath.Join(dir, "out.wav")
	if err := os.WriteFile(in, []byte("hello operator\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := op1.Op(t, "service", "test", iface, in, "--out", out); r.Exit != 0 {
		t.Fatalf("service test: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	b, err := os.ReadFile(out)
	if err != nil || string(b) != "RIFFhello operator\n" {
		t.Fatalf("output file %q (%v), want RIFF + the input text", b, err)
	}
}
