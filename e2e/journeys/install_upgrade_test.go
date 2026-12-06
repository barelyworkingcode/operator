package journeys

// journey: install
// order: last
// owns: scripts/node-setup.sh, internal/install/, internal/node/service_render.go, internal/buildinfo/

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func sha(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// TestJourneyInstallUpgrade restarts a node, so it runs on a throwaway fourth node and last in a run.
func TestJourneyInstallUpgrade(t *testing.T) {
	f := fx.Load(t)
	var n *fx.Node
	var session, installed string

	// Node and session are made on the journey's own t: a subtest's cleanup would end them with the step.
	top := t
	t.Setenv("OP_SERVICE_DIR", t.TempDir())
	t.Setenv("OP_SERVICE_CTL", serviceSeam(t))
	n = f.StartNode(t, "op4")
	t.Run("1 the fourth node answers", func(t *testing.T) {
		n.MustOp(t, "ps", "--json")
	})
	relogin := func(t *testing.T) {
		t.Helper()
		c := exec.Command(fx.Bin("fixture"), "login", "--home", n.Home, "--key", filepath.Join(n.Home, ".optest", "passkey.json"))
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("login: %v: %s", err, out)
		}
	}
	nodeExe := func(t *testing.T) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(n.Home, ".op", "node", "node.json"))
		if err != nil {
			t.Fatal(err)
		}
		var nj struct{ Exe string }
		if err := json.Unmarshal(b, &nj); err != nil {
			t.Fatal(err)
		}
		return nj.Exe
	}

	t.Run("2 node-setup.sh installs and restarts the node", func(t *testing.T) {
		cred, err := os.ReadFile(n.Credential)
		if err != nil {
			t.Fatal(err)
		}
		c := exec.Command("sh", fx.Bin("node-setup.sh"), "--op", fx.Bin("op"), "--no-join")
		c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL="+strings.TrimSpace(string(cred)), "OP_SESSION=")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("node-setup.sh: %v: %s", err, out)
		}
		installed = filepath.Join(n.Home, ".op", "bin", "op")
		if got := nodeExe(t); got != installed {
			t.Fatalf("node.json exe %q, want %q", got, installed)
		}
		if sha(t, installed) != sha(t, fx.Bin("op")) {
			t.Fatal("the installed copy is not the binary named")
		}
		unit, err := os.ReadFile(filepath.Join(os.Getenv("OP_SERVICE_DIR"), "op-node.service"))
		if err != nil || !strings.Contains(string(unit), `ExecStart="`+installed+`" node up --foreground --service`) {
			t.Fatalf("the unit file does not start the copy %s: %v: %s", installed, err, unit)
		}
		if !strings.Contains(string(unit), "Type=notify") || !strings.Contains(string(unit), "NotifyAccess=all") || !strings.Contains(string(unit), "Restart=on-failure") || !strings.Contains(string(unit), "RestartForceExitStatus=75") || !strings.Contains(string(unit), "MemoryHigh=85%") {
			t.Fatalf("op-node.service missing Type=notify, NotifyAccess=all, Restart=on-failure, RestartForceExitStatus=75 or MemoryHigh=85%%: %s", unit)
		}
		relogin(t)
		fx.Eventually(t, 60*time.Second, func() bool {
			var d struct {
				Chief struct{ State string }
			}
			return json.Unmarshal([]byte(n.Op(t, "node", "top", "--json").Stdout), &d) == nil && d.Chief.State != "waiting"
		})
	})
	t.Run("3 a session takes a message", func(t *testing.T) {
		session = n.Session(top)
		n.MustOp(t, "send", session, "hello")
		n.MustOp(t, "wait", session, "--timeout", "60s")
		b, err := os.ReadFile(filepath.Join(n.Home, ".op", "node", "node.json"))
		var nj struct{ PID int }
		if err != nil || json.Unmarshal(b, &nj) != nil || nj.PID == 0 {
			t.Fatalf("node.json pid: %v: %s", err, b)
		}
		kids, _ := exec.Command("pgrep", "-P", strconv.Itoa(nj.PID)).Output()
		if len(strings.Fields(string(kids))) == 0 {
			t.Fatalf("node pid %d has no child process for session %s", nj.PID, session)
		}
		for _, pid := range strings.Fields(string(kids)) {
			adj, err := os.ReadFile("/proc/" + pid + "/oom_score_adj")
			if err != nil || strings.TrimSpace(string(adj)) != "500" {
				t.Fatalf("session child pid %s oom_score_adj %q (%v), want 500", pid, adj, err)
			}
		}
	})
	t.Run("4 op1 still sees the node online", func(t *testing.T) {
		op1 := f.Node(0)
		fx.Eventually(t, 60*time.Second, func() bool {
			r := op1.Op(t, "node", "ls", "--json")
			if r.Exit != 0 {
				return false
			}
			var d struct {
				Hosts []struct {
					Name string
					Mesh struct{ State string }
				}
			}
			r.JSON(t, &d)
			for _, h := range d.Hosts {
				if h.Name == n.Name && h.Mesh.State == "online" {
					return true
				}
			}
			return false
		})
	})
}
