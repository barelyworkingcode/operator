package service

// verb: service test
// owns: internal/cli/service/, internal/service/

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	op1.MustOp(t, "service", "test", iface, in, "--out", out)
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
	op1.MustOp(t, "service", "add", iface, "--in", "text/plain", "--out", "audio/wav",
		"--cmd", run, "--arg", "--piper", "--arg", piper, "--arg", "--voice", "--arg", voice)
	t.Cleanup(func() { op1.Op(t, "service", "rm", iface) })
	in, out := filepath.Join(dir, "in.txt"), filepath.Join(dir, "out.wav")
	if err := os.WriteFile(in, []byte("hello operator\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	op1.MustOp(t, "service", "test", iface, in, "--out", out)
	b, err := os.ReadFile(out)
	if err != nil || string(b) != "RIFFhello operator\n" {
		t.Fatalf("output file %q (%v), want RIFF + the input text", b, err)
	}
}

// A container worker runs the service its project is granted on the node that made its container, and no other service.
// The engine is fake, so the test writes the container's row and gives its loopnet device an id.
// evidence: a container worker must start simulator tests on its Mac host, which a container cannot run itself.
func TestServiceTestFromWorkerContainer(t *testing.T) {
	fx.LoopOnly(t, "the test writes a device id into the loop registry")
	f := fx.Load(t)
	netDir := t.TempDir()
	host := f.StartNode(t, "sth", fx.LoopNet(netDir))
	host.OnLoopNet(netDir)
	w := f.StartNode(t, "stw", fx.NoJoin(), fx.ContainerNode(t))
	w.MustOp(t, "node", "join", "--loop", netDir, "--name", w.Name, "--tag", "tag:op-worker")
	fx.Eventually(t, 15*time.Second, func() bool {
		r := host.Op(t, "node", "ls", "--json")
		return r.Exit == 0 && strings.Contains(r.Stdout, `"`+w.Name+`"`)
	})
	proj, granted, other := fx.Name(t, "stp"), fx.Name(t, "stg")+"/1", fx.Name(t, "sto")+"/1"
	add(t, host, granted)
	add(t, host, other)
	host.MustOp(t, "project", "create", proj, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude")
	host.MustOp(t, "project", "set", proj, "--service", granted)
	reg, dev := filepath.Join(netDir, "op-"+w.Name+".json"), map[string]any{}
	b, err := os.ReadFile(reg)
	if err != nil || json.Unmarshal(b, &dev) != nil {
		t.Fatalf("read %s: %v: %s", reg, err, b)
	}
	dev["id"] = "device-1"
	b, _ = json.Marshal(dev)
	row := `{"hosts":[{"name":"` + w.Name + `","kind":"container","container":{"template":"worker","image":"op-worker:optest-driver","lifetime":"persistent","runtime":"driver:docker","worker":true,"project":"` + proj + `","peer_id":"device-1"}}]}`
	in := filepath.Join(t.TempDir(), "in.txt")
	for path, data := range map[string]string{reg: string(b), filepath.Join(host.Home, ".op", "hosts.json"): row, in: "hello operator\n"} {
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sess := w.Session(t)
	if r := w.MustAsWorker(t, sess, "service", "test", granted, in, "--host", host.Name); r.Stdout != "HELLO OPERATOR\n" {
		t.Fatalf("granted service printed %q, want the upper-case input", r.Stdout)
	}
	var ls struct{ Services []entry }
	w.MustAsWorker(t, sess, "service", "ls", "--host", host.Name, "--json").JSON(t, &ls)
	if len(ls.Services) != 1 || ls.Services[0].Interface != granted {
		t.Fatalf("service ls in the worker: %+v, want only %s", ls.Services, granted)
	}
	big := `{"interface":"` + granted + `","type":"text/plain","size":393219,"data":"` + strings.Repeat("YWFh", 131073) + `"}`
	if res, err := host.LoopCallParams(t, w, "service.submit", big); err != nil || res["error"] == nil {
		t.Fatalf("service.submit of 393219 bytes from a worker: %v %v, want it refused", res, err)
	}
	res, err := host.LoopCallParams(t, w, "service.submit", `{"interface":"`+other+`","type":"text/plain","size":2,"data":"aGk="}`)
	if e, _ := res["error"].(map[string]any); err != nil || e["code"] != "forbidden" {
		t.Fatalf("service.submit of an ungranted service: %v %v, want forbidden", res, err)
	}
}
