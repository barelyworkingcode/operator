package host

// verb: node add
// owns: internal/cli/host/host_node.go, internal/cli/link/reach.go, internal/cli/node/node_set.go

import (
	"crypto/sha256"
	"encoding/hex"
	"os/exec"
	"strings"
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

	r := ctl.Op(t, "node", "add", name, "--json")
	if r.Exit != 0 {
		t.Fatalf("node add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var added struct {
		Host struct {
			Kind string `json:"kind"`
			Node struct {
				Tailnet map[string]any `json:"tailnet"`
			} `json:"node"`
		} `json:"host"`
	}
	r.JSON(t, &added)
	if added.Host.Kind != "node" || added.Host.Node.Tailnet["name"] != name {
		t.Fatalf("node add: kind %q, tailnet %v, want node on %s: %s", added.Host.Kind, added.Host.Node.Tailnet, name, r.Stdout)
	}
	if _, ok := added.Host.Node.Tailnet["node_id"]; ok {
		t.Fatalf("node add recorded a node_id: %s", r.Stdout)
	}

	// A secret bound to the node host reaches the session started there.
	secret, value, envName := fx.Name(t, "ndk"), fx.Name(t, "optest-fake-node"), "OPT_K"
	if r := ctl.OpStdin(t, value+"\n", "secret", "add", secret); r.Exit != 0 {
		t.Fatalf("secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { ctl.Op(t, "secret", "rm", secret, "--yes") })
	if r := ctl.Op(t, "node", "set", name, "--secret", secret+"=env:"+envName); r.Exit != 0 {
		t.Fatalf("node set --secret: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	sess := fx.Name(t, "ndsess")
	if r := ctl.Op(t, "start", name, "claude", "--dir", t.TempDir(), "--name", sess, "--", "standin env-digest "+envName); r.Exit != 0 {
		t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { peer.Op(t, "kill", sess) })
	peer.WaitState(t, sess, "idle")
	sum := sha256.Sum256([]byte(value))
	if p := peer.Op(t, "peek", sess, "-n", "40"); p.Exit != 0 || !strings.Contains(p.Stdout, "env:"+envName+":"+hex.EncodeToString(sum[:])) {
		t.Fatalf("peek: want the digest of the bound value: exit %d: %s", p.Exit, p.Stdout)
	}

	listRow := func(stage string) map[string]any {
		t.Helper()
		r := ctl.Op(t, "node", "ls", "--json")
		if r.Exit != 0 {
			t.Fatalf("%s: ls: exit %d: %s%s", stage, r.Exit, r.Stdout, r.Stderr)
		}
		var d struct {
			Hosts []map[string]any `json:"hosts"`
		}
		r.JSON(t, &d)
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
	sr := ctl.Op(t, "node", "show", name, "--json")
	if sr.Exit != 0 {
		t.Fatalf("node show: exit %d: %s%s", sr.Exit, sr.Stdout, sr.Stderr)
	}
	var shown struct {
		Kind    string `json:"kind"`
		Secrets []struct {
			Name string `json:"name"`
		} `json:"secrets"`
	}
	sr.JSON(t, &shown)
	if shown.Kind != "node" || len(shown.Secrets) != 1 || shown.Secrets[0].Name != secret {
		t.Fatalf("node show: want kind node with secret %s: %s", secret, sr.Stdout)
	}

	// rm removes the entry only: the peer stays on the tailnet as a node row.
	if r := ctl.Op(t, "node", "rm", name); r.Exit != 0 {
		t.Fatalf("node rm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := ctl.Op(t, "node", "show", name); r.Exit != 3 {
		t.Fatalf("node show after rm: exit %d, want 3: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if row := listRow("after rm"); row["kind"] != "node" {
		t.Fatalf("after rm: kind %v, want node: %v", row["kind"], row)
	}
}
