package journeys

// journey: a pinned node upgrades itself from the chief's release
// order: last
// owns: internal/release/, internal/cli/release/, internal/fleet/release.go, internal/node/upgrade.go, internal/cli/node/node_top.go, internal/zero/

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// TestJourneySelfUpgrade restarts a node, so it runs last in a run.
func TestJourneySelfUpgrade(t *testing.T) {
	f := fx.Load(t)
	t.Setenv("OP_SERVICE_DIR", t.TempDir())
	t.Setenv("OP_SERVICE_CTL", serviceSeam(t))
	opc := f.StartNode(t, "opc", fx.NoJoin())
	opn := f.StartNode(t, "opn", fx.NoJoin(), fx.NoTool())
	ok := func(t *testing.T, what string, r fx.Result) {
		t.Helper()
		if r.Exit != 0 {
			t.Fatalf("%s: exit %d: %s%s", what, r.Exit, r.Stdout, r.Stderr)
		}
	}
	var session, fifo string
	top := t
	var pid, loop int
	pidOf := func(t *testing.T) int {
		t.Helper()
		r := opn.Op(t, "node", "up", "--json")
		ok(t, "node up", r)
		var d struct{ PID int }
		r.JSON(t, &d)
		return d.PID
	}
	type upgrade struct {
		Version string   `json:"version"`
		State   string   `json:"state"`
		Busy    []string `json:"busy"`
	}
	topUpgrade := func() *upgrade {
		r := opn.Op(t, "node", "top", "--json")
		var d struct {
			Upgrade *upgrade `json:"upgrade"`
		}
		if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &d) != nil {
			return nil
		}
		return d.Upgrade
	}
	remoteVersion := func() (topVer, factsVer string) {
		r := opc.Op(t, "node", "ls", "--json")
		var d struct {
			Hosts []struct {
				Name      string `json:"name"`
				OpVersion string `json:"op_version"`
				Facts     struct {
					OpVersion string `json:"op_version"`
				}
			}
		}
		if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &d) != nil {
			return "", ""
		}
		for _, h := range d.Hosts {
			if h.Name == opn.Name {
				return h.OpVersion, h.Facts.OpVersion
			}
		}
		return "", ""
	}
	tmplShow := func(name string) (rev string, built bool) {
		c := exec.Command(filepath.Join(opn.Home, ".op", "bin", "op"), "template", "show", name, "--json")
		c.Env = append(os.Environ(), "HOME="+opn.Home, "OP_CREDENTIAL=", "OP_SESSION=")
		out, err := c.Output()
		var d struct {
			Revision string `json:"revision"`
			Built    bool   `json:"built"`
		}
		if err != nil || json.Unmarshal(out, &d) != nil {
			return "", false
		}
		return d.Revision, d.Built
	}
	tmplName := fx.Name(t, "optest-"+f.Run+"-su")
	var beforeRev string

	t.Run("1 opn is installed and pulls from the chief", func(t *testing.T) {
		net := filepath.Join(fx.Root(), "net-"+fx.Name(t, "su"))
		// Both nodes run a writable installed copy: the chief swaps to its own store's build too.
		install(t, opc)
		ok(t, "join opc", opc.Op(t, "node", "join", "--loop", net, "--name", opc.Name, "--tag", "tag:op-chief"))
		opc.StartChief(t)
		top.Cleanup(func() { opc.Op(top, "template", "destroy", tmplName) })
		ok(t, "template create", opc.Op(t, "template", "create", tmplName))
		install(t, opn)
		ok(t, "join opn", opn.Op(t, "node", "join", "--loop", net, "--name", opn.Name, "--tag", "tag:op"))
		ok(t, "add opn", opc.Op(t, "node", "add", opn.Name))
		ok(t, "set opn", opc.Op(t, "node", "set", opn.Name, "--isolation", "host", "--offers", "container=docker"))
		fx.Eventually(t, 30*time.Second, func() bool {
			r := opn.Op(t, "node", "top", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"synced_at":"2`)
		})
		if v, fv := remoteVersion(); v == "next" || fv == "next" {
			t.Fatalf("opn already runs %q (facts %q)", v, fv)
		}
		fx.Eventually(t, 30*time.Second, func() bool { return opn.Op(t, "template", "show", tmplName).Exit == 0 })
		ok(t, "template build", opn.Op(t, "template", "build", tmplName))
		var built bool
		if beforeRev, built = tmplShow(tmplName); beforeRev == "" || !built {
			t.Fatalf("template %s before upgrade: rev=%q built=%v", tmplName, beforeRev, built)
		}
	})

	t.Run("2 a turn is held on opn", func(t *testing.T) {
		session = opn.Session(top)
		dir := top.TempDir()
		if err := os.Chmod(dir, 0o777); err != nil {
			t.Fatal(err)
		}
		fifo = filepath.Join(dir, "hold")
		if out, err := exec.Command("mkfifo", "-m", "666", fifo).CombinedOutput(); err != nil {
			t.Fatalf("mkfifo: %v: %s", err, out)
		}
		ok(t, "send", opn.Op(t, "send", session, "standin hold "+fifo))
		opn.WaitState(t, session, "busy")
		pid = pidOf(t)
	})

	if !t.Run("3 release add and sync: opn waits", func(t *testing.T) {
		ok(t, "release add", opc.Op(t, "release", "add", "--json", stage(t, "op-next", "op-"+runtime.GOOS+"-"+runtime.GOARCH)))
		// The chief holds the store and is idle, so it swaps to the build too.
		waitUpgraded(t, opc, "next")
		chiefIdle(t, opc, "next")
		ok(t, "sync", opc.Op(t, "node", "sync", opn.Name))
		fx.Eventually(t, 30*time.Second, func() bool {
			u := topUpgrade()
			return u != nil && u.Version == "next" && u.State == "waiting" && len(u.Busy) == 1 && u.Busy[0] == session
		})
		if got := pidOf(t); got != pid {
			t.Fatalf("pid %d changed to %d while a turn was held", pid, got)
		}
	}) {
		return
	}

	t.Run("4 the turn ends and opn runs the new build", func(t *testing.T) {
		w, err := os.OpenFile(fifo, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		w.Close()
		// The upgrade job ticks once a minute; run it by hand once the session is idle.
		opn.WaitState(t, session, "idle")
		var job fx.Result
		var v, fv string
		defer func() {
			if t.Failed() {
				t.Logf("follower not on next: job exit=%d op_version=%s facts.op_version=%s", job.Exit, v, fv)
			}
		}()
		fx.Eventually(t, 30*time.Second, func() bool {
			job = opn.Op(t, "node", "jobs", "run", "upgrade")
			v, fv = remoteVersion()
			return v == "next" && fv == "next"
		})
		if _, err := os.Stat(filepath.Join(opn.Home, ".op", "bin", "op.old")); !os.IsNotExist(err) {
			t.Fatalf("op.old after the swap: %v", err)
		}
		// Exit 75 and the service manager's restart, not a detached start: the new node sits under the seam's sh loop.
		fx.Eventually(t, 30*time.Second, func() bool {
			loop = parentOf(opn)
			c, _ := os.ReadFile(fmt.Sprintf("/proc/%d/comm", loop))
			return loop > 1 && strings.TrimSpace(string(c)) == "sh"
		})
		login(t, opn)
		fx.Eventually(t, 60*time.Second, func() bool {
			rev, built := tmplShow(tmplName)
			return built && rev != "" && rev != beforeRev
		})
	})

	t.Run("5 the session resumes", func(t *testing.T) {
		row := opn.WaitState(t, session, "exited")
		if row.Reason != "upgrade" {
			t.Fatalf("reason %q, want upgrade", row.Reason)
		}
		ok(t, "resume", opn.Op(t, "resume", session))
		opn.WaitState(t, session, "idle")
	})

	t.Run("6 a node that was down installs the release when it starts", func(t *testing.T) {
		ok(t, "node down", opn.Op(t, "node", "down"))
		// A stop exits 0, so the service loop ends and the node stays down.
		fx.Eventually(t, 30*time.Second, func() bool { _, err := os.Stat(fmt.Sprintf("/proc/%d", loop)); return os.IsNotExist(err) })
		// Local projects.json is backed up and dropped on sync; self-upgrade and facts reporting still run.
		if err := os.WriteFile(filepath.Join(opn.Home, ".op", "projects.json"), []byte(`{"projects":[{"name":"local-p","dir":"/tmp"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		// A kept Linux build, stale: the node refreshes it from the store with the release, with no pushed upgrade.
		kept := filepath.Join(opn.Home, ".op", "bin", "op-linux-"+runtime.GOARCH)
		if err := os.WriteFile(kept, []byte("stale"), 0o755); err != nil {
			t.Fatal(err)
		}
		ok(t, "release add", opc.Op(t, "release", "add", stage(t, "op", "op-"+runtime.GOOS+"-"+runtime.GOARCH)))
		waitUpgraded(t, opc, "dev")
		chiefIdle(t, opc, "dev")
		// The service starts the node so exit 75 restarts it on the new build.
		up := exec.Command(os.Getenv("OP_SERVICE_CTL"), "systemctl", "--user", "start", "op-node.service")
		up.Env = append(os.Environ(), "HOME="+opn.Home, "OP_CREDENTIAL=", "OP_SESSION=")
		if out, err := up.CombinedOutput(); err != nil {
			t.Fatalf("node up: %v: %s", err, out)
		}
		fx.Eventually(t, 60*time.Second, func() bool { v, fv := remoteVersion(); return v == "dev" && fv == "dev" })
		_, goneErr := os.Stat(filepath.Join(opn.Home, ".op", "projects.json"))
		if b, err := os.ReadFile(filepath.Join(opn.Home, ".op", "projects.json.pre-chiefpin")); !os.IsNotExist(goneErr) || err != nil || !strings.Contains(string(b), "local-p") {
			t.Fatalf("projects.json migration: goneErr=%v backupErr=%v body=%q", goneErr, err, b)
		}
		if got := upgradeRec(t, opn); got.From != "next" || got.To != "dev" || got.Outcome != "upgraded" {
			t.Fatalf("opn upgrade.json = %+v, want next to dev upgraded", got)
		}
		want := sha(t, fx.Bin("op"))
		fx.Eventually(t, 30*time.Second, func() bool {
			b, err := os.ReadFile(kept)
			return err == nil && fmt.Sprintf("%x", sha256.Sum256(b)) == want
		})
	})

	t.Run("7 a chief the node cannot hello still upgrades it", func(t *testing.T) {
		// op-zero is stamped proto 99 / min 99: opc refuses opn's hello, so only port 7182 can carry the build.
		ok(t, "release add", opc.Op(t, "release", "add", stage(t, "op-zero", "op-"+runtime.GOOS+"-"+runtime.GOARCH)))
		// No login: the fixture CLI cannot hello a proto-99 node.
		fx.Eventually(t, 60*time.Second, func() bool {
			rec := upgradeRec(t, opc)
			return rec.To == "zero" && rec.Outcome == "upgraded"
		})
		fx.Eventually(t, 60*time.Second, func() bool {
			opn.Op(t, "node", "jobs", "run", "sync")
			opn.Op(t, "node", "jobs", "run", "upgrade")
			rec := upgradeRec(t, opn)
			return rec.To == "zero" && rec.Outcome == "upgraded"
		})
		for _, n := range []*fx.Node{opn, opc} {
			c := exec.Command(filepath.Join(n.Home, ".op", "bin", "op"), "node", "down")
			c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL=", "OP_SESSION=")
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("node down %s: %v: %s", n.Name, err, out)
			}
		}
	})
}

// serviceSeam writes the program OP_SERVICE_CTL names: a stand-in for systemctl that starts the node under a sh loop
// which starts it again only after exit 75, as the unit's RestartForceExitStatus=75 does.
func serviceSeam(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "svcctl")
	body := `#!/bin/sh
if [ "$*" = "systemctl --user start op-node.service" ]; then
  setsid sh -c 'while :; do "$HOME/.op/bin/op" node up --foreground --service; [ $? = 75 ] || exit; done' </dev/null >/dev/null 2>&1 &
fi
exit 0
`
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// parentOf is the parent pid of the node recorded in node.json; zero when it cannot be read.
func parentOf(n *fx.Node) int {
	b, _ := os.ReadFile(filepath.Join(n.Home, ".op", "node", "node.json"))
	var nj struct{ PID int }
	if json.Unmarshal(b, &nj) != nil || nj.PID == 0 {
		return 0
	}
	out, _ := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(nj.PID)).Output()
	ppid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return ppid
}

type upgradeRecord struct{ From, To, Outcome string }

// upgradeRec reads the record the node writes when its swap ends; zero when there is none yet.
func upgradeRec(t *testing.T, n *fx.Node) upgradeRecord {
	t.Helper()
	var rec upgradeRecord
	if b, err := os.ReadFile(filepath.Join(n.Home, ".op", "node", "upgrade.json")); err == nil {
		_ = json.Unmarshal(b, &rec)
	}
	return rec
}

// stage copies the build next to nothing else, under the name op release add expects.
func stage(t *testing.T, from, name string) string {
	t.Helper()
	b, err := os.ReadFile(fx.Bin(from))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, b, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func login(t *testing.T, n *fx.Node) {
	t.Helper()
	var out []byte
	defer func() {
		if t.Failed() {
			t.Logf("login %s: last output: %s", n.Name, out)
		}
	}()
	fx.Eventually(t, 30*time.Second, func() bool {
		var err error
		out, err = exec.Command(fx.Bin("fixture"), "login", "--home", n.Home, "--key", filepath.Join(n.Home, ".optest", "passkey.json")).CombinedOutput()
		return err == nil
	})
}

// install puts the fixture's op in the node's own folder with scripts/node-setup.sh, which restarts it, and logs in again.
func install(t *testing.T, n *fx.Node) {
	t.Helper()
	cred, err := os.ReadFile(n.Credential)
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command("sh", fx.Bin("node-setup.sh"), "--op", fx.Bin("op"), "--no-join")
	c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL="+strings.TrimSpace(string(cred)), "OP_SESSION=")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("node-setup.sh %s: %v: %s", n.Name, err, out)
	}
	login(t, n)
}

// waitUpgraded waits for the record the node writes when its swap ends, then logs in again as after any restart.
func waitUpgraded(t *testing.T, n *fx.Node, to string) {
	t.Helper()
	fx.Eventually(t, 60*time.Second, func() bool {
		b, err := os.ReadFile(filepath.Join(n.Home, ".op", "node", "upgrade.json"))
		var rec struct{ To, Outcome string }
		return err == nil && json.Unmarshal(b, &rec) == nil && rec.To == to && rec.Outcome == "upgraded"
	})
	login(t, n)
}

// chiefIdle waits for the chief the node's swap ended to come back idle: the successor resumes it.
func chiefIdle(t *testing.T, n *fx.Node, to string) {
	t.Helper()
	var row fx.Row
	var found bool
	defer func() {
		if t.Failed() {
			t.Logf("chief not idle after upgrade to %s: found=%v state=%s reason=%s", to, found, row.State, row.Reason)
		}
	}()
	fx.Eventually(t, 30*time.Second, func() bool {
		row, found = n.Ps(t, "chief")
		return found && row.State == "idle"
	})
}
