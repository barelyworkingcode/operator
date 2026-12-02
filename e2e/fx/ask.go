package fx

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Pending is an op process started in the background; Wait returns its result when it exits.
type Pending struct {
	cmd  *exec.Cmd
	out  *bytes.Buffer
	errb *bytes.Buffer
	done chan error
	args []string
}

// AsSessionStart runs op in the background as the named session (OP_SESSION and its live OP_TOKEN, no credential), so
// the node rates it as that session. A protected call waits for the owner; the test ends it if it is still running.
func (n *Node) AsSessionStart(t testing.TB, session string, args ...string) *Pending {
	t.Helper()
	return n.AsSessionStartIn(t, session, "", args...)
}

// AsSessionStartIn is AsSessionStart with stdin as the process input, for a verb that reads a value there.
func (n *Node) AsSessionStartIn(t testing.TB, session, stdin string, args ...string) *Pending {
	t.Helper()
	return n.asSession(t, session, stdin, nil, args)
}

// AsSessionStartEnv is AsSessionStart with k=v pairs added to the process environment.
func (n *Node) AsSessionStartEnv(t testing.TB, session string, env []string, args ...string) *Pending {
	t.Helper()
	return n.asSession(t, session, "", env, args)
}

func (n *Node) asSession(t testing.TB, session, stdin string, env, args []string) *Pending {
	t.Helper()
	p := &Pending{cmd: exec.Command(opBin, args...), out: &bytes.Buffer{}, errb: &bytes.Buffer{}, done: make(chan error, 1), args: args}
	p.cmd.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL=", "OP_SESSION="+session, "OP_TOKEN="+n.liveToken(session), "OP_USAGE_POLL=off")
	p.cmd.Env = append(p.cmd.Env, n.cliEnv...)
	p.cmd.Env = append(p.cmd.Env, env...)
	if stdin != "" {
		p.cmd.Stdin = strings.NewReader(stdin)
	}
	p.cmd.Stdout, p.cmd.Stderr = p.out, p.errb
	if err := p.cmd.Start(); err != nil {
		t.Fatalf("op %s: %v", strings.Join(args, " "), err)
	}
	go func() { p.done <- p.cmd.Wait() }()
	t.Cleanup(func() {
		select {
		case err := <-p.done:
			p.done <- err
		default:
			p.cmd.Process.Kill()
		}
	})
	return p
}

// Wait returns the result when op exits; it fails the test if op is still running after 30 seconds.
func (p *Pending) Wait(t testing.TB) Result {
	t.Helper()
	var err error
	select {
	case err = <-p.done:
		p.done <- err
	case <-time.After(30 * time.Second):
		t.Fatalf("op %s did not exit within 30s; waiting for its exit", strings.Join(p.args, " "))
	}
	r := Result{Stdout: p.out.String(), Stderr: p.errb.String()}
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("op %s: %v", strings.Join(p.args, " "), err)
		}
		r.Exit = ee.ExitCode()
	}
	return r
}

// WaitAsk returns the id of the pending ask from session whose command starts with commandPrefix, once
// `op owner approve --json` lists it.
func (n *Node) WaitAsk(t testing.TB, session, commandPrefix string) string {
	t.Helper()
	var id string
	Eventually(t, 15*time.Second, func() bool {
		r := n.Op(t, "owner", "approve", "--json")
		if r.Exit != 0 {
			return false
		}
		var doc struct {
			Asks []struct {
				ID      string `json:"id"`
				Session string `json:"session"`
				Command string `json:"command"`
			} `json:"asks"`
		}
		if json.Unmarshal([]byte(r.Stdout), &doc) != nil {
			return false
		}
		for _, a := range doc.Asks {
			if a.Session == session && strings.HasPrefix(a.Command, commandPrefix) {
				id = a.ID
				return true
			}
		}
		return false
	})
	return id
}

// StartChief makes the node's chief session (chief set, start chief) and waits until it is idle. The node must be the chief node:
// start it with NoJoin, since a node on the mesh refuses the chief while a peer runs one.
func (n *Node) StartChief(t testing.TB) {
	t.Helper()
	for _, args := range [][]string{{"chief", "set", "--tool", "claude", "--dir", n.Home + "/chief"}, {"start", "chief"}} {
		if r := n.Op(t, args...); r.Exit != 0 {
			t.Fatalf("op %s: exit %d: %s%s", strings.Join(args, " "), r.Exit, r.Stdout, r.Stderr)
		}
	}
	n.WaitState(t, "chief", "idle")
}

// Join puts a node that was started with NoJoin on the mesh, after its chief is running.
func (n *Node) Join(t testing.TB) {
	t.Helper()
	f := Load(t)
	joinMu.Lock()
	defer joinMu.Unlock()
	if f.Tailscale() {
		if r := n.runIn(t, "", JoinKey(t)+"\n", nil, "node", "join", "--key-stdin", "--name", n.Name); r.Exit != 0 {
			t.Fatalf("op node join: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		return
	}
	if r := n.Op(t, "node", "join", "--loop", filepath.Join(Root(), "net"), "--name", n.Name); r.Exit != 0 {
		t.Fatalf("op node join: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}
