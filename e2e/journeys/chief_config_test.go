package journeys

// journey: chief config held in memory
// owns: internal/chiefpin/, internal/fleet/, internal/cli/node/node_set.go, internal/cli/node/node_top.go, internal/hosts/hosts.go, internal/project/project.go, internal/cli/project/project.go, internal/cli/project/launch.go, internal/session/project_start.go, internal/template/template.go, internal/workers/workers.go, internal/software/software.go

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	netpkg "net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestJourneyChiefConfig(t *testing.T) {
	f := fx.Load(t)
	lateBin := t.TempDir()
	opc := f.StartNode(t, "opc", fx.NoJoin())
	opn := f.StartNode(t, "opn", fx.NoJoin(), fx.NoTool(), fx.Env("PATH", lateBin+string(os.PathListSeparator)+os.Getenv("PATH")))
	// Their own loop network: the fixture chief on op1 is not on it, so opn can find only opc.
	net := filepath.Join(fx.Root(), "net-"+fx.Name(t, "cn"))
	for _, j := range []struct {
		n   *fx.Node
		tag string
	}{{opc, "tag:op-chief"}, {opn, "tag:op"}} {
		if r := j.n.Op(t, "node", "join", "--loop", net, "--name", j.n.Name, "--tag", j.tag); r.Exit != 0 {
			t.Fatalf("join %s: exit %d: %s%s", j.n.Name, r.Exit, r.Stdout, r.Stderr)
		}
	}
	// The chief's row of the node, with its isolation record: without one the node starts no worker.
	if r := opc.Op(t, "container", "add", "node", opn.Name); r.Exit != 0 {
		t.Fatalf("container add node %s: exit %d: %s%s", opn.Name, r.Exit, r.Stdout, r.Stderr)
	}
	if r := opc.Op(t, "node", "set", opn.Name, "--isolation", "host", "--offers", "container=docker"); r.Exit != 0 {
		t.Fatalf("node set %s --isolation: exit %d: %s%s", opn.Name, r.Exit, r.Stdout, r.Stderr)
	}
	tool, cfg1, cfg2 := fx.Name(t, "ctool"), "c1", "c2"
	sec, proj, sess := fx.Name(t, "csec"), fx.Name(t, "cproj"), fx.Name(t, "cw")
	value := "optest-fake-" + fx.Name(t, "v")
	dir := t.TempDir()
	ok := func(t *testing.T, r fx.Result) {
		t.Helper()
		if r.Exit != 0 {
			t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	}
	chiefDoc := func() (state, errText string) {
		r := opn.Op(t, "node", "top", "--json")
		if r.Exit != 0 {
			return "", ""
		}
		var d struct {
			Chief struct {
				State string `json:"state"`
				Error string `json:"error"`
			} `json:"chief"`
		}
		if json.Unmarshal([]byte(r.Stdout), &d) != nil {
			return "", ""
		}
		return d.Chief.State, d.Chief.Error
	}
	chiefState := func() string { s, _ := chiefDoc(); return s }
	hasConfig := func(name string) bool {
		r := opn.Op(t, "tool", "ls", "local", "--json")
		var doc struct {
			Tools []struct {
				Name    string `json:"name"`
				Configs []struct {
					Name string `json:"name"`
				} `json:"configs"`
			} `json:"tools"`
		}
		if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &doc) != nil {
			return false
		}
		for _, x := range doc.Tools {
			if x.Name != tool {
				continue
			}
			for _, c := range x.Configs {
				if c.Name == name {
					return true
				}
			}
		}
		return false
	}
	hasProject := func() bool {
		r := opn.Op(t, "project", "ls", "--json")
		var doc struct {
			Projects []struct{ Name string } `json:"projects"`
		}
		if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &doc) != nil {
			return false
		}
		for _, p := range doc.Projects {
			if p.Name == proj {
				return true
			}
		}
		return false
	}
	chiefNode := func() string {
		r := opn.Op(t, "node", "top", "--json")
		var d struct {
			Chief struct {
				Node string `json:"node"`
			} `json:"chief"`
		}
		if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &d) != nil {
			return ""
		}
		return d.Chief.Node
	}
	t.Cleanup(func() { opn.Op(t, "kill", sess) })

	t.Run("1 a node with no config waits for a chief", func(t *testing.T) {
		fx.Eventually(t, 15*time.Second, func() bool { return chiefState() == "waiting" })
	})
	t.Run("2 start chiefs and the node takes its config into memory", func(t *testing.T) {
		ok(t, opc.Op(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(opc.Home, "chief")))
		ok(t, opc.Op(t, "start", "chief"))
		ok(t, opc.Op(t, "tool", "add", "local", tool, "--adapter", "claude", "--path", f.Standin))
		ok(t, opc.Op(t, "tool", "config", "add", tool, cfg1))
		ok(t, opc.OpStdin(t, value+"\n", "secret", "add", sec))
		ok(t, opc.Op(t, "project", "create", proj, "--scope", "local", "--node", opn.Name, "--dir", dir, "--tool", tool, "--secret", sec+"=env:CC_SECRET"))
		fx.Eventually(t, 30*time.Second, func() bool { return chiefState() == "synced" })
		if got := chiefNode(); got != opc.Name {
			t.Fatalf("chief.node %q, want %q", got, opc.Name)
		}
		fx.Eventually(t, 15*time.Second, func() bool { return hasConfig(cfg1) && hasProject() })
		// The chief shows what the node reported in its pulls.
		fx.Eventually(t, 30*time.Second, func() bool {
			r := opc.Op(t, "node", "ls", "--json")
			var d struct {
				Hosts []struct {
					Name  string `json:"name"`
					Facts struct {
						OpVersion string                  `json:"op_version"`
						Tools     []struct{ Name string } `json:"tools"`
					} `json:"facts"`
				} `json:"hosts"`
			}
			if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &d) != nil {
				return false
			}
			for _, h := range d.Hosts {
				if h.Name != opn.Name || h.Facts.OpVersion == "" {
					continue
				}
				for _, x := range h.Facts.Tools {
					if x.Name == tool {
						return true
					}
				}
			}
			return false
		})

		ok(t, opn.Op(t, "project", "launch", proj, "--name", sess, "--", "standin env-digest CC_SECRET"))
		ok(t, opn.Op(t, "wait", sess, "--timeout", "30s"))
		sum := sha256.Sum256([]byte(value))
		want := "env:CC_SECRET:" + hex.EncodeToString(sum[:])
		if p := opn.Op(t, "peek", sess, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, want) {
			t.Fatalf("the session on the node does not hold CC_SECRET (digest compare): peek exit %d", p.Exit)
		}

		state := filepath.Join(opn.Home, ".op")
		if _, err := os.Stat(filepath.Join(state, "projects.json")); err == nil {
			t.Fatal("the node wrote projects.json")
		}
		filepath.WalkDir(state, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			if b, e := os.ReadFile(path); e == nil && strings.Contains(string(b), value) {
				t.Errorf("a file under the node's state folder holds the secret value: %s", path)
			}
			return nil
		})
	})
	t.Run("3 a config edit on the chief reaches the node", func(t *testing.T) {
		ok(t, opc.Op(t, "tool", "config", "add", tool, cfg2))
		fx.Eventually(t, 15*time.Second, func() bool { return hasConfig(cfg2) })
		hasSecret := func() bool {
			r := opn.Op(t, "secret", "ls", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"`+sec+`"`)
		}
		fx.Eventually(t, 15*time.Second, hasSecret)
		ok(t, opc.Op(t, "tool", "config", "rm", tool, cfg2))
		ok(t, opc.Op(t, "secret", "rm", sec, "--yes"))
		fx.Eventually(t, 15*time.Second, func() bool { return !hasConfig(cfg2) })
		fx.Eventually(t, 15*time.Second, func() bool { return !hasSecret() })
		// A template edit on the chief reaches the node's copy.
		tq := fx.Name(t, "ctq")
		t.Cleanup(func() { opc.Op(t, "template", "destroy", tq) })
		ok(t, opc.Op(t, "template", "create", tq))
		ok(t, opc.Op(t, "template", "add", tq, "git"))
		recipe := func(n *fx.Node) (r struct {
			Software []struct {
				Name string `json:"name"`
			} `json:"software"`
			Recipe string `json:"recipe"`
		}) {
			if s := n.Op(t, "template", "show", tq, "--json"); s.Exit == 0 {
				_ = json.Unmarshal([]byte(s.Stdout), &r)
			}
			return r
		}
		fx.Eventually(t, 15*time.Second, func() bool {
			c, n := recipe(opc), recipe(opn)
			return n.Recipe != "" && n.Recipe == c.Recipe && len(n.Software) == 1 && n.Software[0].Name == "git"
		})
	})
	t.Run("3b the chief adds a global tool", func(t *testing.T) {
		t9 := fx.Name(t, "ct9")
		ok(t, opc.Op(t, "tool", "add", "local", t9, "--adapter", "claude", "--path", f.Standin))
		fx.Eventually(t, 15*time.Second, func() bool {
			r := opn.Op(t, "tool", "ls", "local", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"`+t9+`"`)
		})
		// A host row written on the node does not take it off the chief's config.
		ok(t, opn.Op(t, "container", "add", "node", opc.Name))
		fx.Eventually(t, 15*time.Second, func() bool { return chiefState() == "synced" && hasConfig(cfg1) && hasProject() })
	})
	t.Run("3c a global config edit on the chief reaches the node's memory, not its files", func(t *testing.T) {
		t10 := fx.Name(t, "ct10")
		has := func(cfg string) bool {
			r := opn.Op(t, "tool", "ls", "local", "--json")
			if r.Exit != 0 {
				return false
			}
			var doc struct {
				Tools []struct {
					Name    string `json:"name"`
					Configs []struct {
						Name string `json:"name"`
					} `json:"configs"`
				} `json:"tools"`
			}
			if json.Unmarshal([]byte(r.Stdout), &doc) != nil {
				return false
			}
			for _, x := range doc.Tools {
				for _, c := range x.Configs {
					if x.Name == t10 && c.Name == cfg {
						return true
					}
				}
			}
			return false
		}
		hostsFile := filepath.Join(opn.Home, ".op", "hosts.json")
		before, beforeErr := os.Stat(hostsFile)
		ok(t, opc.Op(t, "tool", "add", "local", t10, "--adapter", "pi", "--path", f.Standin))
		ok(t, opc.Op(t, "tool", "config", "add", t10, "c1"))
		fx.Eventually(t, 15*time.Second, func() bool { return has("c1") })
		// A configuration travels whole: {home} in its env is copied as typed, and its files reach opn by the pull.
		src := filepath.Join(t.TempDir(), "m.json")
		envFile := filepath.Join(t.TempDir(), "env.jsonl")
		models := "{\"providers\":{}}\n"
		if err := os.WriteFile(src, []byte(models), 0o600); err != nil {
			t.Fatal(err)
		}
		ok(t, opc.Op(t, "tool", "config", "add", t10, "c3", "--env", "OPTEST_COPY={home}/x", "--env", "STANDIN_ENV_FILE="+envFile, "--file", "models.json="+src))
		ok(t, opc.Op(t, "tool", "config", "default", t10, "c3"))
		ok(t, opc.Op(t, "tool", "config", "rm", t10, "c1"))
		fx.Eventually(t, 15*time.Second, func() bool { return has("c3") && !has("c1") })
		s3 := fx.Name(t, "cw3")
		t.Cleanup(func() { opn.Op(t, "kill", s3) })
		ok(t, opn.Op(t, "start", "local", t10, "--config", "c3", "--dir", dir, "--name", s3, "--", "standin env-digest CC_NONE"))
		ok(t, opn.Op(t, "wait", s3, "--timeout", "30s"))
		// A pi start runs the stand-in as a process; its launch environment is in the env file.
		want := opn.Home + "/x"
		fx.Eventually(t, 15*time.Second, func() bool {
			b, _ := os.ReadFile(envFile)
			lines := strings.Split(strings.TrimSpace(string(b)), "\n")
			var env map[string]string
			return json.Unmarshal([]byte(lines[len(lines)-1]), &env) == nil && env["OPTEST_COPY"] == want
		})
		if b, err := os.ReadFile(filepath.Join(opn.Home, ".op", "sessions", s3, "tool-config", "models.json")); err != nil || string(b) != models {
			t.Fatalf("the node did not write models.json for the pulled configuration: %q, %v", b, err)
		}
		after, afterErr := os.Stat(hostsFile)
		if (beforeErr == nil) != (afterErr == nil) || (beforeErr == nil && !after.ModTime().Equal(before.ModTime())) {
			t.Fatalf("the pinned node's hosts.json changed: %v/%v", beforeErr, afterErr)
		}
	})
	t.Run("3d chief startup folds legacy row tools into the global record", func(t *testing.T) {
		piTool, hpath := fx.Name(t, "cpi"), filepath.Join(opc.Home, ".op", "hosts.json")
		ok(t, opc.Op(t, "tool", "add", "local", piTool, "--adapter", "pi", "--path", f.Standin))
		ok(t, opc.Op(t, "tool", "config", "add", piTool, "ubuntu", "--model", "m1"))
		ok(t, opc.Op(t, "node", "down"))
		var hf map[string]any
		b, _ := os.ReadFile(hpath)
		_ = json.Unmarshal(b, &hf)
		hostsList := hf["hosts"].([]any)
		for _, raw := range hostsList {
			if m, _ := raw.(map[string]any); m["name"] == opn.Name {
				m["tools"] = []any{map[string]any{"name": piTool, "adapter": "pi", "path": f.Standin}}
			}
		}
		hf["hosts"] = append(hostsList, map[string]any{
			"name": "legacy-node", "kind": "node",
			"tools": []any{map[string]any{"name": piTool, "adapter": "pi", "path": f.Standin, "configs": []any{map[string]any{"name": "c9", "model": "m9"}}}},
		})
		b, _ = json.Marshal(hf)
		_ = os.WriteFile(hpath, b, 0o600)
		ok(t, opc.Op(t, "node", "up"))
		ok(t, opc.Op(t, "start", "chief"))
		if r := opc.Op(t, "tool", "ls", "--json"); r.Exit != 0 || !strings.Contains(r.Stdout, `"c9"`) || !strings.Contains(r.Stdout, `"m9"`) {
			t.Fatalf("tool ls after fold lacks c9/m9: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		if m, _ := filepath.Glob(filepath.Join(opc.Home, ".op", "hosts.json.pre-global-tools*")); len(m) == 0 {
			t.Fatal("missing hosts.json.pre-global-tools backup after chief startup")
		}
		fx.Eventually(t, 30*time.Second, func() bool { return chiefState() == "synced" })
		ok(t, opc.Op(t, "node", "sync", opn.Name))
		s9 := fx.Name(t, "cw9")
		t.Cleanup(func() { opn.Op(t, "kill", s9) })
		ok(t, opc.Op(t, "start", opn.Name, piTool, "--config", "ubuntu", "--dir", dir, "--name", s9))
		opn.WaitState(t, s9, "idle")
	})
	t.Run("3e a tool installed into the node after it started is seen on the next sync", func(t *testing.T) {
		lateTool := fx.Name(t, "late")
		chiefPath := filepath.Join(t.TempDir(), lateTool)
		if err := os.Symlink(f.Standin, chiefPath); err != nil {
			t.Fatal(err)
		}
		ok(t, opc.Op(t, "tool", "add", "local", lateTool, "--adapter", "claude", "--path", chiefPath))
		if err := os.Remove(chiefPath); err != nil {
			t.Fatal(err)
		}
		// Bump the chief's revision so the first sync is a full pull and the node keeps the raw tool list.
		ok(t, opc.Op(t, "tool", "config", "add", lateTool, "c0"))
		ok(t, opc.Op(t, "node", "sync", opn.Name))
		// The chief's recorded path is gone on the node, so the sync drops the tool.
		r := opn.Op(t, "tool", "ls", "local", "--json")
		ok(t, r)
		if strings.Contains(r.Stdout, lateTool) {
			t.Fatalf("op tool ls lists %s though its recorded path is gone: %s", lateTool, r.Stdout)
		}
		// Now install it into the node's PATH: no restart, no edit on the chief.
		if err := os.Symlink(f.Standin, filepath.Join(lateBin, lateTool)); err != nil {
			t.Fatal(err)
		}
		ok(t, opc.Op(t, "node", "sync", opn.Name))
		r = opn.Op(t, "tool", "ls", "local", "--json")
		ok(t, r)
		if !strings.Contains(r.Stdout, `"`+filepath.Join(lateBin, lateTool)+`"`) {
			t.Fatalf("op tool ls does not list %s at %s: %s", lateTool, filepath.Join(lateBin, lateTool), r.Stdout)
		}
		r = opc.Op(t, "node", "ls", "--json")
		ok(t, r)
		var d struct {
			Hosts []struct {
				Name  string `json:"name"`
				Facts struct {
					Tools []struct {
						Name    string `json:"name"`
						Version string `json:"version"`
					} `json:"tools"`
				} `json:"facts"`
			} `json:"hosts"`
		}
		r.JSON(t, &d)
		found := false
		for _, h := range d.Hosts {
			if h.Name != opn.Name {
				continue
			}
			for _, x := range h.Facts.Tools {
				if x.Name == lateTool && x.Version != "" {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("op node ls shows no version for %s under %s: %s", lateTool, opn.Name, r.Stdout)
		}
	})
	t.Run("4 the node keeps working when the chief goes away", func(t *testing.T) {
		ok(t, opc.Op(t, "node", "down"))
		// The pull is every 10 minutes: run it now, so the node sees the chief gone.
		opn.Op(t, "node", "jobs", "run", "sync") // fails: no chief answers, and the status records it
		// The node has seen the chief go: it waits again with an error, and keeps the copy it holds.
		fx.Eventually(t, 30*time.Second, func() bool { s, e := chiefDoc(); return s == "waiting" && e != "" })
		if !hasProject() {
			t.Fatal("the node lost its project when the chief went down")
		}
	})
	t.Run("5 a node that was down during a change has it after it starts", func(t *testing.T) {
		ok(t, opc.Op(t, "node", "up"))
		ok(t, opc.Op(t, "start", "chief"))
		fx.Eventually(t, 30*time.Second, func() bool { return chiefState() == "synced" })
		ok(t, opn.Op(t, "node", "down"))
		ok(t, opc.Op(t, "tool", "config", "add", tool, "c5"))
		ok(t, opn.Op(t, "node", "up"))
		fx.Eventually(t, 30*time.Second, func() bool { return hasConfig("c5") })
	})
	t.Run("5b a node-scoped project and its secret reach only that node", func(t *testing.T) {
		hsec, nsec, nproj := fx.Name(t, "chsec"), fx.Name(t, "cnsec"), fx.Name(t, "cnproj")
		nval := "optest-node-" + fx.Name(t, "nv")
		ndir, ndir2 := filepath.Join(opn.Home, "nproj1"), filepath.Join(opn.Home, "nproj2")
		ok(t, opc.OpStdin(t, "optest-host-val\n", "secret", "add", hsec))
		ok(t, opc.Op(t, "container", "set", "local", "--secret", hsec+"=env:HOST_ONLY_SEC"))
		ok(t, opc.OpStdin(t, nval+"\n", "secret", "add", nsec))
		ok(t, opn.Op(t, "node", "down"))
		ok(t, opc.Op(t, "project", "create", nproj, "--scope", "local", "--node", opn.Name, "--dir", "~/nproj1", "--tool", tool, "--secret", nsec+"=env:NODE_SEC", "--json"))
		gproj, gun := fx.Name(t, "cgproj"), fx.Name(t, "cgun")
		ok(t, opc.Op(t, "project", "create", gproj, "--scope", "global", "--git-url", "https://github.com/acme/app", "--tool", tool, "--nodes", opn.Name))
		ok(t, opc.Op(t, "project", "create", gun, "--scope", "global", "--git-url", "https://github.com/acme/app", "--tool", tool))
		if r := opc.Op(t, "project", "show", nproj, "--json"); r.Exit != 0 || !strings.Contains(r.Stdout, `"node":"`+opn.Name+`"`) || !strings.Contains(r.Stdout, `"dir":"~/nproj1"`) {
			t.Fatalf("show --json: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		for _, args := range [][]string{{"project", "show", nproj}, {"project", "ls"}} {
			if r := opc.Op(t, args...); r.Exit != 0 || !strings.Contains(r.Stdout, "node: "+opn.Name) {
				t.Fatalf("%v: exit %d: %s%s", args, r.Exit, r.Stdout, r.Stderr)
			}
		}
		if err := os.MkdirAll(ndir, 0o755); err != nil {
			t.Fatal(err)
		}
		ok(t, opn.Op(t, "node", "up"))
		opn2 := f.StartNode(t, "opn2", fx.NoJoin(), fx.NoTool())
		ok(t, opn2.Op(t, "node", "join", "--loop", net, "--name", opn2.Name, "--tag", "tag:op"))
		listed := func(n *fx.Node, kind, name string, want bool) bool {
			r := n.Op(t, kind, "ls", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"`+name+`"`) == want
		}
		fx.Eventually(t, 30*time.Second, func() bool {
			return listed(opn, "project", nproj, true) && listed(opn, "project", gproj, true) && listed(opn, "secret", nsec, true)
		})
		if !listed(opn, "project", gun, false) {
			t.Fatalf("opn received unassigned global project %s", gun)
		}
		fx.Eventually(t, 30*time.Second, func() bool {
			r := opn2.Op(t, "tool", "ls", "local", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"`+tool+`"`)
		})
		if !listed(opn2, "project", nproj, false) || !listed(opn2, "project", gproj, false) || !listed(opn2, "secret", nsec, false) {
			t.Fatalf("opn2 received project or secret assigned only to %s (or list failed)", opn.Name)
		}
		w1, w2 := fx.Name(t, "cnw1"), fx.Name(t, "cnw2")
		t.Cleanup(func() { opn.Op(t, "kill", w1); opn.Op(t, "kill", w2) })
		nsum := sha256.Sum256([]byte(nval))
		wantEnv := "env:NODE_SEC:" + hex.EncodeToString(nsum[:])
		probe := "standin env-digest NODE_SEC\nstandin sh printf 'dir:%s host:%s' \"$PWD\" \"$([ -z \"${HOST_ONLY_SEC+x}\" ] && echo unset || echo set)\""
		for _, lc := range []struct {
			caller *fx.Node
			target string
			sess   string
		}{{opc, opn.Name + "/" + nproj, w1}, {opn, nproj, w2}} {
			ok(t, lc.caller.Op(t, "project", "launch", lc.target, "--name", lc.sess, "--", probe))
			ok(t, opn.Op(t, "wait", lc.sess, "--timeout", "30s"))
			if p := opn.Op(t, "peek", lc.sess, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, wantEnv) || !strings.Contains(p.Stdout, "dir:"+ndir) || !strings.Contains(p.Stdout, "host:unset") {
				t.Fatalf("launch %s: exit %d: %s", lc.target, p.Exit, p.Stdout)
			}
		}
		ok(t, opc.Op(t, "project", "set", nproj, "--dir", ndir2))
		fx.Eventually(t, 15*time.Second, func() bool {
			r := opn.Op(t, "project", "show", nproj, "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"dir":"`+ndir2+`"`)
		})
		ok(t, opc.Op(t, "project", "rm", nproj))
		fx.Eventually(t, 15*time.Second, func() bool { return listed(opn, "project", nproj, false) && listed(opn, "secret", nsec, false) })
	})
	t.Run("6 the chief sets the node's isolation, and the node learns it by a pull", func(t *testing.T) {
		workers := func(n *fx.Node, args ...string) string {
			r := n.Op(t, append([]string{"node", "show", "--json"}, args...)...)
			var d struct {
				Workers   string `json:"workers"`
				Isolation *struct {
					Minimum string `json:"minimum"`
				} `json:"isolation"`
			}
			if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &d) != nil {
				t.Fatalf("node show %v on %s: exit %d: %s%s", args, n.Name, r.Exit, r.Stdout, r.Stderr)
			}
			if d.Isolation != nil {
				return d.Isolation.Minimum
			}
			return d.Workers
		}
		ok(t, opc.Op(t, "node", "set", opn.Name, "--isolation", "container", "--offers", "container=docker"))
		ok(t, opn.Op(t, "node", "jobs", "run", "sync"))
		if got := workers(opc, "--host", opn.Name); got != "container" {
			t.Fatalf("node show --host %s: workers %q, want container", opn.Name, got)
		}
		// The chief keeps its own minimum.
		if got, own := workers(opn), workers(opc); got != "container" || own != "host" {
			t.Fatalf("after a pull: node %q, chief %q, want container and host", got, own)
		}
	})
	t.Run("7 the tag:op-chief chief is believed", func(t *testing.T) {
		b, err := os.ReadFile(filepath.Join(net, "op-"+opn.Name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		var rec struct{ Ports map[string]int }
		if err := json.Unmarshal(b, &rec); err != nil || rec.Ports["7180"] == 0 {
			t.Fatalf("no 7180 in %s: %v", b, err)
		}
		c, err := netpkg.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", rec.Ports["7180"]), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(15 * time.Second))
		fmt.Fprintf(c, "opnet1 op-%s\n{\"id\":\"1\",\"type\":\"request\",\"method\":\"hello\",\"params\":{\"proto\":9,\"min_proto\":9,\"role\":\"chief\",\"chief_node\":true,\"node\":%q}}\n", opc.Name, opc.Name)
		line, err := bufio.NewReader(c).ReadBytes('\n')
		if err != nil {
			t.Fatalf("hello: %v", err)
		}
		var d struct {
			Result struct {
				Caller struct {
					Role string   `json:"role"`
					Tags []string `json:"tags"`
				} `json:"caller"`
			} `json:"result"`
		}
		if err := json.Unmarshal(line, &d); err != nil {
			t.Fatalf("hello reply %q: %v", line, err)
		}
		if got := d.Result.Caller; got.Role != "chief" || !slices.Contains(got.Tags, "tag:op-chief") {
			t.Fatalf("caller = %+v, want role=chief tags containing tag:op-chief", got)
		}
	})
}
