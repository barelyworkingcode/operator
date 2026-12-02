// Package node holds the verb tests of internal/cli/node and internal/node.
package node

// verb: node up
// owns: internal/cli/node/node.go, internal/cli/node/console_status.go, internal/node/node.go, internal/node/listen.go, internal/node/listen_unix.go, internal/node/start_unix.go, internal/node/watchdog.go, internal/workers/workers.go

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestNodeUpOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	n := f.StartNode(t, "op4", fx.NoJoin())
	if r := n.Op(t, "node", "down"); r.Exit != 0 {
		t.Fatalf("node down: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.OpNoLogin(t, "node", "up"); r.Exit != 0 {
		t.Fatalf("node up: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := n.OpNoLogin(t, "whoami"); r.Exit != 0 {
		t.Fatalf("whoami: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}

	t.Run("foreground console status", func(t *testing.T) {
		opc := f.StartNode(t, "opc", fx.NoJoin())
		opn := f.StartNode(t, "opn", fx.NoJoin(), fx.NoTool())
		net := filepath.Join(fx.Root(), "net-"+fx.Name(t, "cs"))
		must := func(r fx.Result) {
			t.Helper()
			if r.Exit != 0 {
				t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
			}
		}
		must(opc.Op(t, "node", "join", "--loop", net, "--name", opc.Name, "--tag", "tag:op-chief"))
		must(opc.Op(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(opc.Home, "chief")))
		must(opc.Op(t, "start", "chief"))
		secretVal := "console-secret-" + fx.Name(t, "sec")
		must(opc.OpStdin(t, secretVal+"\n", "secret", "add", "console-sec"))
		must(opn.Op(t, "node", "down"))

		outFile, err := os.CreateTemp(t.TempDir(), "console-*")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { outFile.Close() })
		cmd := exec.Command(fx.Bin("op"), "node", "up", "--foreground")
		cmd.Env = append(os.Environ(), "HOME="+opn.Home, "OP_SESSION=", "OP_USAGE_POLL=off")
		cmd.Stdout, cmd.Stderr = outFile, outFile
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		readOut := func() string { b, _ := os.ReadFile(outFile.Name()); return string(b) }
		t.Cleanup(func() { opn.Op(t, "node", "down"); cmd.Process.Kill(); cmd.Wait() })
		wait := func(want string) {
			t.Helper()
			fx.Eventually(t, 30*time.Second, func() bool { return strings.Contains(readOut(), want) })
		}
		noExtraSync := func(wantOK bool) {
			t.Helper()
			before := readOut()
			for range 2 {
				if r := opn.Op(t, "node", "jobs", "run", "sync"); wantOK {
					must(r)
				}
			}
			if after := readOut(); after != before {
				t.Fatalf("unchanged syncs wrote extra line:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		}

		wait("running; latest known none; standalone; upgrade: idle; sessions: 0; sync: none")
		must(opn.Op(t, "node", "join", "--loop", net, "--name", opn.Name))
		wait("upgrade: checking")
		wait("; following chief; upgrade: idle; sessions: 0; sync: ok")
		noExtraSync(true)
		must(opc.Op(t, "node", "down"))
		opn.Op(t, "node", "jobs", "run", "sync")
		wait("not following chief since ")
		wait("sync: error")
		noExtraSync(false)

		out := readOut()
		if strings.Contains(out, "latest known none; following chief") || strings.Contains(out, "latest known none; not following chief") {
			t.Fatalf("latest known dropped to none after sync:\n%s", out)
		}
		cred, _ := os.ReadFile(opn.Credential)
		for _, bad := range []string{secretVal, strings.TrimSpace(string(cred)), "secrets.json", ".op/secrets"} {
			if bad != "" && strings.Contains(out, bad) {
				t.Fatalf("console output leaked %q:\n%s", bad, out)
			}
		}
	})
}
