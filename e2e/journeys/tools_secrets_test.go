// Package journeys holds the journeys: one test function each, steps as subtests, on the run's shared network.
package journeys

// journey: tools, secrets and a simple MCP
// owns: internal/cli/tool/, internal/tools/, internal/session/tools.go, internal/cli/secret/, internal/cli/vault/secret.go, internal/secret/, internal/cli/mcp/, internal/mcp/, internal/cli/project/, internal/cli/projectrun/, internal/session/project_start.go

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestJourneyToolsSecrets(t *testing.T) {
	// Serial: the tool, secret, MCP and project stores are one file per node.
	op1 := fx.Load(t).Node(0)
	tool, sec, mcp, project := fx.Name(t, "jtool"), fx.Name(t, "jsec"), fx.Name(t, "jmcp"), fx.Name(t, "jproj")
	value := "optest-fake-" + fx.Name(t, "v")
	dir, pidFile, sess := t.TempDir(), filepath.Join(t.TempDir(), "mcp.pid"), fx.Name(t, "jw")
	sess2 := fx.Name(t, "jw2")
	if err := os.Chmod(filepath.Dir(pidFile), 0o777); err != nil {
		t.Fatal(err)
	}
	ok := func(t *testing.T, r fx.Result) {
		t.Helper()
		if r.Exit != 0 {
			t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	}
	// Each step records its cleanup as it succeeds; step 6 runs them in reverse as steps.
	var undo []struct {
		name string
		args []string
	}
	step := func(name string, args ...string) {
		undo = append(undo, struct {
			name string
			args []string
		}{name, args})
	}
	// Safety net for a failed run: the same removals, errors ignored.
	t.Cleanup(func() {
		op1.Op(t, "kill", sess)
		op1.Op(t, "kill", sess2)
		for i := len(undo) - 1; i >= 0; i-- {
			op1.Op(t, undo[i].args...)
		}
	})

	t.Run("1 tool add", func(t *testing.T) {
		// A free name needs --adapter (docs/CLI.md, op tool); the story's bare form exits 2.
		ok(t, op1.Op(t, "tool", "add", "local", tool, "--adapter", "claude", "--path", fx.Bin("claude")))
		step("tool", "tool", "rm", "local", tool)
	})
	t.Run("2 secret add", func(t *testing.T) {
		r := op1.OpStdin(t, value+"\n", "secret", "add", sec)
		ok(t, r)
		if strings.Contains(r.Stdout+r.Stderr, value) {
			t.Fatal("a secret value appeared in op output")
		}
		step("secret", "secret", "rm", sec, "--yes")
	})
	t.Run("3 mcp, project, grant", func(t *testing.T) {
		ok(t, op1.Op(t, "mcp", "add", mcp, "--", fx.Bin("claude"), "mcp", "--pid-file", pidFile, "--context-schema"))
		step("mcp", "mcp", "rm", mcp)
		fx.Eventually(t, 30*time.Second, func() bool {
			r := op1.Op(t, "mcp", "ls", "--json")
			var doc struct {
				MCPs []struct{ Name, State string } `json:"mcps"`
			}
			if r.Exit != 0 || json.Unmarshal([]byte(r.Stdout), &doc) != nil {
				return false
			}
			for _, m := range doc.MCPs {
				if m.Name == mcp && m.State == "ready" {
					return true
				}
			}
			return false
		})
		ok(t, op1.Op(t, "project", "create", project, "--scope", "local", "--dir", dir, "--tool", tool, "--secret", sec+"=env:JT_SECRET"))
		step("project", "project", "rm", project)
		ok(t, op1.Op(t, "project", "grant", "add", project, mcp, "--context", "calendars=Acme*,Work"))
	})
	t.Run("4 launch holds the secret", func(t *testing.T) {
		l := op1.Op(t, "project", "launch", project, "--name", sess, "--", "standin env-digest JT_SECRET")
		ok(t, l)
		if !strings.Contains(l.Stderr, "MCP access delivered: "+mcp) {
			t.Fatalf("the host launch did not report MCP access delivered: %s", l.Stderr)
		}
		ok(t, op1.Op(t, "wait", sess, "--timeout", "30s"))
		sum := sha256.Sum256([]byte(value))
		want := "env:JT_SECRET:" + hex.EncodeToString(sum[:])
		p := op1.Op(t, "peek", sess, "-n", "20")
		if p.Exit != 0 || !strings.Contains(p.Stdout, want) {
			t.Fatalf("the session env does not hold JT_SECRET (digest compare): peek exit %d", p.Exit)
		}
		s := op1.Op(t, "start", "local", tool, "--project", project, "--name", sess2)
		ok(t, s)
		if !strings.Contains(s.Stderr, "MCP access delivered: "+mcp) {
			t.Fatalf("start local --project did not report MCP access delivered: %s", s.Stderr)
		}
		ok(t, op1.Op(t, "kill", sess2))
	})
	t.Run("5 tool call reaches the MCP", func(t *testing.T) {
		sum := sha256.Sum256([]byte(value))
		digest := hex.EncodeToString(sum[:])
		in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"write_note","arguments":{"title":"` + digest + `"}}}` + "\n"
		// fx.AsWorker takes no stdin, so the same journaled line is sent here with the bridge reading a file.
		w := t.TempDir()
		if err := os.Chmod(w, 0o777); err != nil {
			t.Fatal(err)
		}
		inFile, exitFile := filepath.Join(w, "in"), filepath.Join(w, "exit")
		if err := os.WriteFile(inFile, []byte(in), 0o644); err != nil {
			t.Fatal(err)
		}
		line := "standin sh '" + strings.ReplaceAll(fx.Bin("op"), "'", `'\''`) + "' mcp bridge " + mcp + " <" + inFile + " >" + w + "/out 2>" + w + "/err; echo $? >" +
			exitFile + ".tmp; mv " + exitFile + ".tmp " + exitFile
		ok(t, op1.Op(t, "send", sess, line))
		fx.Eventually(t, 30*time.Second, func() bool { _, err := os.Stat(exitFile); return err == nil })
		var r fx.Result
		eb, _ := os.ReadFile(exitFile)
		r.Exit, _ = strconv.Atoi(strings.TrimSpace(string(eb)))
		ob, _ := os.ReadFile(filepath.Join(w, "out"))
		er, _ := os.ReadFile(filepath.Join(w, "err"))
		r.Stdout, r.Stderr = string(ob), string(er)
		if r.Exit != 0 {
			t.Fatalf("mcp bridge in the session: exit %d: %s", r.Exit, r.Stderr)
		}
		var echoed bool
		for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
			var p struct {
				ID     int `json:"id"`
				Result struct {
					IsError bool `json:"isError"`
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"result"`
			}
			if json.Unmarshal([]byte(line), &p) != nil || p.ID != 2 {
				continue
			}
			if p.Result.IsError {
				t.Fatalf("tools/call isError: %s", line)
			}
			for _, c := range p.Result.Content {
				_, raw, _ := strings.Cut(c.Text, " _meta=")
				var meta map[string][]string
				scoped := json.Unmarshal([]byte(raw), &meta) == nil && reflect.DeepEqual(meta, map[string][]string{"calendars": {"Acme*", "Work"}})
				echoed = echoed || (strings.HasPrefix(c.Text, "write_note ") && strings.Contains(c.Text, digest) && scoped)
			}
		}
		if !echoed {
			t.Fatal("the write_note call carrying the digest and the grant context as _meta was not echoed by the MCP")
		}
		b, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatalf("the MCP wrote no pid file: %v", err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			t.Fatalf("pid file: %v", err)
		}
		// The process that answered is the one op started: the pid is alive and is the stand-in in mcp mode.
		cmd, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
		if err != nil || !strings.Contains(string(cmd), "mcp") {
			t.Fatalf("pid %d is not the MCP op started: %v", pid, err)
		}
	})
	t.Run("6 clean up in reverse", func(t *testing.T) {
		ok(t, op1.Op(t, "kill", sess))
		for len(undo) > 0 {
			u := undo[len(undo)-1]
			undo = undo[:len(undo)-1]
			ok(t, op1.Op(t, u.args...))
		}
	})
}
