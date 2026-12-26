package host

// verb: node add
// owns: internal/cli/host/host_node.go, internal/cli/link/reach.go, internal/cli/node/node_set.go

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestNodeAddOK(t *testing.T) {
	// The box has no ssh, so no step below can have used it.
	if p, err := exec.LookPath("ssh"); err == nil {
		t.Fatalf("ssh found at %s: the test cannot show op reaches a node without it", p)
	}
	f := fx.Load(t)
	net := fx.LoopNet(t.TempDir())
	ctl := f.StartNode(t, "ndctl", net)
	peer := f.StartNode(t, "ndpeer", net)
	name := peer.Name

	var added struct {
		Host struct {
			Kind string `json:"kind"`
			Node struct {
				Tailnet map[string]any `json:"tailnet"`
			} `json:"node"`
		} `json:"host"`
	}
	r := ctl.MustOpJSON(t, &added, "node", "add", name, "--json")
	if added.Host.Kind != "node" || added.Host.Node.Tailnet["name"] != name {
		t.Fatalf("node add: kind %q, tailnet %v, want node on %s: %s", added.Host.Kind, added.Host.Node.Tailnet, name, r.Stdout)
	}
	if _, ok := added.Host.Node.Tailnet["node_id"]; ok {
		t.Fatalf("node add recorded a node_id: %s", r.Stdout)
	}

	// A secret bound to the node host reaches the session started there.
	secret, value, envName := fx.Name(t, "ndk"), fx.Name(t, "optest-fake-node"), "OPT_K"
	ctl.AddSecret(t, secret, value)
	ctl.MustOp(t, "node", "set", name, "--secret", secret+"=env:"+envName)
	sess := fx.Name(t, "ndsess")
	ctl.MustOp(t, "start", name, "claude", "--dir", t.TempDir(), "--name", sess, "--", "standin env-digest "+envName)
	t.Cleanup(func() { peer.Op(t, "kill", sess) })
	peer.WaitState(t, sess, "idle")
	sum := sha256.Sum256([]byte(value))
	if p := peer.MustOp(t, "peek", sess, "-n", "40"); !strings.Contains(p.Stdout, "env:"+envName+":"+hex.EncodeToString(sum[:])) {
		t.Fatalf("peek: want the digest of the bound value: %s", p.Stdout)
	}

	listRow := func(stage string) map[string]any {
		t.Helper()
		var d struct {
			Hosts []map[string]any `json:"hosts"`
		}
		r := ctl.MustOpJSON(t, &d, "node", "ls", "--json")
		for _, h := range d.Hosts {
			if h["name"] == name {
				return h
			}
		}
		t.Fatalf("%s: ls lists no row for %s: %s", stage, name, r.Stdout)
		return nil
	}
	row := listRow("registered")
	if _, ok := row["ssh"]; ok || row["kind"] != "node" {
		t.Fatalf("ls row: kind %v, want node with no ssh key: %v", row["kind"], row)
	}
	// evidence: concurrent op CLI processes writing hosts.json lost rows and tool entries before hosts.lock.
	var wg sync.WaitGroup
	for i := range 5 {
		tn := fmt.Sprintf("ct%d", i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := ctl.Op(t, "tool", "add", "local", tn, "--adapter", "claude", "--path", f.Standin); r.Exit != 0 {
				t.Errorf("tool add %s: exit %d: %s%s", tn, r.Exit, r.Stdout, r.Stderr)
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if r := ctl.Op(t, "node", "set", name, "--isolation", "host", "--offers", "container=driver:docker"); r.Exit != 0 {
			t.Errorf("node set %s: exit %d: %s%s", name, r.Exit, r.Stdout, r.Stderr)
		}
	}()
	wg.Wait()
	var tl struct{ Tools []struct{ Name string } }
	ctl.MustOpJSON(t, &tl, "tool", "ls", "local", "--json")
	have := map[string]bool{}
	for _, x := range tl.Tools {
		have[x.Name] = true
	}
	for i := range 5 {
		if tn := fmt.Sprintf("ct%d", i); !have[tn] {
			t.Fatalf("concurrent hosts.json write lost %s: %+v", tn, tl.Tools)
		}
	}

	var shown struct {
		Kind    string `json:"kind"`
		Secrets []struct {
			Name string `json:"name"`
		} `json:"secrets"`
		Isolation *struct {
			Minimum string `json:"minimum"`
		} `json:"isolation"`
	}
	sr := ctl.MustOpJSON(t, &shown, "node", "show", name, "--json")
	if shown.Kind != "node" || len(shown.Secrets) != 1 || shown.Secrets[0].Name != secret || shown.Isolation == nil || shown.Isolation.Minimum != "host" {
		t.Fatalf("node show: want kind node with secret %s and host isolation: %s", secret, sr.Stdout)
	}

	// rm removes the entry only: the peer stays on the tailnet as a node row.
	ctl.MustOp(t, "node", "rm", name)
	if r := ctl.Op(t, "node", "show", name); r.Exit != 3 {
		t.Fatalf("node show after rm: exit %d, want 3: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if row := listRow("after rm"); row["kind"] != "node" {
		t.Fatalf("after rm: kind %v, want node: %v", row["kind"], row)
	}
}
