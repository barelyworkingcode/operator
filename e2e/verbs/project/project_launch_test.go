package project

// verb: project launch
// owns: internal/cli/project/launch.go, internal/cli/projectrun/, internal/session/project_start.go, internal/session/worker_start.go, internal/cli/start/node_starter.go, internal/session/project_peer.go

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestProjectLaunchOK(t *testing.T) {
	// Serial: it adds a secret, and the secret store is one file per node.
	op1 := fx.Load(t).Node(0)
	name, sec, dir, sess := fx.Name(t, "pl"), fx.Name(t, "pls"), t.TempDir(), fx.Name(t, "plw")
	value := fx.Name(t, "optest-fake")
	op1.AddSecret(t, sec, value)
	create(t, op1, name, "--dir", dir, "--tool", "claude", "--secret", sec+"=env:PL_VAR")
	op1.MustOp(t, "project", "set", name, "--hosts", "local,lab2")
	r := op1.MustOp(t, "project", "launch", name, "--name", sess, "--", "standin env-digest PL_VAR")
	t.Cleanup(func() { op1.Op(t, "kill", sess) })
	op1.MustOp(t, "wait", sess, "--timeout", "30s")
	op1.MustPsRow(t, sess, "local")
	sum := sha256.Sum256([]byte(value))
	want := "env:PL_VAR:" + hex.EncodeToString(sum[:])
	p := op1.MustOp(t, "peek", sess, "-n", "20")
	if !strings.Contains(p.Stdout, want) {
		t.Fatalf("the session env does not hold PL_VAR (digest compare): %s", p.Stdout)
	}
	if strings.Contains(p.Stdout+r.Stdout+r.Stderr, value) {
		t.Fatal("a secret value appeared in op output")
	}
	op1.MustOp(t, "stop", sess)
	op1.WaitState(t, sess, "exited")
	op1.MustOp(t, "resume", sess)
	op1.WaitState(t, sess, "idle")
	// evidence: a node refused its own name, `op project launch <own>/<project>` exited host not found.
	own, ownStart := fx.Name(t, "plo"), fx.Name(t, "plos")
	op1.MustOp(t, "project", "launch", op1.Name+"/"+name, "--name", own)
	op1.MustPsRow(t, own, "local")
	op1.MustOp(t, "stop", own)
	op1.WaitState(t, own, "exited")
	op1.MustOp(t, "resume", op1.Name+"/"+own)
	op1.WaitState(t, own, "idle")
	op1.MustOp(t, "start", op1.Name, "claude", "--dir", t.TempDir(), "--name", ownStart)
	t.Cleanup(func() { op1.Op(t, "kill", ownStart) })
	op1.MustPsRow(t, ownStart, "local")
	// evidence: the CLI doc says op ps and op project ls|show read the node's own name as local.
	op1.MustPsRow(t, ownStart, op1.Name)
	if r := op1.MustOp(t, "project", "ls", op1.Name); !strings.Contains(r.Stdout, name) {
		t.Fatalf("op project ls %s does not list %s: %s", op1.Name, name, r.Stdout)
	}
	op1.MustOp(t, "project", "show", op1.Name+"/"+name)
	op1.MustOp(t, "pair", "add", op1.Name+"/"+own, ownStart)
	var unpaired struct {
		Changed bool `json:"changed"`
	}
	op1.MustOpJSON(t, &unpaired, "pair", "rm", own, ownStart, "--json")
	if !unpaired.Changed {
		t.Fatalf("pair add %s/%s %s did not record a local pair", op1.Name, own, ownStart)
	}
	op1.MustOp(t, "kill", op1.Name+"/"+own)
	lim := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	lim.MustOp(t, "node", "set", "local", "--isolation", "container", "--offers", "container=driver:docker")
	limProj := fx.Name(t, "plv")
	create(t, lim, limProj, "--dir", t.TempDir(), "--tool", "claude")
	lim.MustOp(t, "project", "set", limProj, "--mode", "ephemeral")
	if r := lim.Op(t, "project", "launch", limProj, "--isolation", "vm"); r.Exit != 5 {
		t.Fatalf("launch --isolation vm on a node offering only docker: exit %d, want 5: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := lim.Op(t, "node", "ls"); strings.Contains(r.Stdout, limProj) {
		t.Fatalf("a refused vm launch left a host row for %s:\n%s", limProj, r.Stdout)
	}
	launchWithConfig(t, op1)
	launchWithProjectConfig(t, op1)
}

func launchWithConfig(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool := toolWithConfigs(t, op1, "anthropic")
	cs, ps := fx.Name(t, "plcs"), fx.Name(t, "plps")
	cv, pv := fx.Name(t, "optest-fake-cfg"), fx.Name(t, "optest-fake-prj")
	op1.AddSecret(t, cs, cv)
	op1.AddSecret(t, ps, pv)
	op1.MustOp(t, "tool", "config", "add", tool, "anthropic", "--secret", cs+"=env:PLC_CFG")
	proj, sess := fx.Name(t, "plc"), fx.Name(t, "plcw")
	create(t, op1, proj, "--dir", t.TempDir(), "--tool", tool, "--config", "anthropic", "--secret", ps+"=env:PLC_PRJ")
	op1.MustOp(t, "project", "launch", proj, "--name", sess, "--", "standin env-digest PLC_CFG")
	t.Cleanup(func() { op1.Op(t, "kill", sess) })
	op1.MustOp(t, "wait", sess, "--timeout", "30s")
	if s := op1.MustPsRow(t, sess, "local"); s.Config != "anthropic" {
		t.Fatalf("ps row config %q, want anthropic", s.Config)
	}
	cfgSum, prjSum := sha256.Sum256([]byte(cv)), sha256.Sum256([]byte(pv))
	if p := op1.MustOp(t, "peek", sess, "-n", "20"); !strings.Contains(p.Stdout, "env:PLC_CFG:"+hex.EncodeToString(cfgSum[:])) {
		t.Fatalf("the project's session does not hold the configuration's secret: %s", p.Stdout)
	}
	op1.MustOp(t, "send", sess, "standin env-digest PLC_PRJ")
	op1.WaitState(t, sess, "idle")
	if p := op1.MustOp(t, "peek", sess, "-n", "20"); !strings.Contains(p.Stdout, "env:PLC_PRJ:"+hex.EncodeToString(prjSum[:])) {
		t.Fatalf("the project's own secret is missing next to the configuration's: %s", p.Stdout)
	}
}

func launchWithProjectConfig(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool, proj := toolWithConfigs(t, op1), fx.Name(t, "plpc")
	op1.MustOp(t, "tool", "config", "add", tool, "c1", "--model", "m1")
	create(t, op1, proj, "--dir", t.TempDir(), "--tool", tool, "--config", "c1")
	op1.MustOp(t, "tool", "config", "add", tool, "c1", "--project", proj, "--model", "m2")
	if sr := op1.MustOp(t, "project", "show", proj, "--json"); !strings.Contains(sr.Stdout, `"configs"`) || !strings.Contains(sr.Stdout, `"m2"`) {
		t.Fatalf("project show configs: %s%s", sr.Stdout, sr.Stderr)
	}
	checkModel := func(sess, want string) string {
		t.Helper()
		if sess == "" {
			sess = fx.Name(t, "plpw")
			op1.MustOp(t, "project", "launch", proj, "--name", sess)
			t.Cleanup(func() { op1.Op(t, "kill", sess) })
		}
		op1.WaitState(t, sess, "idle")
		s := op1.MustPsRow(t, sess, "local", "--launch")
		if n := len(s.Launch.Argv); n < 2 || s.Launch.Argv[n-2] != "--model" || s.Launch.Argv[n-1] != want {
			t.Fatalf("argv %v does not end with --model %s", s.Launch.Argv, want)
		}
		return sess
	}
	s1 := checkModel("", "m2")
	op1.MustOp(t, "stop", s1)
	op1.WaitState(t, s1, "exited")
	op1.MustOp(t, "resume", s1)
	checkModel(s1, "m2")
	op1.MustOp(t, "tool", "config", "rm", tool, "c1", "--project", proj)
	checkModel("", "m1")
}

// evidence: op project launch box/<project> answered "no such project" for a project set once on the root,
// because it read the peer's empty registry; the page route already started it.
// Criteria 1, 2: the peer holds no project. A git-backed root project that binds a secret starts on the peer in
// <workdir>/<project> with the variable unset there, and with one clone.
func TestProjectLaunchOnPeerFromRoot(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	rec := t.TempDir()
	shim := fx.GitCloneShim(t, "", rec)
	net := fx.LoopNet(t.TempDir())
	root := f.StartNode(t, "op4", net)
	peer := f.StartNode(t, "op4", net, fx.Env("PATH", shim+":"+os.Getenv("PATH")))
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(peer.Home, ".op", "workers.json"), []byte(`{"workdir":"`+work+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	proj, sec, value := fx.Name(t, "plr"), fx.Name(t, "plrs"), fx.Name(t, "optest-fake")
	root.AddSecret(t, sec, value)
	create(t, root, proj, "--scope", "global", "--tool", "claude", "--git-url", "https://github.com/acme/app",
		"--git-branch", "main", "--secret", sec+"=env:PLR_VAR")
	sess := fx.Name(t, "plrw")
	r := root.MustOp(t, "project", "launch", peer.Name+"/"+proj, "--name", sess, "--", "standin env-digest PLR_VAR")
	t.Cleanup(func() { peer.Op(t, "kill", sess) })
	peer.WaitState(t, sess, "idle")
	dir := root.MustPsRow(t, sess, peer.Name).Dir
	if want := filepath.Join(work, proj); dir != want {
		t.Fatalf("the peer's session %s has folder %q, want %q", sess, dir, want)
	}
	if calls, _ := os.ReadFile(filepath.Join(rec, "calls")); strings.Count(string(calls), "clone") != 1 {
		t.Fatalf("want one clone on the peer, got calls %q", calls)
	}
	// Criterion 2: no secret reached the peer, so the variable is unset in the session.
	if p := peer.MustOp(t, "peek", sess, "-n", "20"); !strings.Contains(p.Stdout, "env:PLR_VAR:unset") {
		t.Fatalf("PLR_VAR is not unset in the peer's session: %s", p.Stdout)
	}
	if strings.Contains(r.Stdout+r.Stderr, value) {
		t.Fatal("a secret value appeared in op output")
	}
}
