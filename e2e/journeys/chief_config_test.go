package journeys

// journey: chief config held in memory
// owns: internal/chiefpin/, internal/fleet/, internal/cli/node/node_set.go, internal/cli/node/node_top.go, internal/hosts/hosts.go, internal/project/project.go, internal/cli/project/project.go, internal/cli/project/launch.go, internal/session/project_start.go, internal/workers/workers.go

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	netpkg "net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/fx/passkey"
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
		j.n.MustOp(t, "node", "join", "--loop", net, "--name", j.n.Name, "--tag", j.tag)
	}
	// The chief's row of the node, with its isolation record: without one the node starts no worker.
	opc.MustOp(t, "container", "add", "node", opn.Name)
	opc.MustOp(t, "node", "set", opn.Name, "--isolation", "host", "--offers", "container=driver:docker")
	tool, cfg1, cfg2 := fx.Name(t, "ctool"), "c1", "c2"
	sec, proj, sess := fx.Name(t, "csec"), fx.Name(t, "cproj"), fx.Name(t, "cw")
	value := "optest-fake-" + fx.Name(t, "v")
	dir := t.TempDir()
	chiefDocOf := func(n *fx.Node) (state, errText string) {
		r := n.Op(t, "node", "top", "--json")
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
	chiefDoc := func() (string, string) { return chiefDocOf(opn) }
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
		opc.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(opc.Home, "chief"))
		opc.MustOp(t, "start", "chief")
		opc.MustOp(t, "tool", "add", "local", tool, "--adapter", "claude", "--path", f.Standin)
		opc.MustOp(t, "tool", "config", "add", tool, cfg1)
		opc.MustOpStdin(t, value+"\n", "secret", "add", sec)
		opc.MustOp(t, "project", "create", proj, "--scope", "local", "--node", opn.Name, "--dir", dir, "--tool", tool, "--secret", sec+"=env:CC_SECRET")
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

		opn.MustOp(t, "project", "launch", proj, "--name", sess, "--", "standin env-digest CC_SECRET")
		opn.MustOp(t, "wait", sess, "--timeout", "30s")
		sum := sha256.Sum256([]byte(value))
		want := "env:CC_SECRET:" + hex.EncodeToString(sum[:])
		if p := opn.Op(t, "peek", sess, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, want) {
			t.Fatalf("the session on the node does not hold CC_SECRET (digest compare): peek exit %d", p.Exit)
		}

		state := filepath.Join(opn.Home, ".op")
		if _, err := os.Stat(filepath.Join(state, "projects.json")); err == nil {
			t.Fatal("the node wrote projects.json")
		}
		fx.AssertNoSecretLeak(t, state, value)
	})
	t.Run("3 a config edit on the chief reaches the node", func(t *testing.T) {
		opc.MustOp(t, "tool", "config", "add", tool, cfg2)
		fx.Eventually(t, 15*time.Second, func() bool { return hasConfig(cfg2) })
		hasSecret := func() bool {
			r := opn.Op(t, "secret", "ls", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"`+sec+`"`)
		}
		fx.Eventually(t, 15*time.Second, hasSecret)
		opc.MustOp(t, "tool", "config", "rm", tool, cfg2)
		opc.MustOp(t, "secret", "rm", sec, "--yes")
		fx.Eventually(t, 15*time.Second, func() bool { return !hasConfig(cfg2) })
		fx.Eventually(t, 15*time.Second, func() bool { return !hasSecret() })
	})
	// The bundle a follower serves on its node pipe carries none of the retired template fields.
	t.Run("3a config.get omits retired fields", func(t *testing.T) {
		r := opn.OpStdin(t, `{"id":"1","type":"request","method":"hello","params":{"proto":9,"min_proto":9,"op_version":"","commit":""}}`+"\n"+
			`{"id":"2","type":"request","method":"config.get","params":{}}`+"\n", "node", "pipe")
		var reply string
		for _, line := range strings.Split(r.Stdout, "\n") {
			if strings.Contains(line, `"id":"2"`) {
				reply = line
			}
		}
		if !strings.Contains(reply, `"type":"response"`) || !strings.Contains(reply, `"projects"`) {
			t.Fatalf("config.get over the node pipe: no bundle in %q%s", r.Stdout, r.Stderr)
		}
		for _, k := range []string{"templates", "software", "worker_template"} {
			if strings.Contains(reply, `"`+k+`"`) {
				t.Fatalf("config.get reply holds retired key %s: %s", k, reply)
			}
		}
	})
	t.Run("3b the chief adds a global tool", func(t *testing.T) {
		t9 := fx.Name(t, "ct9")
		opc.MustOp(t, "tool", "add", "local", t9, "--adapter", "claude", "--path", f.Standin)
		fx.Eventually(t, 15*time.Second, func() bool {
			r := opn.Op(t, "tool", "ls", "local", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"`+t9+`"`)
		})
		// A host row written on the node does not take it off the chief's config.
		opn.MustOp(t, "container", "add", "node", opc.Name)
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
		opc.MustOp(t, "tool", "add", "local", t10, "--adapter", "pi", "--path", f.Standin)
		opc.MustOp(t, "tool", "config", "add", t10, "c1")
		fx.Eventually(t, 15*time.Second, func() bool { return has("c1") })
		// A configuration travels whole: {home} in its env is copied as typed, and its files reach opn by the pull.
		src := filepath.Join(t.TempDir(), "m.json")
		envFile := filepath.Join(t.TempDir(), "env.jsonl")
		models := "{\"providers\":{}}\n"
		if err := os.WriteFile(src, []byte(models), 0o600); err != nil {
			t.Fatal(err)
		}
		opc.MustOp(t, "tool", "config", "add", t10, "c3", "--env", "OPTEST_COPY={home}/x", "--env", "STANDIN_ENV_FILE="+envFile, "--file", "models.json="+src)
		opc.MustOp(t, "tool", "config", "default", t10, "c3")
		opc.MustOp(t, "tool", "config", "rm", t10, "c1")
		fx.Eventually(t, 15*time.Second, func() bool { return has("c3") && !has("c1") })
		s3 := fx.Name(t, "cw3")
		t.Cleanup(func() { opn.Op(t, "kill", s3) })
		opn.MustOp(t, "start", "local", t10, "--config", "c3", "--dir", dir, "--name", s3, "--", "standin env-digest CC_NONE")
		opn.MustOp(t, "wait", s3, "--timeout", "30s")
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
		opc.MustOp(t, "tool", "add", "local", piTool, "--adapter", "pi", "--path", f.Standin)
		opc.MustOp(t, "tool", "config", "add", piTool, "ubuntu", "--model", "m1")
		opc.MustOp(t, "node", "down")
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
		opc.MustOp(t, "node", "up")
		opc.MustOp(t, "start", "chief")
		if r := opc.Op(t, "tool", "ls", "--json"); r.Exit != 0 || !strings.Contains(r.Stdout, `"c9"`) || !strings.Contains(r.Stdout, `"m9"`) {
			t.Fatalf("tool ls after fold lacks c9/m9: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		if m, _ := filepath.Glob(filepath.Join(opc.Home, ".op", "hosts.json.pre-global-tools*")); len(m) == 0 {
			t.Fatal("missing hosts.json.pre-global-tools backup after chief startup")
		}
		fx.Eventually(t, 30*time.Second, func() bool { return chiefState() == "synced" })
		opc.MustOp(t, "node", "sync", opn.Name)
		s9 := fx.Name(t, "cw9")
		t.Cleanup(func() { opn.Op(t, "kill", s9) })
		opc.MustOp(t, "start", opn.Name, piTool, "--config", "ubuntu", "--dir", dir, "--name", s9)
		opn.WaitState(t, s9, "idle")
	})
	t.Run("3e a tool installed into the node after it started is seen on the next sync", func(t *testing.T) {
		lateTool := fx.Name(t, "late")
		chiefPath := filepath.Join(t.TempDir(), lateTool)
		if err := os.Symlink(f.Standin, chiefPath); err != nil {
			t.Fatal(err)
		}
		opc.MustOp(t, "tool", "add", "local", lateTool, "--adapter", "claude", "--path", chiefPath)
		if err := os.Remove(chiefPath); err != nil {
			t.Fatal(err)
		}
		// Bump the chief's revision so the first sync is a full pull and the node keeps the raw tool list.
		opc.MustOp(t, "tool", "config", "add", lateTool, "c0")
		opc.MustOp(t, "node", "sync", opn.Name)
		// The chief's recorded path is gone on the node, so the sync drops the tool.
		r := opn.MustOp(t, "tool", "ls", "local", "--json")
		if strings.Contains(r.Stdout, lateTool) {
			t.Fatalf("op tool ls lists %s though its recorded path is gone: %s", lateTool, r.Stdout)
		}
		// Now install it into the node's PATH: no restart, no edit on the chief.
		if err := os.Symlink(f.Standin, filepath.Join(lateBin, lateTool)); err != nil {
			t.Fatal(err)
		}
		opc.MustOp(t, "node", "sync", opn.Name)
		r = opn.MustOp(t, "tool", "ls", "local", "--json")
		if !strings.Contains(r.Stdout, `"`+filepath.Join(lateBin, lateTool)+`"`) {
			t.Fatalf("op tool ls does not list %s at %s: %s", lateTool, filepath.Join(lateBin, lateTool), r.Stdout)
		}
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
		r = opc.MustOpJSON(t, &d, "node", "ls", "--json")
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
		opc.MustOp(t, "node", "down")
		// The pull is every 10 minutes: run it now, so the node sees the chief gone.
		opn.Op(t, "node", "jobs", "run", "sync") // fails: no chief answers, and the status records it
		// The node has seen the chief go: it waits again with an error, and keeps the copy it holds.
		fx.Eventually(t, 30*time.Second, func() bool { s, e := chiefDoc(); return s == "waiting" && e != "" })
		if !hasProject() {
			t.Fatal("the node lost its project when the chief went down")
		}
	})
	t.Run("5 a node that was down during a change has it after it starts", func(t *testing.T) {
		opc.MustOp(t, "node", "up")
		opc.MustOp(t, "start", "chief")
		fx.Eventually(t, 30*time.Second, func() bool { return chiefState() == "synced" })
		opn.MustOp(t, "node", "down")
		opc.MustOp(t, "tool", "config", "add", tool, "c5")
		opn.MustOp(t, "node", "up")
		fx.Eventually(t, 30*time.Second, func() bool { return hasConfig("c5") })
	})
	t.Run("5b a node-scoped project and its secret reach only that node", func(t *testing.T) {
		hsec, nsec, nproj := fx.Name(t, "chsec"), fx.Name(t, "cnsec"), fx.Name(t, "cnproj")
		nval := "optest-node-" + fx.Name(t, "nv")
		ndir, ndir2 := filepath.Join(opn.Home, "nproj1"), filepath.Join(opn.Home, "nproj2")
		opc.MustOpStdin(t, "optest-host-val\n", "secret", "add", hsec)
		opc.MustOp(t, "container", "set", "local", "--secret", hsec+"=env:HOST_ONLY_SEC")
		opc.MustOpStdin(t, nval+"\n", "secret", "add", nsec)
		opn.MustOp(t, "node", "down")
		opc.MustOp(t, "project", "create", nproj, "--scope", "local", "--node", opn.Name, "--dir", "~/nproj1", "--tool", tool, "--secret", nsec+"=env:NODE_SEC", "--json")
		gproj, gun := fx.Name(t, "cgproj"), fx.Name(t, "cgun")
		opc.MustOp(t, "project", "create", gproj, "--scope", "global", "--git-url", "https://github.com/acme/app", "--tool", tool, "--nodes", opn.Name)
		opc.MustOp(t, "project", "create", gun, "--scope", "global", "--git-url", "https://github.com/acme/app", "--tool", tool)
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
		opn.MustOp(t, "node", "up")
		opn2 := f.StartNode(t, "opn2", fx.NoJoin(), fx.NoTool())
		opn2.MustOp(t, "node", "join", "--loop", net, "--name", opn2.Name, "--tag", "tag:op")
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
			lc.caller.MustOp(t, "project", "launch", lc.target, "--name", lc.sess, "--", probe)
			opn.MustOp(t, "wait", lc.sess, "--timeout", "30s")
			if p := opn.Op(t, "peek", lc.sess, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, wantEnv) || !strings.Contains(p.Stdout, "dir:"+ndir) || !strings.Contains(p.Stdout, "host:unset") {
				t.Fatalf("launch %s: exit %d: %s", lc.target, p.Exit, p.Stdout)
			}
		}
		opc.MustOp(t, "project", "set", nproj, "--dir", ndir2)
		fx.Eventually(t, 15*time.Second, func() bool {
			r := opn.Op(t, "project", "show", nproj, "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"dir":"`+ndir2+`"`)
		})
		opc.MustOp(t, "project", "rm", nproj)
		fx.Eventually(t, 15*time.Second, func() bool { return listed(opn, "project", nproj, false) && listed(opn, "secret", nsec, false) })
	})
	t.Run("6 the chief sets the node's isolation, and the node learns it by a pull", func(t *testing.T) {
		workers := func(n *fx.Node, args ...string) string {
			var d struct {
				Workers   string `json:"workers"`
				Isolation *struct {
					Minimum string `json:"minimum"`
				} `json:"isolation"`
			}
			n.MustOpJSON(t, &d, append([]string{"node", "show", "--json"}, args...)...)
			if d.Isolation != nil {
				return d.Isolation.Minimum
			}
			return d.Workers
		}
		opc.MustOp(t, "node", "set", opn.Name, "--isolation", "container", "--offers", "container=driver:docker")
		opn.MustOp(t, "node", "jobs", "run", "sync")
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
	// The owner's tap: the fixture passkey of the chief, signing the flow at url.
	tap := func(url string) error {
		path := filepath.Join(opc.Home, ".optest", "passkey.json")
		st, key, err := passkey.LoadKey(path)
		if err != nil {
			return err
		}
		st.Counter++
		if err := passkey.Login(url, key, st.CredID, st.Counter); err != nil {
			return err
		}
		return passkey.SaveKey(path, st)
	}
	opn2 := f.StartNode(t, "opn2", fx.NoJoin(), fx.NoTool())
	opn2.MustOp(t, "node", "join", "--loop", net, "--name", opn2.Name, "--tag", "tag:op")
	opu := f.StartNode(t, "opu", fx.NoJoin(), fx.NoTool())
	opu.MustOp(t, "node", "join", "--loop", net, "--name", opu.Name)
	opn3 := f.StartNode(t, "opn3", fx.NoJoin())
	opc.OnLoopNet(net)
	opn3.OnLoopNet(net)
	opn.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(opn.Home, "chief"))
	opn3.MustOp(t, "node", "join", "--loop", net, "--name", opn3.Name, "--tag", "tag:op")
	opc.MustOp(t, "container", "add", "node", opn3.Name)
	opc.MustOp(t, "node", "set", opn3.Name, "--isolation", "host")
	var topic struct {
		ID string `json:"id"`
	}
	t.Run("8 the owner at a tag:op terminal starts and attaches through the chief", func(t *testing.T) {
		opn.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "relay"), "--json")
		s, s2 := fx.Name(t, "rs"), fx.Name(t, "rc")
		start := func(args ...string) {
			t.Helper()
			if r := opn.RunPtyTap(t, tap, append([]string{"start"}, args...)...); r.Exit != 0 {
				t.Fatalf("op start %v: exit %d: %s", args, r.Exit, r.Stdout)
			}
		}
		start(opn3.Name, "claude", "--dir", t.TempDir(), "--name", s, "--topic", topic.ID, "--attach")
		opn3.MustPsRow(t, s)
		start(opc.Name, "claude", "--dir", t.TempDir(), "--name", s2)
		opc.MustPsRow(t, s2)

		// evidence: on an untagged pinned node, op start <peer> --attach at a terminal was refused "a peer login is raised only by a host node's own terminal caller".
		// An untagged pinned node's stamp is believed with no relay: it starts directly, with no tap.
		fx.Eventually(t, 30*time.Second, func() bool { s, _ := chiefDocOf(opu); return s == "synced" })
		s3 := fx.Name(t, "ru")
		if r := opu.RunPty(t, "start", opn3.Name, "claude", "--dir", t.TempDir(), "--name", s3, "--attach"); r.Exit != 0 || strings.Contains(r.Stdout, "url:") {
			t.Fatalf("op start from an untagged pinned node: exit %d: %s", r.Exit, r.Stdout)
		}
		opn3.MustPsRow(t, s3)

		// A session gets no relay: refused, and no flow url is printed.
		if w := opn3.AsWorker(t, opn3.Session(t), "start", opn.Name, "claude", "--dir", t.TempDir()); w.Exit != 13 || strings.Contains(w.Stdout+w.Stderr, "url:") {
			t.Fatalf("op start as a session: exit %d, want 13 and no url: %s%s", w.Exit, w.Stdout, w.Stderr)
		}
		r := opn.MustOp(t, "topic", "done", topic.ID)
		if strings.Contains(r.Stdout+r.Stderr, "could not remove containers") {
			t.Fatalf("topic done: %s%s", r.Stdout, r.Stderr)
		}
		if row := opn3.MustPsRow(t, s); row.State != "exited" {
			t.Fatalf("%s state %q after topic done, want exited", s, row.State)
		}
		var d struct {
			PendingReap []string `json:"pending_reap"`
		}
		opn.MustOpJSON(t, &d, "topic", "show", topic.ID, "--json")
		if len(d.PendingReap) != 0 {
			t.Fatalf("topic show pending_reap %v, want none", d.PendingReap)
		}
	})
	t.Run("9 a peer login is bound to its device and to the terminal", func(t *testing.T) {
		result := func(f map[string]any, err error) map[string]any {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			res, _ := f["result"].(map[string]any)
			if res == nil {
				t.Fatalf("no result: %v", f)
			}
			return res
		}
		flow := result(opc.LoopCallHello(t, opn, "{}", "login.begin", `{"kind":"peer"}`))
		if err := tap(flow["url"].(string)); err != nil {
			t.Fatal(err)
		}
		tok, _ := result(opc.LoopCallHello(t, opn, "{}", "login.wait", fmt.Sprintf(`{"flow":%q}`, flow["flow"])))["token"].(string)
		for _, c := range []struct {
			from        *fx.Node
			extra, want string
		}{
			{opn, "", "chief"}, {opn, `,"session":"x"`, "worker"}, {opn2, "", "worker"},
		} {
			caller := opc.LoopHello(t, c.from, fmt.Sprintf(`{"credential":%q%s}`, tok, c.extra))["caller"].(map[string]any)
			if caller["role"] != c.want {
				t.Fatalf("hello from %s%s: role %v, want %s", c.from.Name, c.extra, caller["role"], c.want)
			}
		}
		// The relayed owner is a peer chief: its sensitive verbs are refused.
		for _, m := range []string{"mesh.leave", "shell"} {
			r, err := opc.LoopCallHello(t, opn, fmt.Sprintf(`{"credential":%q}`, tok), m, `{"name":"x"}`)
			if e, _ := r["error"].(map[string]any); err != nil || e["code"] != "forbidden" {
				t.Fatalf("%s through the relay: %v %v, want forbidden", m, r, err)
			}
		}
		reap, err := opn3.LoopCallHello(t, opn2, "{}", "topic.reap", fmt.Sprintf(`{"id":%q}`, topic.ID))
		if e, _ := reap["error"].(map[string]any); err != nil || e["code"] != "forbidden" {
			t.Fatalf("topic.reap from another node: %v %v, want forbidden", reap, err)
		}
	})
}
