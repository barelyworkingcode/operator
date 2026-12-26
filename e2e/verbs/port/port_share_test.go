package port

// verb: port share define
// owns: internal/cli/port/, internal/portmap/

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type shareRule struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source struct {
		Node string `json:"node"`
		Port int    `json:"port"`
	} `json:"source"`
	LocalPort int    `json:"local_port"`
	Enabled   bool   `json:"enabled"`
	Created   string `json:"created"`
}

type shareRig struct {
	t   *testing.T
	n   *fx.Node
	src string // source node name (the fixture peer holding the echo service's loopback)
	x   int    // shared local port
	y   int    // echo port on the source node's loopback
}

func itoa(i int) string { return strconv.Itoa(i) }

// newShareRig starts an operator node and an echo service that answers "pong" to "ping" on a loopback
// port every node's loopback dial reaches, as in TestPortAddOK.
func newShareRig(t *testing.T, name string) *shareRig {
	f := fx.Load(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				if _, err := io.ReadFull(c, make([]byte, 4)); err == nil {
					c.Write([]byte("pong"))
					io.Copy(io.Discard, c)
				}
			}(c)
		}
	}()
	return &shareRig{t: t, n: f.StartNode(t, name, fx.ChiefTag()), src: f.Node(2).Name, x: freePort(t), y: ln.Addr().(*net.TCPAddr).Port}
}

func (r *shareRig) name() string { return "s" + itoa(r.x) }

func (r *shareRig) define() shareRule {
	name := r.name()
	var rule shareRule
	r.n.MustOpJSON(r.t, &rule, "port", "share", "define", r.src+":"+itoa(r.y), itoa(r.x), "--name", name, "--json")
	return rule
}

// exchange reports whether a dial through the shared local port reaches the echo service.
func (r *shareRig) exchange() bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(r.x)), 5*time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Write([]byte("ping")); err != nil {
		return false
	}
	if tc, ok := c.(*net.TCPConn); ok {
		tc.CloseWrite()
	}
	b, err := io.ReadAll(c)
	return err == nil && string(b) == "pong"
}

func (r *shareRig) ls() []shareRule {
	var out struct {
		Shares []shareRule `json:"shares"`
	}
	r.n.MustOpJSON(r.t, &out, "port", "share", "ls", "--json")
	return out.Shares
}

func TestPortShareDefineOK(t *testing.T) {
	t.Parallel()
	r := newShareRig(t, "port-share-define")
	rule := r.define()
	if rule.Name != r.name() || rule.Source.Node != r.src || rule.Source.Port != r.y || rule.LocalPort != r.x || !rule.Enabled || rule.ID == "" {
		t.Fatalf("share define json: %+v", rule)
	}
	if !r.exchange() {
		t.Fatal("dial through the shared local port did not reach the echo service")
	}

	// The rule is persisted, so restarting the node that holds the listener needs no re-define.
	if res := r.n.Lifecycle(t, "node", "restart"); res.Exit != 0 {
		t.Fatalf("node restart: exit %d: %s%s", res.Exit, res.Stdout, res.Stderr)
	}
	fx.Eventually(t, 20*time.Second, r.exchange)
	found := false
	for _, got := range r.ls() {
		if got.Name == r.name() && got.Enabled {
			found = true
		}
	}
	if !found {
		t.Fatal("ls does not list the rule as enabled after restart")
	}
}

// setPort points the mesh port of n in the loop registry at port and returns the one it had; 0 leaves n listed and silent.
func setPort(t *testing.T, netDir string, n *fx.Node, port int) (had int) {
	path := filepath.Join(netDir, "op-"+n.Name+".json")
	var rec map[string]any
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &rec)
	}
	if err != nil {
		t.Error(err)
		return 0
	}
	ports := rec["ports"].(map[string]any)
	was, _ := ports["7180"].(float64)
	had = int(was)
	ports["7180"] = port
	if port == 0 {
		delete(ports, "7180")
	}
	if b, err = json.Marshal(rec); err == nil {
		err = os.WriteFile(path, b, 0o644)
	}
	if err != nil {
		t.Error(err)
	}
	return had
}

