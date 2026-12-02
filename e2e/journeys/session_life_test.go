package journeys

// journey: a session's whole life
// owns: internal/session/, internal/cli/start/, internal/cli/send/, internal/cli/cancel/, internal/cli/answer/, internal/cli/attach/, internal/cli/resume/, internal/cli/stats/, internal/cli/project/, internal/cli/projectrun/, internal/adapter/

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestJourneySessionLife(t *testing.T) {
	// Serial: it writes the node's watch.json and the project and secret stores, which are one file per node.
	op1 := fx.Load(t).Node(0)
	sess, idle := fx.Name(t, "jlife"), fx.Name(t, "jidle")
	sec, project := fx.Name(t, "jlsec"), fx.Name(t, "jlproj")
	value := "optest-fake-" + fx.Name(t, "v")
	ok := func(t *testing.T, what string, r fx.Result) {
		t.Helper()
		if r.Exit != 0 {
			t.Fatalf("%s: exit %d: %s%s", what, r.Exit, r.Stdout, r.Stderr)
		}
	}
	waitOK := func(t *testing.T, name string) {
		t.Helper()
		ok(t, "wait "+name, op1.Op(t, "wait", name, "--timeout", "30s"))
	}
	// A short tick and finished grace make the monitor's notices come in seconds; the file is read on every tick.
	watch := filepath.Join(op1.Home, ".op", "watch.json")
	t.Cleanup(func() {
		op1.Op(t, "kill", sess)
		op1.Op(t, "kill", idle)
		op1.Op(t, "project", "rm", project)
		op1.Op(t, "secret", "rm", sec, "--yes")
		os.Remove(watch)
	})

	t.Run("1 start with a bound secret in a ~ folder", func(t *testing.T) {
		ok(t, "secret add", op1.OpStdin(t, value+"\n", "secret", "add", sec))
		ok(t, "project create", op1.Op(t, "project", "create", project, "--scope", "local", "--dir", "~", "--tool", "claude", "--secret", sec+"=env:JL_SECRET"))
		ok(t, "project launch", op1.Op(t, "project", "launch", project, "--name", sess, "--", "standin env-digest JL_SECRET"))
		waitOK(t, sess)
		sum := sha256.Sum256([]byte(value))
		p := op1.Op(t, "peek", sess, "-n", "20")
		if p.Exit != 0 || !strings.Contains(p.Stdout, "env:JL_SECRET:"+hex.EncodeToString(sum[:])) {
			t.Fatalf("the session env does not hold JL_SECRET: peek exit %d", p.Exit)
		}
	})
	t.Run("2 messages and a slash command", func(t *testing.T) {
		for _, m := range []string{"first", "second"} {
			ok(t, "send", op1.Op(t, "send", sess, m))
			waitOK(t, sess)
		}
		ok(t, "slash", op1.Op(t, "slash", sess, "/compact"))
		waitOK(t, sess)
		ok(t, "slash", op1.Op(t, "slash", sess, "/model", "sonnet"))
		waitOK(t, sess)
	})
	t.Run("3 cancel in the middle of a turn", func(t *testing.T) {
		op1.Hold(t, sess)
		ok(t, "cancel", op1.Op(t, "cancel", sess))
		waitOK(t, sess)
		if row, _ := op1.Ps(t, sess); row.State != "idle" {
			t.Fatalf("state %q after cancel, want idle", row.State)
		}
	})
	t.Run("4 the worker asks and the operator answers", func(t *testing.T) {
		ok(t, "send", op1.Op(t, "send", sess, "standin sh "+"'"+strings.ReplaceAll(fx.Bin("op"), "'", `'\''`)+"'"+" ask which-way"))
		if r := op1.Op(t, "wait", sess, "--timeout", "30s"); r.Exit != 8 {
			t.Fatalf("wait: exit %d, want 8: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		ok(t, "questions", op1.Op(t, "questions", sess))
		ok(t, "answer", op1.Op(t, "answer", sess, "latest", "yes"))
		waitOK(t, sess)
	})
	t.Run("5 attach to the session and to a terminal session", func(t *testing.T) {
		if r := op1.RunPty(t, "attach", sess); r.Exit != 0 {
			t.Fatalf("attach: exit %d: %s", r.Exit, r.Stdout)
		}
		term := fx.Name(t, "jterm")
		t.Cleanup(func() { op1.Op(t, "kill", term) })
		if r := op1.RunPty(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", term, "--attach"); r.Exit != 0 {
			t.Fatalf("start --attach: exit %d: %s", r.Exit, r.Stdout)
		}
		if r := op1.RunPty(t, "attach", term); r.Exit != 0 {
			t.Fatalf("attach terminal: exit %d: %s", r.Exit, r.Stdout)
		}
		if row, _ := op1.Ps(t, sess); row.State == "exited" {
			t.Fatal("detach ended the session")
		}
	})
	t.Run("6 stop, then resume names the unanswered message", func(t *testing.T) {
		op1.Hold(t, sess)
		ok(t, "stop", op1.Op(t, "stop", sess))
		op1.WaitState(t, sess, "exited")
		r := op1.Op(t, "resume", sess, "--json")
		ok(t, "resume", r)
		var doc struct {
			Unanswered []string `json:"unanswered_ids"`
		}
		r.JSON(t, &doc)
		if len(doc.Unanswered) == 0 {
			t.Fatalf("resume names no unanswered message: %s", r.Stdout)
		}
		op1.WaitState(t, sess, "idle")
	})
	t.Run("7 stats reads the events", func(t *testing.T) {
		ok(t, "stats", op1.Op(t, "stats", sess, "--json"))
	})
	t.Run("8 the idle and finished notices reach the chief", func(t *testing.T) {
		if err := os.WriteFile(watch, []byte(`{"tick":"1s","finished_grace":"1s"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		ok(t, "start", op1.Op(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", idle, "--idle", "2s", "hello"))
		waitOK(t, idle)
		fin := fx.Name(t, "jfin")
		ok(t, "start", op1.Op(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", fin, "hello"))
		t.Cleanup(func() { op1.Op(t, "kill", fin) })
		waitOK(t, fin)
		ok(t, "report", op1.AsWorker(t, fin, "send", "chief", "DONE the journey"))
		fx.Eventually(t, 20*time.Second, func() bool {
			p := op1.Op(t, "peek", "chief", "-n", "60")
			return strings.Contains(p.Stdout, "local/"+idle+" idle for") && strings.Contains(p.Stdout, "local/"+fin+" reported DONE, then went idle")
		})
		// A background run that ends with no turn after it wakes its session: the idle notice above proves a tick took the harness's helpers.
		ok(t, "send child", op1.Op(t, "send", idle, "standin child"))
		waitOK(t, idle)
		childPid := regexp.MustCompile(`child: pid=(\d+)`)
		var pid int
		fx.Eventually(t, 15*time.Second, func() bool {
			m := childPid.FindStringSubmatch(op1.Op(t, "peek", idle, "-n", "20").Stdout)
			if m != nil {
				pid, _ = strconv.Atoi(m[1])
			}
			return pid > 0
		})
		fx.Eventually(t, 15*time.Second, func() bool {
			return strings.Contains(op1.Op(t, "logs", idle, "--event", "session.run").Stdout, idle)
		})
		turns := func() int {
			var doc struct {
				Sessions []struct {
					Name  string `json:"name"`
					Turns int    `json:"turns"`
				} `json:"sessions"`
			}
			op1.Op(t, "ps", "--json").JSON(t, &doc)
			for _, s := range doc.Sessions {
				if s.Name == idle {
					return s.Turns
				}
			}
			return 0
		}
		before := turns()
		child, _ := os.FindProcess(pid)
		if err := child.Kill(); err != nil {
			t.Fatalf("kill child %d: %v", pid, err)
		}
		fx.Eventually(t, 15*time.Second, func() bool {
			return strings.Contains(op1.Op(t, "logs", idle, "--event", "session.notice").Stdout, "wake")
		})
		fx.Eventually(t, 15*time.Second, func() bool { return turns() > before })
	})
}
