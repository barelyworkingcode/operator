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
	waitOK := func(t *testing.T, name string) {
		t.Helper()
		op1.MustOp(t, "wait", name, "--timeout", "30s")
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
		op1.MustOpStdin(t, value+"\n", "secret", "add", sec)
		op1.MustOp(t, "project", "create", project, "--scope", "local", "--dir", "~", "--tool", "claude", "--secret", sec+"=env:JL_SECRET")
		op1.MustOp(t, "project", "launch", project, "--name", sess, "--", "standin env-digest JL_SECRET")
		waitOK(t, sess)
		sum := sha256.Sum256([]byte(value))
		p := op1.Op(t, "peek", sess, "-n", "20")
		if p.Exit != 0 || !strings.Contains(p.Stdout, "env:JL_SECRET:"+hex.EncodeToString(sum[:])) {
			t.Fatalf("the session env does not hold JL_SECRET: peek exit %d", p.Exit)
		}
	})
	t.Run("2 messages and a slash command", func(t *testing.T) {
		for _, m := range []string{"first", "second"} {
			op1.MustOp(t, "send", sess, m)
			waitOK(t, sess)
		}
		op1.MustOp(t, "slash", sess, "/compact")
		waitOK(t, sess)
		op1.MustOp(t, "slash", sess, "/model", "sonnet")
		waitOK(t, sess)
	})
	t.Run("3 cancel in the middle of a turn", func(t *testing.T) {
		op1.Hold(t, sess)
		op1.MustOp(t, "cancel", sess)
		waitOK(t, sess)
		if row, _ := op1.Ps(t, sess); row.State != "idle" {
			t.Fatalf("state %q after cancel, want idle", row.State)
		}
	})
	t.Run("4 the worker asks and the operator answers", func(t *testing.T) {
		op1.MustOp(t, "send", sess, "standin sh "+"'"+strings.ReplaceAll(fx.Bin("op"), "'", `'\''`)+"'"+" ask which-way")
		if r := op1.Op(t, "wait", sess, "--timeout", "30s"); r.Exit != 8 {
			t.Fatalf("wait: exit %d, want 8: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		op1.MustOp(t, "questions", sess)
		op1.MustOp(t, "answer", sess, "latest", "yes")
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
		op1.MustOp(t, "stop", sess)
		op1.WaitState(t, sess, "exited")
		var doc struct {
			Unanswered []string `json:"unanswered_ids"`
		}
		r := op1.MustOpJSON(t, &doc, "resume", sess, "--json")
		if len(doc.Unanswered) == 0 {
			t.Fatalf("resume names no unanswered message: %s", r.Stdout)
		}
		op1.WaitState(t, sess, "idle")
	})
	t.Run("7 stats reads the events", func(t *testing.T) {
		op1.MustOp(t, "stats", sess, "--json")
	})
	t.Run("8 the idle and finished notices reach the chief", func(t *testing.T) {
		if err := os.WriteFile(watch, []byte(`{"tick":"1s","finished_grace":"1s"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		op1.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", idle, "--idle", "2s", "hello")
		waitOK(t, idle)
		fin := fx.Name(t, "jfin")
		op1.MustOp(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", fin, "hello")
		t.Cleanup(func() { op1.Op(t, "kill", fin) })
		waitOK(t, fin)
		op1.MustAsWorker(t, fin, "send", "chief", "DONE the journey")
		fx.Eventually(t, 20*time.Second, func() bool {
			p := op1.Op(t, "peek", "chief", "-n", "60")
			return strings.Contains(p.Stdout, "local/"+idle+" idle for") && strings.Contains(p.Stdout, "local/"+fin+" reported DONE, then went idle")
		})
		// A background run that ends with no turn after it wakes its session: the idle notice above proves a tick took the harness's helpers.
		op1.MustOp(t, "send", idle, "standin child")
		waitOK(t, idle)
		type psRun struct {
			Command string     `json:"command"`
			Since   time.Time  `json:"since"`
			EndedAt *time.Time `json:"ended_at"`
		}
		ps := func(name string) (turns int, run *psRun) {
			var doc struct {
				Sessions []struct {
					Name  string `json:"name"`
					Turns int    `json:"turns"`
					Run   *psRun `json:"run"`
				} `json:"sessions"`
			}
			op1.MustOpJSON(t, &doc, "ps", "--json")
			for _, s := range doc.Sessions {
				if s.Name == name {
					return s.Turns, s.Run
				}
			}
			return 0, nil
		}
		childPid := regexp.MustCompile(`child: pid=(\d+)`)
		pidOf := func(name string) (pid int) {
			fx.Eventually(t, 15*time.Second, func() bool {
				if m := childPid.FindStringSubmatch(op1.Op(t, "peek", name, "-n", "20").Stdout); m != nil {
					pid, _ = strconv.Atoi(m[1])
				}
				return pid > 0
			})
			return pid
		}
		kill := func(pid int) {
			child, _ := os.FindProcess(pid)
			if err := child.Kill(); err != nil {
				t.Fatalf("kill child %d: %v", pid, err)
			}
		}
		pid := pidOf(idle)
		fx.Eventually(t, 15*time.Second, func() bool {
			return strings.Contains(op1.Op(t, "logs", idle, "--event", "session.run").Stdout, idle)
		})
		fx.Eventually(t, 15*time.Second, func() bool {
			_, run := ps(idle)
			return run != nil && run.Command != "" && !run.Since.IsZero() && run.EndedAt == nil
		})
		before, _ := ps(idle)
		kill(pid)
		fx.Eventually(t, 15*time.Second, func() bool {
			return strings.Contains(op1.Op(t, "logs", idle, "--event", "session.notice").Stdout, "wake")
		})
		fx.Eventually(t, 15*time.Second, func() bool {
			turns, run := ps(idle)
			return turns > before && run == nil
		})
		// A shell session shows the command under its wrapper, then when it ended.
		sh := fx.Name(t, "jsh")
		op1.MustOp(t, "start", "local", "shell", "--dir", t.TempDir(), "--name", sh)
		t.Cleanup(func() { op1.Op(t, "kill", sh) })
		op1.MustOp(t, "send", sh, "bash -c 'sleep 600 & echo child: pid=$!; wait'")
		fx.Eventually(t, 15*time.Second, func() bool {
			_, run := ps(sh)
			return run != nil && run.Command == "sleep 600" && run.EndedAt == nil
		})
		kill(pidOf(sh))
		fx.Eventually(t, 15*time.Second, func() bool {
			_, run := ps(sh)
			return run != nil && run.EndedAt != nil
		})
	})
}
