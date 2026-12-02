package resume

// verb: kill
// owns: internal/cli/resume/resume.go, internal/session/kill.go

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestKillOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	op1 := f.Node(0)
	name := op1.Session(t)
	r := op1.Op(t, "kill", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("kill: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Trash         string `json:"trash"`
		WorkerRemoved string `json:"worker_removed"`
		WorkerKept    any    `json:"worker_kept"`
	}
	r.JSON(t, &doc)
	trash := filepath.Join(op1.Home, ".op", "trash")
	if rel, err := filepath.Rel(trash, doc.Trash); err != nil || rel == "." || filepath.IsLocal(rel) == false {
		t.Fatalf("trash %q is not under %s", doc.Trash, trash)
	}
	if _, err := os.Stat(doc.Trash); err != nil {
		t.Fatal(err)
	}
	if _, ok := op1.Ps(t, name); ok {
		t.Fatalf("killed session %s is still in op ps", name)
	}
	if r := op1.Op(t, "send", name, "x"); r.Exit != 3 {
		t.Fatalf("send to a killed session: exit %d, want 3: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	gone := fx.Name(t, "gh")
	pwPath := filepath.Join(op1.Home, ".op", "peer-workers.json")
	pwb, _ := json.Marshal(map[string]any{gone: map[string]any{"host": gone, "node": "peer", "name": gone, "runtime": "docker"}})
	if err := os.WriteFile(pwPath, pwb, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = op1.Op(t, "kill", gone+"/"+fx.Name(t, "gw"))
	if got, err := os.ReadFile(pwPath); err == nil && strings.Contains(string(got), gone) {
		t.Fatalf("peer-workers.json still holds missing host %s after kill: %s", gone, got)
	}

	net := fx.LoopNet(t.TempDir())
	root, worker := f.StartNode(t, "root", net), f.StartNode(t, "pkw", net)
	realDocker, _ := exec.LookPath("docker")
	shim := t.TempDir()
	_ = os.WriteFile(filepath.Join(shim, "docker"), []byte("#!/bin/sh\ncase \"$*\" in *\"op node pipe\"*) ;; *) exec '"+realDocker+"' \"$@\";; esac\nwhile IFS= read -r l; do\n"+
		"  id=$(printf '%s' \"$l\" | sed 's/.*\"id\":\"\\([^\"]*\\)\".*/\\1/')\n"+
		"  case \"$l\" in *'\"method\":\"hello\"'*) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"proto\":9,\"min_proto\":1,\"op_version\":\"v0.0.0\",\"commit\":\"0\",\"boot\":\"0f3a9c2e51b7d8a4\",\"os\":\"linux\",\"arch\":\"amd64\",\"path\":\"/usr/local/bin/op\",\"name\":\"\",\"caller\":{\"carrier\":\"pipe\",\"role\":\"operator\"}}}\\n' \"$id\";;\n"+
		"  *) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"checked\":true}}\\n' \"$id\";; esac\ndone\n"), 0o755)
	peer := f.StartNode(t, "peer", net, fx.Env("PATH", shim+":"+os.Getenv("PATH")))
	peerID, _ := os.ReadFile(filepath.Join(peer.Home, ".op", "authz", "node.id"))
	exec.Command(realDocker, "create", "--name", worker.Name, "--label", "com.barelyworkingcode.op.node-id="+strings.TrimSpace(string(peerID)), "--label", "com.barelyworkingcode.op.project=p", "op-worker:test", "/usr/local/bin/op", "node", "up", "--foreground").Run()
	exec.Command(realDocker, "start", worker.Name).Run()
	t.Cleanup(func() { exec.Command(realDocker, "rm", "-f", worker.Name).Run() })
	_ = os.WriteFile(filepath.Join(peer.Home, ".op", "hosts.json"), []byte(`{"hosts":[{"name":"`+worker.Name+`","kind":"container","container":{"template":"worker","image":"op-worker:test","lifetime":"persistent","worker":true,"project":"p","runtime":"docker"}}]}`), 0o600)
	pwPath = filepath.Join(root.Home, ".op", "peer-workers.json")
	_ = os.WriteFile(pwPath, []byte(`{"`+worker.Name+`":{"host":"`+worker.Name+`","node":"`+peer.Name+`","name":"`+worker.Name+`","runtime":"docker"}}`), 0o600)
	s1, s2 := worker.Session(t), worker.Session(t)
	if r1 := root.Op(t, "kill", worker.Name+"/"+s1, "--json"); r1.Exit != 0 {
		t.Fatalf("non-last peer kill: exit %d: %s%s", r1.Exit, r1.Stdout, r1.Stderr)
	} else if r1.JSON(t, &doc); doc.WorkerRemoved != "" || doc.WorkerKept != nil {
		t.Fatalf("non-last peer kill retired/kept early: %s", r1.Stdout)
	}
	if pw, err := os.ReadFile(pwPath); err != nil || !strings.Contains(string(pw), worker.Name) {
		t.Fatalf("non-last peer kill dropped peer-workers.json (err=%v): %s", err, pw)
	}
	if sh := peer.Op(t, "container", "show", worker.Name); sh.Exit != 0 {
		t.Fatalf("non-last peer kill dropped peer host row: exit %d: %s%s", sh.Exit, sh.Stdout, sh.Stderr)
	}
	if r2 := root.Op(t, "kill", worker.Name+"/"+s2, "--json"); r2.Exit != 0 {
		t.Fatalf("last peer kill: exit %d: %s%s", r2.Exit, r2.Stdout, r2.Stderr)
	} else if r2.JSON(t, &doc); doc.WorkerRemoved != worker.Name {
		t.Fatalf("last peer kill worker_removed=%q, want %q: %s", doc.WorkerRemoved, worker.Name, r2.Stdout)
	}
	if sh := peer.Op(t, "container", "show", worker.Name); sh.Exit != 3 {
		t.Fatalf("peer container show after last kill: exit %d, want 3: %s%s", sh.Exit, sh.Stdout, sh.Stderr)
	}
	var ls struct {
		Hosts []struct{ Name, Kind string } `json:"hosts"`
	}
	peer.Op(t, "node", "ls", "--json").JSON(t, &ls)
	if slices.Contains(ls.Hosts, struct{ Name, Kind string }{worker.Name, "container"}) {
		t.Fatalf("peer node ls still lists container host %s", worker.Name)
	}
	if pw, err := os.ReadFile(pwPath); err == nil && strings.Contains(string(pw), worker.Name) {
		t.Fatalf("peer-workers.json still holds %s after last kill: %s", worker.Name, pw)
	}
}