// goneAtShareCall puts a relay in front of n: a connection whose request line holds match runs gone and ends without a
// reply, and returns the port n had. A match that is not share.ls keeps share.ls calls flowing through the relay.
func goneAtShareCall(t *testing.T, netDir string, n *fx.Node, match string, gone func()) (had int) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	had = setPort(t, netDir, n, ln.Addr().(*net.TCPAddr).Port)
	node := net.JoinHostPort("127.0.0.1", itoa(had))
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				up, err := net.Dial("tcp", node)
				if err != nil {
					return
				}
				defer up.Close()
				go io.Copy(c, up)
				in := bufio.NewReader(c)
				for {
					line, err := in.ReadBytes('\n')
					if err != nil {
						return
					}
					if bytes.Contains(line, []byte(match)) && !bytes.Contains(line, []byte(`"share.ls"`)) {
						gone()
						return
					}
					up.Write(line)
				}
			}()
		}
	}()
	return had
}

// TestPortShareDefineContainersOK runs on a loop network of its own: the chief node is the source, so the worker
// container node is the only one that can hold the shared ports.
// evidence: in real use a shared model server answered on every host node, while agents in worker containers needed a firewall hole to reach it.
func TestPortShareDefineContainersOK(t *testing.T) {
	fx.LoopOnly(t, "loopnet tags are tested without Tailscale")
	t.Parallel()
	r := newShareRig(t, "port-share-ctr")
	f := fx.Load(t)
	netDir := filepath.Join(fx.Root(), "net-"+fx.Name(t, "ps"))
	chief := f.StartNode(t, "psc", fx.NoJoin())
	chief.MustOp(t, "node", "join", "--loop", netDir, "--name", chief.Name, "--tag", "tag:op-chief")
	chief.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(chief.Home, "chief"))
	chief.MustOp(t, "start", "chief")
	chief.OnLoopNet(netDir)
	r.n, r.src = chief, "local"
	define := func(name string, flags ...string) (rule struct {
		ID         string `json:"id"`
		Containers bool   `json:"containers"`
	}) {
		r.x = freePort(t)
		chief.MustOpJSON(t, &rule, append([]string{"port", "share", "define", "local:" + itoa(r.y), itoa(r.x), "--name", name, "--json"}, flags...)...)
		return rule
	}

	// A container that joins after the define takes the rule by itself.
	define("later", "--containers")
	w := f.StartNode(t, "psw", fx.NoJoin(), fx.NoTool(), fx.ContainerNode(t))
	w.MustOp(t, "node", "join", "--loop", netDir, "--name", w.Name, "--tag", "tag:op-worker")
	fx.Eventually(t, 20*time.Second, r.exchange)

	// A running container listens once define returns.
	if rule := define("running", "--containers"); !rule.Containers || !r.exchange() {
		t.Fatalf("share with --containers: json %+v, or no exchange through the container's port", rule)
	}

	// A host-only rule gives the container no listener, and the source refuses its dial.
	rule := define("hostonly")
	if c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", itoa(r.x))); err == nil {
		c.Close()
		t.Fatal("the container listens for a host-only share")
	}
	res, err := chief.LoopCallParams(t, w, "port.dial", `{"id":"`+rule.ID+`"}`)
	if e, _ := res["error"].(map[string]any); err != nil || rule.Containers || e["code"] != "forbidden" {
		t.Fatalf("port.dial of a host-only share from a container: %v %v, rule %+v", res, err, rule)
	}

	// A peer that missed define gets the rule from a later enable, and a host-only rule never lands on a worker.
	w.OnLoopNet(netDir)
	wHas := func(name string) (bool, bool) {
		res, err := w.LoopCall(t, chief, "share.ls")
		if err != nil {
			t.Fatalf("share.ls on w: %v", err)
		}
		result, _ := res["result"].(map[string]any)
		shares, _ := result["shares"].([]any)
		for _, s := range shares {
			if m, ok := s.(map[string]any); ok && m["name"] == name {
				return true, m["enabled"] == true
			}
		}
		return false, false
	}
	had := setPort(t, netDir, w, 0)
	define("missed", "--containers")
	setPort(t, netDir, w, had)
	if held, _ := wHas("missed"); held {
		t.Fatal("w holds missed before enable")
	}
	chief.MustOp(t, "port", "share", "enable", "missed")
	if held, enabled := wHas("missed"); !held || !enabled {
		t.Fatalf("w holds missed=%v enabled=%v after enable", held, enabled)
	}
	define("hostonly2")
	chief.MustOp(t, "port", "share", "enable", "hostonly2")
	if held, _ := wHas("hostonly2"); held {
		t.Fatal("w holds the host-only rule hostonly2 after enable")
	}

	// A peer that stops at the fallback share.add is named not reached, and a later enable delivers the rule.
	had = setPort(t, netDir, w, 0)
	define("missed2", "--containers")
	setPort(t, netDir, w, had)
	had = goneAtShareCall(t, netDir, w, `"share.add"`, func() {})
	en := chief.Op(t, "port", "share", "enable", "missed2")
	if en.Exit != 0 || !strings.Contains(en.Stdout, "not reached: "+w.Name) {
		t.Fatalf("enable with w stopping at share.add: exit %d, printed %q %q", en.Exit, en.Stdout, en.Stderr)
	}
	setPort(t, netDir, w, had)
	if held, _ := wHas("missed2"); held {
		t.Fatal("w holds missed2 after its share.add was dropped")
	}
	chief.MustOp(t, "port", "share", "enable", "missed2")
	if held, enabled := wHas("missed2"); !held || !enabled {
		t.Fatalf("w holds missed2=%v enabled=%v after a direct enable", held, enabled)
	}

	// Two peers stop during the define, w in its turn and z between the listing and its turn. Both are named, and the
	// other nodes keep the rule. z has a node row, as a node the owner added does.
	z := f.StartNode(t, "psz", fx.NoJoin(), fx.NoTool())
	z.MustOp(t, "node", "join", "--loop", netDir, "--name", z.Name)
	chief.MustOp(t, "node", "add", z.Name)
	zPort := 0
	stopZ := func() { zPort = setPort(t, netDir, z, 0) }
	goneAtShareCall(t, netDir, w, `"share.`, func() { stopZ() })
	r.x = freePort(t)
	src := "local:" + itoa(r.y)
	out := chief.MustOp(t, "port", "share", "define", src, itoa(r.x), "--name", "gone", "--containers").Stdout
	if want := "shared gone: " + src + " as localhost:" + itoa(r.x) + "\nnot reached: " + w.Name + "\nnot reached: " + z.Name + "\n"; out != want {
		t.Fatalf("define with two peers that stop printed %q, want %q", out, want)
	}
	if !slices.ContainsFunc(r.ls(), func(s shareRule) bool { return s.Name == "gone" && s.Enabled && s.LocalPort == r.x }) {
		t.Fatal("the rule is gone after a define that succeeded")
	}

	// The other verbs name them too. Here z has no node row and drops off the peer list, as a node that is shut down does.
	chief.MustOp(t, "node", "rm", z.Name)
	rec := filepath.Join(netDir, "op-"+z.Name+".json")
	setPort(t, netDir, z, zPort)
	stopZ = func() { os.Rename(rec, rec+".off") }
	for _, v := range [][2]string{{"disable", "disabled share gone"}, {"enable", "enabled share gone"}, {"rm", "removed share gone"}} {
		res := chief.Op(t, "port", "share", v[0], "gone")
		if want := v[1] + "\nnot reached: " + w.Name + "\nnot reached: " + z.Name + "\n"; res.Exit != 0 || res.Stdout != want {
			t.Errorf("%s with two peers that stop: exit %d, printed %q %q, want %q", v[0], res.Exit, res.Stdout, res.Stderr, want)
		}
		os.Rename(rec+".off", rec)
	}
}
