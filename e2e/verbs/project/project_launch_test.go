package project

// verb: project launch
// owns: internal/cli/project/launch.go, internal/cli/projectrun/, internal/session/project_start.go, internal/session/worker_start.go, internal/cli/start/node_starter.go, internal/session/project_peer.go

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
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
	addSecret(t, op1, sec, value)
	create(t, op1, name, "--dir", dir, "--tool", "claude", "--secret", sec+"=env:PL_VAR")
	if r := op1.Op(t, "project", "set", name, "--hosts", "local,lab2"); r.Exit != 0 {
		t.Fatalf("project set --hosts: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r := op1.Op(t, "project", "launch", name, "--name", sess, "--", "standin env-digest PL_VAR")
	if r.Exit != 0 {
		t.Fatalf("project launch: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "kill", sess) })
	if w := op1.Op(t, "wait", sess, "--timeout", "30s"); w.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", w.Exit, w.Stdout, w.Stderr)
	}
	if _, ok := op1.Ps(t, sess); !ok {
		t.Fatalf("session %s is not in ps", sess)
	}
	sum := sha256.Sum256([]byte(value))
	want := "env:PL_VAR:" + hex.EncodeToString(sum[:])
	p := op1.Op(t, "peek", sess, "-n", "20")
	if p.Exit != 0 || !strings.Contains(p.Stdout, want) {
		t.Fatalf("the session env does not hold PL_VAR (digest compare): peek exit %d", p.Exit)
	}
	if strings.Contains(p.Stdout+r.Stdout+r.Stderr, value) {
		t.Fatal("a secret value appeared in op output")
	}
	if s := op1.Op(t, "stop", sess); s.Exit != 0 {
		t.Fatalf("stop: exit %d: %s%s", s.Exit, s.Stdout, s.Stderr)
	}
	op1.WaitState(t, sess, "exited")
	if s := op1.Op(t, "resume", sess); s.Exit != 0 {
		t.Fatalf("resume on a listed host: exit %d: %s%s", s.Exit, s.Stdout, s.Stderr)
	}
	op1.WaitState(t, sess, "idle")
	lim := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	if r := lim.Op(t, "node", "set", "local", "--isolation", "container", "--offers", "container=docker"); r.Exit != 0 {
		t.Fatalf("node set --offers: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	limProj := fx.Name(t, "plv")
	create(t, lim, limProj, "--dir", t.TempDir(), "--tool", "claude")
	if r := lim.Op(t, "project", "set", limProj, "--mode", "ephemeral"); r.Exit != 0 {
		t.Fatalf("project set --mode: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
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
	addSecret(t, op1, cs, cv)
	addSecret(t, op1, ps, pv)
	if r := op1.Op(t, "tool", "config", "add", tool, "anthropic", "--secret", cs+"=env:PLC_CFG"); r.Exit != 0 {
		t.Fatalf("config add --secret: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	proj, sess := fx.Name(t, "plc"), fx.Name(t, "plcw")
	create(t, op1, proj, "--dir", t.TempDir(), "--tool", tool, "--config", "anthropic", "--secret", ps+"=env:PLC_PRJ")
	if r := op1.Op(t, "project", "launch", proj, "--name", sess, "--", "standin env-digest PLC_CFG"); r.Exit != 0 {
		t.Fatalf("project launch: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "kill", sess) })
	if w := op1.Op(t, "wait", sess, "--timeout", "30s"); w.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", w.Exit, w.Stdout, w.Stderr)
	}
	ls := op1.Op(t, "ps", "local", "--json")
	var doc struct {
		Sessions []struct {
			Name   string `json:"name"`
			Config string `json:"config"`
		} `json:"sessions"`
	}
	ls.JSON(t, &doc)
	found := false
	for _, s := range doc.Sessions {
		if s.Name == sess {
			found = true
			if s.Config != "anthropic" {
				t.Fatalf("ps row config %q, want anthropic", s.Config)
			}
		}
	}
	if !found {
		t.Fatalf("session %s is not in ps", sess)
	}
	cfgSum, prjSum := sha256.Sum256([]byte(cv)), sha256.Sum256([]byte(pv))
	if p := op1.Op(t, "peek", sess, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, "env:PLC_CFG:"+hex.EncodeToString(cfgSum[:])) {
		t.Fatalf("the project's session does not hold the configuration's secret: exit %d: %s", p.Exit, p.Stdout)
	}
	if r := op1.Op(t, "send", sess, "standin env-digest PLC_PRJ"); r.Exit != 0 {
		t.Fatalf("send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op1.WaitState(t, sess, "idle")
	if p := op1.Op(t, "peek", sess, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, "env:PLC_PRJ:"+hex.EncodeToString(prjSum[:])) {
		t.Fatalf("the project's own secret is missing next to the configuration's: exit %d: %s", p.Exit, p.Stdout)
	}
}

func launchWithProjectConfig(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool, proj := toolWithConfigs(t, op1), fx.Name(t, "plpc")
	must := func(r fx.Result, what string) {
		t.Helper()
		if r.Exit != 0 {
			t.Fatalf("%s: exit %d: %s%s", what, r.Exit, r.Stdout, r.Stderr)
		}
	}
	must(op1.Op(t, "tool", "config", "add", tool, "c1", "--model", "m1"), "global config add")
	create(t, op1, proj, "--dir", t.TempDir(), "--tool", tool, "--config", "c1")
	must(op1.Op(t, "tool", "config", "add", tool, "c1", "--project", proj, "--model", "m2"), "project config add")
	if sr := op1.Op(t, "project", "show", proj, "--json"); sr.Exit != 0 || !strings.Contains(sr.Stdout, `"configs"`) || !strings.Contains(sr.Stdout, `"m2"`) {
		t.Fatalf("project show configs: exit %d: %s%s", sr.Exit, sr.Stdout, sr.Stderr)
	}
	checkModel := func(sess, want string) string {
		t.Helper()
		if sess == "" {
			sess = fx.Name(t, "plpw")
			must(op1.Op(t, "project", "launch", proj, "--name", sess), "project launch")
			t.Cleanup(func() { op1.Op(t, "kill", sess) })
		}
		op1.WaitState(t, sess, "idle")
		var doc struct {
			Sessions []struct {
				Name   string
				Launch struct{ Argv []string }
			}
		}
		op1.Op(t, "ps", "local", "--launch", "--json").JSON(t, &doc)
		for _, s := range doc.Sessions {
			if s.Name == sess {
				if n := len(s.Launch.Argv); n < 2 || s.Launch.Argv[n-2] != "--model" || s.Launch.Argv[n-1] != want {
					t.Fatalf("argv %v does not end with --model %s", s.Launch.Argv, want)
				}
				return sess
			}
		}
		t.Fatalf("session %s not in ps", sess)
		return sess
	}
	s1 := checkModel("", "m2")
	must(op1.Op(t, "stop", s1), "stop")
	op1.WaitState(t, s1, "exited")
	must(op1.Op(t, "resume", s1), "resume")
	checkModel(s1, "m2")
	must(op1.Op(t, "tool", "config", "rm", tool, "c1", "--project", proj), "project config rm")
	checkModel("", "m1")
}

// evidence: op project launch box/<project> answered "no such project" for a project set once on the root,
// because it read the peer's empty registry; the page route already started it.
// Criteria 1, 2: the peer holds no project. A git-backed root project that binds a secret starts on the peer in
// <workdir>/<project> with the variable unset there, and with one clone.
func TestProjectLaunchOnPeerFromRoot(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim, rec := t.TempDir(), t.TempDir()
	script := "#!/bin/sh\nfor a in \"$@\"; do prev=\"$last\"; last=\"$a\"; [ \"$a\" = clone ] && c=1; done\n" +
		"if [ -n \"$c\" ]; then echo clone >> '" + rec + "/calls'\n" +
		"'" + real + "' init -q -b main \"$last\" && '" + real + "' -C \"$last\" remote add origin \"$prev\" &&\n" +
		"exec '" + real + "' -C \"$last\" -c user.name=t -c user.email=t@t commit -q --allow-empty -m init; fi\n" +
		"exec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shim, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	net := fx.LoopNet(t.TempDir())
	root := f.StartNode(t, "op4", net)
	peer := f.StartNode(t, "op4", net, fx.Env("PATH", shim+":"+os.Getenv("PATH")))
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(peer.Home, ".op", "workers.json"), []byte(`{"workdir":"`+work+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	proj, sec, value := fx.Name(t, "plr"), fx.Name(t, "plrs"), fx.Name(t, "optest-fake")
	addSecret(t, root, sec, value)
	create(t, root, proj, "--scope", "global", "--tool", "claude", "--git-url", "https://github.com/acme/app",
		"--git-branch", "main", "--secret", sec+"=env:PLR_VAR")
	sess := fx.Name(t, "plrw")
	r := root.Op(t, "project", "launch", peer.Name+"/"+proj, "--name", sess, "--", "standin env-digest PLR_VAR")
	if r.Exit != 0 {
		t.Fatalf("project launch on a peer that holds no project: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { peer.Op(t, "kill", sess) })
	peer.WaitState(t, sess, "idle")
	ps := root.Op(t, "ps", peer.Name, "--json")
	var doc struct {
		Sessions []struct {
			Name string `json:"name"`
			Dir  string `json:"dir"`
		} `json:"sessions"`
	}
	ps.JSON(t, &doc)
	dir := ""
	for _, s := range doc.Sessions {
		if s.Name == sess {
			dir = s.Dir
		}
	}
	if want := filepath.Join(work, proj); dir != want {
		t.Fatalf("the peer's session %s has folder %q, want %q", sess, dir, want)
	}
	if calls, _ := os.ReadFile(filepath.Join(rec, "calls")); strings.Count(string(calls), "clone") != 1 {
		t.Fatalf("want one clone on the peer, got calls %q", calls)
	}
	// Criterion 2: no secret reached the peer, so the variable is unset in the session.
	if p := peer.Op(t, "peek", sess, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, "env:PLR_VAR:unset") {
		t.Fatalf("PLR_VAR is not unset in the peer's session: peek exit %d: %s", p.Exit, p.Stdout)
	}
	if strings.Contains(r.Stdout+r.Stderr, value) {
		t.Fatal("a secret value appeared in op output")
	}
}
