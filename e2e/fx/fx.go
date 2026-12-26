// Package fx is the library of the tests that run inside the box: run op on a node as the operator, as a
// worker or with no login, make unique names, clean up. It imports nothing from this module's internal
// packages, so a test stays black-box.
package fx

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var opBin = Bin("op")

func Bin(name string) string {
	dir := os.Getenv("OPTEST_BIN")
	if dir == "" {
		dir = "/opt/optest"
	}
	return filepath.Join(dir, name)
}

func Root() string {
	if root := os.Getenv("OPTEST_ROOT"); root != "" {
		return root
	}
	return "/t"
}

func CheckRoot() error {
	if os.Getenv("OPTEST_ROOT") != "" && os.Getenv("OP_TEST_INPLACE") != "1" {
		return errors.New("OPTEST_ROOT requires OP_TEST_INPLACE=1")
	}
	_, err := SafeRoot(Root())
	return err
}

// SafeRoot resolves a proposed test path, including when its final components do not exist yet.
func SafeRoot(path string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	state, err := resolvePath(filepath.Join(home, ".op"))
	if err != nil {
		return "", err
	}
	resolved, err := resolvePath(path)
	if err != nil {
		return "", err
	}
	if resolved == state || strings.HasPrefix(resolved, state+string(filepath.Separator)) {
		return "", fmt.Errorf("%s resolves inside the caller's ~/.op (%s)", path, resolved)
	}
	return resolved, nil
}

func resolvePath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if !os.IsNotExist(err) {
		return resolved, err
	}
	if _, statErr := os.Lstat(path); !os.IsNotExist(statErr) {
		return "", err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", err
	}
	resolved, err = resolvePath(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolved, filepath.Base(path)), nil
}

// Tailscale reports whether the run's nodes are on the dev tailnet and not on loopnet.
func (f *Fixture) Tailscale() bool { return f.Net == "tailscale" }

// LoopOnly skips the test on a Tailscale run. The skip is counted in the summary line of optest run; why says what loopnet
// has that the tailnet has not, and docs/testing/tailscale-full.md lists it.
func LoopOnly(t testing.TB, why string) {
	t.Helper()
	if Load(t).Tailscale() {
		t.Skip("loop only: " + why)
	}
}

// TailscaleOnly skips the test on a loopnet run, counted like LoopOnly.
func TailscaleOnly(t testing.TB, why string) {
	t.Helper()
	if !Load(t).Tailscale() {
		t.Skip("tailscale only: " + why)
	}
}

// WireSecret reads the dev tailnet OAuth secret for a wire test.
func WireSecret(t testing.TB) string {
	t.Helper()
	secret, err := ReadWireSecret()
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

// ReadWireSecret reads the dev tailnet OAuth secret.
func ReadWireSecret() (string, error) {
	return readWireSecret("OPTEST_WIRE_SECRET_FILE", "OPTEST_WIRE_SECRET", Root(), "secret",
		"no dev tailnet credential; run with --net tailscale and bind TS_DEV_KEY, TS_DEV_CLIENT_ID and TS_DEV_TAILNET with op project set <p> --secret <name>=env:<binding>")
}

// WireChiefSecret reads the dev tailnet chief OAuth secret (tag:op-chief) for a wire test.
func WireChiefSecret(t testing.TB) string {
	t.Helper()
	secret, err := ReadWireChiefSecret(Root())
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

// ReadWireChiefSecret reads the dev tailnet chief OAuth secret from env or <root>/wire/chief-secret.
func ReadWireChiefSecret(root string) (string, error) {
	if root == "" {
		root = Root()
	}
	return readWireSecret("OPTEST_WIRE_CHIEF_SECRET_FILE", "OPTEST_WIRE_CHIEF_SECRET", root, "chief-secret",
		"no dev tailnet chief credential; run with --net tailscale and bind TS_DEV_CHIEF_KEY with op project set <p> --secret <name>=env:<binding>")
}

func readWireSecret(fileEnv, valEnv, root, name, errMsg string) (string, error) {
	path := os.Getenv(fileEnv)
	if path == "" {
		if value, ok := os.LookupEnv(valEnv); ok {
			return strings.TrimSpace(value), nil
		}
		path = filepath.Join(root, "wire", name)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", errors.New(errMsg)
	}
	return strings.TrimSpace(string(b)), nil
}

// JoinKey mints one ephemeral join key on the dev tailnet, for op node join --key-stdin. Its tag is tag:op, or
// tag:op-chief with the flag --chief.
func JoinKey(t testing.TB, flags ...string) string {
	t.Helper()
	out, err := exec.Command(Bin("fixture"), append([]string{"key"}, flags...)...).Output()
	if err != nil {
		t.Fatalf("fixture key: %v", err)
	}
	return strings.TrimSpace(string(out))
}

type Fixture struct {
	Run     string `json:"run"`
	Net     string `json:"net"`
	Chief   string `json:"chief"`
	Standin string `json:"standin"`
	MCP     string `json:"mcp"`
	nodes   []*Node
}

type Node struct {
	Name       string   `json:"name"`
	Home       string   `json:"home"`
	Credential string   `json:"credential"`
	cliEnv     []string // set for every op call on the node
	noRecord   bool     // a container node (OP_CONTAINER=1) reads host, and a node on a net of its own or with the chief tag has no chief row
	netDir     string   // the loop network the node joined by hand, when it is not the fixture's
}

type Result struct {
	Exit   int
	Stdout string
	Stderr string
}

// JSON decodes Stdout into v.
func (r Result) JSON(t testing.TB, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(r.Stdout), v); err != nil {
		t.Fatalf("stdout is not json: %v: %s", err, r.Stdout)
	}
}

// Load reads the fixture file that OPTEST_FIXTURE names.
func Load(t testing.TB) *Fixture {
	t.Helper()
	if err := CheckRoot(); err != nil {
		t.Fatal(err)
	}
	path := os.Getenv("OPTEST_FIXTURE")
	if path == "" {
		t.Fatal("OPTEST_FIXTURE is not set: run through optest run")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Fixture
		Nodes []*Node `json:"nodes"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	f := raw.Fixture
	f.nodes = raw.Nodes
	for _, n := range f.nodes {
		n.cliEnv = append(n.cliEnv, "OP_DOCKER_IMAGE="+driverImage)
	}
	return &f
}

// Node is node i, counting from 0: op1 is Node(0).
func (f *Fixture) Node(i int) *Node {
	if i < 0 || i >= len(f.nodes) {
		panic(fmt.Sprintf("fx: node %d of %d", i, len(f.nodes)))
	}
	return f.nodes[i]
}

func (n *Node) run(t testing.TB, cred string, env []string, args ...string) Result {
	t.Helper()
	return n.runIn(t, cred, "", env, args...)
}

func (n *Node) runIn(t testing.TB, cred, stdin string, env []string, args ...string) Result {
	t.Helper()
	c := exec.Command(opBin, args...)
	if stdin != "" {
		c.Stdin = strings.NewReader(stdin)
	}
	c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL="+cred, "OP_SESSION=", "OP_USAGE_POLL=off")
	c.Env = append(c.Env, n.cliEnv...)
	c.Env = append(c.Env, env...)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	err := c.Run()
	r := Result{Stdout: out.String(), Stderr: errb.String()}
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("op %s: %v", strings.Join(args, " "), err)
		}
		r.Exit = ee.ExitCode()
	}
	return r
}

func (n *Node) credential(t testing.TB) string {
	t.Helper()
	b, err := os.ReadFile(n.Credential)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// Op runs op on the node as the operator.
func (n *Node) Op(t testing.TB, args ...string) Result {
	t.Helper()
	return n.run(t, n.credential(t), nil, args...)
}

// OpEnv is Op with k=v pairs set in the CLI's own environment for this one call.
func (n *Node) OpEnv(t testing.TB, env []string, args ...string) Result {
	t.Helper()
	return n.run(t, n.credential(t), env, args...)
}

// PageURL is the page link of this node, as `op page link --json` gives it to the operator. It fails the test when
// the node does not serve the page, which is the case on every node but op1 and on op1 when the run did not select page tests.
func (n *Node) PageURL(t testing.TB) string {
	t.Helper()
	u, err := n.PageURLErr(t)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// PageURLErr is PageURL returning the error, for a test that expects it.
func (n *Node) PageURLErr(t testing.TB) (string, error) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(n.Home, ".op", "page.json")); err != nil {
		return "", errors.New("op1 does not serve the page: the run did not select page tests")
	}
	r := n.Op(t, "page", "link", "--json")
	if r.Exit != 0 {
		return "", fmt.Errorf("op page link: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var res struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(r.Stdout), &res); err != nil || res.URL == "" {
		return "", fmt.Errorf("op page link --json: no url: %s", r.Stdout)
	}
	return res.URL, nil
}

// OpStdin runs op on the node as the operator with stdin as its input.
func (n *Node) OpStdin(t testing.TB, stdin string, args ...string) Result {
	t.Helper()
	return n.runIn(t, n.credential(t), stdin, nil, args...)
}

func (n *Node) must(t testing.TB, r Result, args ...string) Result {
	t.Helper()
	if r.Exit != 0 {
		t.Fatalf("op %s: exit %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), r.Exit, r.Stdout, r.Stderr)
	}
	return r
}

// MustOp runs Op and fails t if exit != 0.
func (n *Node) MustOp(t testing.TB, args ...string) Result {
	t.Helper()
	return n.must(t, n.Op(t, args...), args...)
}

// MustOpStdin runs OpStdin and fails t if exit != 0.
func (n *Node) MustOpStdin(t testing.TB, stdin string, args ...string) Result {
	t.Helper()
	return n.must(t, n.OpStdin(t, stdin, args...), args...)
}

// MustOpEnv runs OpEnv and fails t if exit != 0.
func (n *Node) MustOpEnv(t testing.TB, env []string, args ...string) Result {
	t.Helper()
	return n.must(t, n.OpEnv(t, env, args...), args...)
}

// MustOpJSON runs MustOp and decodes stdout JSON into dst (when non-nil).
func (n *Node) MustOpJSON(t testing.TB, dst any, args ...string) Result {
	t.Helper()
	r := n.MustOp(t, args...)
	if dst != nil {
		r.JSON(t, dst)
	}
	return r
}

// MustAsWorker runs AsWorker and fails t if exit != 0.
func (n *Node) MustAsWorker(t testing.TB, session string, args ...string) Result {
	t.Helper()
	return n.must(t, n.AsWorker(t, session, args...), args...)
}

// HoldMCP gives the node the project's MCP credential and this node as node1, as a container launch does, so
// `op mcp bridge` on the node reaches the node's own MCPs. The credential goes in on stdin, never in an argument.
func (n *Node) HoldMCP(t testing.TB, credential string) {
	t.Helper()
	c := exec.Command(Bin("fixture"), "hold", "--home", n.Home)
	c.Stdin = strings.NewReader(credential)
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("fixture hold: %v: %s", err, out)
	}
}

// OpNoLogin runs op on the node with no login and no session.
func (n *Node) OpNoLogin(t testing.TB, args ...string) Result {
	t.Helper()
	return n.run(t, "", nil, args...)
}

// OpNoLoginEnv is OpNoLogin with k=v pairs set in the CLI's own environment for this one call.
func (n *Node) OpNoLoginEnv(t testing.TB, env []string, args ...string) Result {
	t.Helper()
	return n.run(t, "", env, args...)
}

var counter atomic.Int64

// Name is <prefix>-<6 hex of t.Name()>-<n>: unique in the run, and the same test run twice gets two names.
func Name(t testing.TB, prefix string) string {
	sum := sha1.Sum([]byte(t.Name()))
	return fmt.Sprintf("%s-%s-%d", prefix, hex.EncodeToString(sum[:])[:6], counter.Add(1))
}

type sessionCfg struct {
	dir, msg, prefix string
	extra            []string
}

type SessionOpt func(*sessionCfg)

// Dir sets the folder the session works in; default a folder of the test's own.
func Dir(d string) SessionOpt { return func(c *sessionCfg) { c.dir = d } }

// Message sets the first message.
func Message(m string) SessionOpt { return func(c *sessionCfg) { c.msg = m } }

// Flags adds flags to op start, such as --role operator.
func Flags(a ...string) SessionOpt { return func(c *sessionCfg) { c.extra = append(c.extra, a...) } }

// Prefix sets the prefix of the unique name; default w.
func Prefix(p string) SessionOpt { return func(c *sessionCfg) { c.prefix = p } }

// Session starts a stand-in session on the node under a unique name and kills it when the test ends.
func (n *Node) Session(t testing.TB, opts ...SessionOpt) string {
	t.Helper()
	c := sessionCfg{prefix: "w"}
	for _, o := range opts {
		o(&c)
	}
	if c.dir == "" {
		c.dir = t.TempDir()
	}
	name := Name(t, c.prefix)
	args := []string{"start", "local", "claude", "--dir", c.dir, "--name", name}
	args = append(args, c.extra...)
	if c.msg != "" {
		args = append(args, "--", c.msg)
	}
	if r := n.Op(t, args...); r.Exit != 0 {
		t.Fatalf("op start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "kill", name) })
	return name
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// AsClaim runs op args with OP_SESSION and that session's live OP_TOKEN: the node rates it as that session.
func (n *Node) AsClaim(t testing.TB, session string, args ...string) Result {
	t.Helper()
	return n.run(t, "", []string{"OP_SESSION=" + session, "OP_TOKEN=" + n.liveToken(session)}, args...)
}

// Token is the session's live OP_TOKEN, for a hello the test writes itself.
func (n *Node) Token(session string) string { return n.liveToken(session) }

// liveToken is OP_TOKEN in the environment of the session's harness (the pid in its state.json). It waits up to 15s for
// a running harness, since a node restart resumes the session shortly after it answers, then gives "".
func (n *Node) liveToken(session string) string {
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		var st struct {
			State string `json:"state"`
			PID   int    `json:"pid"`
		}
		b, err := os.ReadFile(filepath.Join(n.Home, ".op", "sessions", session, "state.json"))
		if err != nil || json.Unmarshal(b, &st) != nil || st.PID == 0 || st.State == "exited" {
			continue
		}
		env, _ := os.ReadFile(fmt.Sprintf("/proc/%d/environ", st.PID))
		for _, kv := range bytes.Split(env, []byte{0}) {
			if v, ok := bytes.CutPrefix(kv, []byte("OP_TOKEN=")); ok {
				return string(v)
			}
		}
	}
	return ""
}

// AsWorker runs op args inside the session, so the caller is that worker. The session is sent a stand-in
// `sh` line that runs op and journals its exit, stdout and stderr to files this reads back.
func (n *Node) AsWorker(t testing.TB, session string, args ...string) Result {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	q := []string{opBin}
	for _, a := range args {
		q = append(q, quote(a))
	}
	q[0] = quote(q[0])
	exit := filepath.Join(dir, "exit")
	line := fmt.Sprintf("standin sh %s >%s 2>%s; echo $? >%s",
		strings.Join(q, " "), quote(filepath.Join(dir, "out")), quote(filepath.Join(dir, "err")), quote(exit+".tmp"))
	line += "; mv " + quote(exit+".tmp") + " " + quote(exit)
	if r := n.Op(t, "send", session, line); r.Exit != 0 {
		t.Fatalf("op send: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	Eventually(t, 30*time.Second, func() bool { _, err := os.Stat(exit); return err == nil })
	var r Result
	b, _ := os.ReadFile(exit)
	fmt.Sscan(string(b), &r.Exit)
	o, _ := os.ReadFile(filepath.Join(dir, "out"))
	e, _ := os.ReadFile(filepath.Join(dir, "err"))
	r.Stdout, r.Stderr = string(o), string(e)
	return r
}

// Eventually polls ok every 50 ms until it is true; it fails the test after d.
func Eventually(t testing.TB, d time.Duration, ok func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for !ok() {
		if time.Now().After(end) {
			t.Fatalf("not true after %s", d)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

var joinMu sync.Mutex

// LockJoin serialises a direct op node join with StartNode's joins so concurrent loop joins do not claim the same address.
func LockJoin() func() {
	joinMu.Lock()
	return joinMu.Unlock
}

type nodeCfg struct {
	noJoin   bool
	noTool   bool
	chiefTag bool
	loopNet  string
	cliEnv   []string
	env      []string
}

type NodeOpt func(*nodeCfg)

// NoJoin starts the node without joining the loop registry; the test joins it.
func NoJoin() NodeOpt { return func(c *nodeCfg) { c.noJoin = true } }

// NoTool starts the node without the stand-in tool: it holds no configuration of its own.
func NoTool() NodeOpt { return func(c *nodeCfg) { c.noTool = true } }

// ChiefTag joins the node as tag:op-chief on a Tailscale run, so its peers believe its operator. Such a node pins to no
// chief, so it gets the stand-in tool and a login of its own. On loopnet it does nothing: the untagged join is believed.
func ChiefTag() NodeOpt { return func(c *nodeCfg) { c.chiefTag = true } }

// LoopNet joins the node to dir instead of the fixture's loop registry, so it does not pin to op1.
func LoopNet(dir string) NodeOpt { return func(c *nodeCfg) { c.loopNet = dir } }

const driverImage = "op-worker:optest-driver"

var (
	driverImageOnce sync.Once
	driverImageErr  error
)

// InstallDriverScript copies drivers/<name> (found from the working directory up to go.mod) into stateDir/drivers.
func InstallDriverScript(stateDir, name string) error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			break
		}
		up := filepath.Dir(dir)
		if up == dir {
			return errors.New("go.mod not found above the working directory")
		}
		dir = up
	}
	script, err := os.ReadFile(filepath.Join(dir, "drivers", name))
	if err != nil {
		return err
	}
	drivers := filepath.Join(stateDir, "drivers")
	if err := os.MkdirAll(drivers, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(drivers, name), script, 0o700)
}

func driverScript(t testing.TB, stateDir string) {
	t.Helper()
	if err := InstallDriverScript(stateDir, "docker"); err != nil {
		t.Fatal(err)
	}
}

// DriverImageEnv builds the one fake image the driver's workers run, once per process, and returns the OP_DOCKER_IMAGE setting that names it.
func DriverImageEnv() (string, error) {
	driverImageOnce.Do(func() {
		ctx, err := os.MkdirTemp("", "optest-image-")
		if err != nil {
			driverImageErr = err
			return
		}
		defer os.RemoveAll(ctx)
		if err := os.WriteFile(filepath.Join(ctx, "Dockerfile"), []byte("FROM scratch\nLABEL op.test=1\n"), 0o600); err != nil {
			driverImageErr = err
			return
		}
		if out, err := exec.Command("docker", "build", "-t", driverImage, ctx).CombinedOutput(); err != nil {
			driverImageErr = fmt.Errorf("docker build %s: %v: %s", driverImage, err, out)
		}
	})
	return "OP_DOCKER_IMAGE=" + driverImage, driverImageErr
}

func driverEnv(t testing.TB) string {
	t.Helper()
	e, err := DriverImageEnv()
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// Env sets k=v in the environment of the node's own process (the node up step).
func Env(k, v string) NodeOpt { return func(c *nodeCfg) { c.env = append(c.env, k+"="+v) } }

// ContainerNode runs the node as a worker container node (OP_CONTAINER=1) with a fresh host key, and every op call on
// it presents the key, so the console is the operator there.
func ContainerNode(t testing.TB) NodeOpt {
	b := make([]byte, 32)
	rand.Read(b)
	key := hex.EncodeToString(b)
	sum := sha256.Sum256([]byte(key))
	return func(c *nodeCfg) {
		c.env = append(c.env, "OP_CONTAINER=1", "OP_HOST_KEY_SHA256="+hex.EncodeToString(sum[:]))
		c.cliEnv = append(c.cliEnv, "OP_TOKEN="+key)
	}
}

// StartNode starts a fourth node of this run at /t/<name>-<rand> on the run's loop registry, with the
// stand-in tool and, unless it pins to op1's chief, an operator login (on a Tailscale run it joins the dev tailnet as optest-<run>-<dir>), and stops it and removes its folder when the test ends.
// It is the node a test may restart, upgrade or take down; op1-op3 are never touched.
func (f *Fixture) StartNode(t testing.TB, name string, opts ...NodeOpt) *Node {
	t.Helper()
	cfg := nodeCfg{}
	for _, o := range opts {
		o(&cfg)
	}
	sum := sha1.Sum([]byte(t.Name() + fmt.Sprint(counter.Add(1))))
	dir := name + "-" + hex.EncodeToString(sum[:])[:4]
	e := driverEnv(t)
	cfg.env = append(cfg.env, e)
	cfg.cliEnv = append(cfg.cliEnv, e)
	n := &Node{Name: dir, Home: filepath.Join(Root(), dir), cliEnv: cfg.cliEnv, noRecord: cfg.loopNet != "" || (cfg.chiefTag && f.Tailscale()) || slices.Contains(cfg.env, "OP_CONTAINER=1")}
	if f.Tailscale() && cfg.loopNet == "" {
		n.Name = "optest-" + f.Run + "-" + dir
	}
	n.Credential = filepath.Join(n.Home, ".optest", "credential")
	stateDir := filepath.Join(n.Home, ".op")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "hosts.json"), []byte(`{"hosts":[{"name":"local","kind":"local","isolation":{"minimum":"host","offers":{"container":"driver:docker"}}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	driverScript(t, stateDir)
	t.Cleanup(func() {
		// op node down is an operator verb: without the login it is refused and the node would outlive its test, and
		// the page phase would count its sessions.
		cred := ""
		if b, err := os.ReadFile(n.Credential); err == nil {
			cred = strings.TrimSpace(string(b))
		}
		onTailnet := f.Tailscale() && cfg.loopNet == ""
		if onTailnet {
			n.run(t, cred, nil, "node", "leave")
		}
		n.run(t, cred, nil, "node", "down")
		if onTailnet {
			// The control plane lists a dead ephemeral device online for a while; peers would dial it until it expires.
			if out, err := exec.Command(Bin("fixture"), "rmdev", "op-"+n.Name).CombinedOutput(); err != nil {
				t.Logf("fixture rmdev op-%s: %v: %s", n.Name, err, out)
			}
		}
		os.RemoveAll(n.Home)
	})
	// Two joins at once can be handed the same loop address (MERGE-CHECKLIST), so joins go one at a time.
	joinMu.Lock()
	defer joinMu.Unlock()
	steps := [][]string{{"node", "up"}}
	pinned := !cfg.noJoin && cfg.loopNet == "" && !(cfg.chiefTag && f.Tailscale())
	if !cfg.noTool && !pinned {
		steps = append(steps, []string{"tool", "add", "local", "claude", "--adapter", "claude", "--path", f.Standin})
	}
	if !cfg.noJoin && (cfg.loopNet != "" || !f.Tailscale()) {
		netDir := cfg.loopNet
		if netDir == "" {
			netDir = filepath.Join(Root(), "net")
		}
		steps = append(steps, []string{"node", "join", "--loop", netDir, "--name", dir})
	}
	for i, args := range steps {
		var env []string
		if i == 0 {
			env = cfg.env
		}
		if r := n.run(t, "", env, args...); r.Exit != 0 {
			t.Fatalf("op %s: exit %d: %s%s", strings.Join(args, " "), r.Exit, r.Stdout, r.Stderr)
		}
	}
	if !cfg.noJoin && cfg.loopNet == "" && f.Tailscale() {
		var flags []string
		if cfg.chiefTag {
			flags = []string{"--chief"}
		}
		if r := n.runIn(t, "", JoinKey(t, flags...)+"\n", nil, "node", "join", "--key-stdin", "--name", n.Name); r.Exit != 0 {
			t.Fatalf("op node join: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	}
	if pinned {
		// It pins to op1's chief and runs no passkey ceremony: its console needs no login.
		if err := os.MkdirAll(filepath.Dir(n.Credential), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(n.Credential, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	} else {
		c := exec.Command(Bin("fixture"), "login", "--home", n.Home, "--key", filepath.Join(n.Home, ".optest", "passkey.json"))
		c.Env = append(os.Environ(), n.cliEnv...)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("login %s: %v: %s", dir, err, out)
		}
	}
	if !cfg.noJoin {
		n.record(t, f)
	}
	return n
}

// Bg starts op on the node as the operator and leaves it running; it is killed when the test ends.
func (n *Node) Bg(t testing.TB, args ...string) {
	t.Helper()
	c := exec.Command(opBin, args...)
	c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL="+n.credential(t), "OP_SESSION=")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c.Process.Kill()
		c.Wait()
	})
}

// LaunchBrief is the launch section of an op ps --launch --json row.
type LaunchBrief struct {
	Argv        []string `json:"argv"`
	PromptHead  string   `json:"prompt_head"`
	PromptBytes int      `json:"prompt_bytes"`
}

// Row is one session of op ps --json.
type Row struct {
	Name      string       `json:"name"`
	State     string       `json:"state"`
	Reason    string       `json:"reason"`
	Role      string       `json:"role"`
	Title     string       `json:"title"`
	LastLine  string       `json:"last_line"`
	Tool      string       `json:"tool"`
	Config    string       `json:"config"`
	Dir       string       `json:"dir"`
	Project   string       `json:"project"`
	Topic     string       `json:"topic"`
	LeadOf    string       `json:"lead_of"`
	Agent     string       `json:"agent"`
	Revision  string       `json:"agent_revision"`
	Model     string       `json:"model"`
	Effort    string       `json:"effort"`
	OpenCall  string       `json:"open_call"`
	CanCancel bool         `json:"can_cancel"`
	Launch    *LaunchBrief `json:"launch"`
}

// PsRows runs `op ps <args...> --json` and returns its sessions.
func (n *Node) PsRows(t testing.TB, args ...string) []Row {
	t.Helper()
	cmd := append([]string{"ps"}, args...)
	if !slices.Contains(cmd, "--json") {
		cmd = append(cmd, "--json")
	}
	var doc struct {
		Sessions []Row `json:"sessions"`
	}
	n.MustOpJSON(t, &doc, cmd...)
	return doc.Sessions
}

// PsRow returns the named session row from `op ps <args...> --json`, and false when absent.
func (n *Node) PsRow(t testing.TB, name string, args ...string) (Row, bool) {
	t.Helper()
	for _, s := range n.PsRows(t, args...) {
		if s.Name == name {
			return s, true
		}
	}
	return Row{}, false
}

// MustPsRow returns the named session row from `op ps <args...> --json` or fails t.
func (n *Node) MustPsRow(t testing.TB, name string, args ...string) Row {
	t.Helper()
	row, ok := n.PsRow(t, name, args...)
	if !ok {
		t.Fatalf("op ps %s does not list %s", strings.Join(args, " "), name)
	}
	return row
}

// Ps returns the row of the session in op ps local --json, and false when it is not listed.
func (n *Node) Ps(t testing.TB, name string) (Row, bool) {
	t.Helper()
	return n.PsRow(t, name, "local")
}

// WaitState polls op ps until the session is in state.
func (n *Node) WaitState(t testing.TB, name, state string) Row {
	t.Helper()
	var row Row
	Eventually(t, 30*time.Second, func() bool {
		var ok bool
		row, ok = n.Ps(t, name)
		return ok && row.State == state
	})
	return row
}

// Hold makes the session busy on `standin hold <fifo>` and returns once ps says busy. The turn ends when
// the test ends, because the session is killed and the FIFO is unblocked then.
func (n *Node) Hold(t testing.TB, session string) {
	t.Helper()
	fifo := MkFIFO(t, "", "hold")
	n.MustOp(t, "send", session, "standin hold "+fifo)
	n.WaitState(t, session, "busy")
}

// RunPty runs op args on the node as the operator on a pty (script -qec) and types ctrl-] until op exits,
// the key that detaches op start --attach and op attach. It returns op's exit and what it wrote.
func (n *Node) RunPty(t testing.TB, args ...string) Result {
	t.Helper()
	return n.runPty(t, nil, args)
}

// RunPtyTap is RunPty for a command that prints a `url: <flow>` line and waits for the owner's passkey tap:
// tap is called once with that url, while op waits.
func (n *Node) RunPtyTap(t testing.TB, tap func(url string) error, args ...string) Result {
	t.Helper()
	return n.runPty(t, tap, args)
}

var flowURL = regexp.MustCompile(`url: (\S+)`)

func (n *Node) runPty(t testing.TB, tap func(url string) error, args []string) Result {
	t.Helper()
	q := []string{quote(opBin)}
	for _, a := range args {
		q = append(q, quote(a))
	}
	c := exec.Command("script", "-qec", strings.Join(q, " "), "/dev/null")
	c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL="+n.credential(t), "OP_SESSION=", "TERM=xterm")
	in, err := c.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	of, err := os.CreateTemp(t.TempDir(), "pty")
	if err != nil {
		t.Fatal(err)
	}
	defer of.Close()
	out := func() string { b, _ := os.ReadFile(of.Name()); return string(b) }
	c.Stdout, c.Stderr = of, of
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(60 * time.Second)
	started := false
	for {
		select {
		case err := <-done:
			r := Result{Stdout: out()}
			if ee, ok := err.(*exec.ExitError); ok {
				r.Exit = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			return r
		case <-tick.C:
			if m := flowURL.FindStringSubmatch(out()); m != nil && tap != nil && !started {
				started = true
				go func() {
					if err := tap(m[1]); err != nil {
						t.Error("tap:", err)
					}
				}()
			}
			in.Write([]byte{0x1d})
		case <-timeout:
			c.Process.Kill()
			t.Fatalf("op %s on a pty did not exit in 60s: %s", strings.Join(args, " "), out())
		}
	}
}

// HostName is a container-host name the run's teardown can find: optest-<run>-<6 hex of t.Name()>-<n>. The
// runtime is the daemon the box shares with the run, and op cannot label what it creates, so the name is the label.
func (f *Fixture) HostName(t testing.TB) string {
	t.Helper()
	return Name(t, "optest-"+f.Run)
}

// Host adds a container host on op1 under a run-prefixed name (extra are more flags of host add) and removes it, with
// its volumes, when the test ends.
func (f *Fixture) Host(t testing.TB, extra ...string) string {
	t.Helper()
	name := f.HostName(t)
	n := f.Node(0)
	t.Cleanup(func() { n.Op(t, "container", "rm", name, "--destroy", "--yes") })
	args := append([]string{"container", "add", "container", name}, extra...)
	if r := n.Op(t, args...); r.Exit != 0 {
		t.Fatalf("container add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	return name
}

// LoopCall sends one request, as an operator-stamped peer, to to's tailnet port over loopnet from `from`, and returns the
// reply frame (type and result) and the read error: a connection closed before a reply gives an empty frame and io.EOF.
func (n *Node) LoopCall(t testing.TB, from *Node, method string) (map[string]any, error) {
	t.Helper()
	return n.LoopCallParams(t, from, method, "{}")
}

// LoopCallParams is LoopCall with the request's params given as a JSON object.
func (n *Node) LoopCallParams(t testing.TB, from *Node, method, params string) (map[string]any, error) {
	t.Helper()
	return n.LoopCallHello(t, from, "{}", method, params)
}

// LoopHello dials n's tailnet port over loopnet from `from`, sends hello (merged over the default hello),
// and returns the hello result.
func (n *Node) LoopHello(t testing.TB, from *Node, hello string) map[string]any {
	t.Helper()
	c, _, res := n.loopDialHello(t, from, hello)
	c.Close()
	return res
}

// LoopCallHello is LoopCallParams with the hello's fields given as a JSON object, merged over the default hello
// (role operator): {"role":"chief"} stamps the call as a chief.
func (n *Node) LoopCallHello(t testing.TB, from *Node, hello, method, params string) (map[string]any, error) {
	t.Helper()
	c, r, _ := n.loopDialHello(t, from, hello)
	defer c.Close()
	fmt.Fprintf(c, `{"id":"2","type":"request","method":"%s","params":%s}`+"\n", method, params)
	line, err := r.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var f map[string]any
	if err := json.Unmarshal(line, &f); err != nil {
		t.Fatalf("reply %q: %v", line, err)
	}
	return f, nil
}

func (n *Node) loopDialHello(t testing.TB, from *Node, hello string) (net.Conn, *bufio.Reader, map[string]any) {
	t.Helper()
	h := map[string]any{"proto": 9, "min_proto": 9, "op_version": "", "commit": "", "role": "operator", "node": from.Name}
	var over map[string]any
	if err := json.Unmarshal([]byte(hello), &over); err != nil {
		t.Fatalf("hello %q: %v", hello, err)
	}
	for k, v := range over {
		h[k] = v
	}
	hb, err := json.Marshal(map[string]any{"id": "1", "type": "request", "method": "hello", "params": h})
	if err != nil {
		t.Fatal(err)
	}
	dir := n.netDir
	if dir == "" {
		dir = filepath.Join(Root(), "net")
	}
	b, err := os.ReadFile(filepath.Join(dir, "op-"+n.Name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var rec struct{ Ports map[string]int }
	if err := json.Unmarshal(b, &rec); err != nil || rec.Ports["7180"] == 0 {
		t.Fatalf("no 7180 in %s: %v", b, err)
	}
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", rec.Ports["7180"]), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(15 * time.Second))
	fmt.Fprintf(c, "opnet1 op-%s\n", from.Name)
	fmt.Fprintf(c, "%s\n", hb)
	r := bufio.NewReader(c)
	line, err := r.ReadBytes('\n')
	if err != nil {
		c.Close()
		t.Fatalf("hello: %v", err)
	}
	var f map[string]any
	if err := json.Unmarshal(line, &f); err != nil {
		c.Close()
		t.Fatalf("hello reply %q: %v", line, err)
	}
	res, ok := f["result"].(map[string]any)
	if !ok {
		c.Close()
		t.Fatalf("hello reply has no result: %s", line)
	}
	return c, r, res
}

// GitRepo makes a folder with git init, and one empty commit when commit is set. It returns the resolved path and
// the HEAD commit ("" without a commit). The folder is removed when the test ends.
func GitRepo(t testing.TB, commit bool) (string, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "wk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") {
			env = append(env, e)
		}
	}
	env = append(env, "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	git := func(args ...string) string {
		c := exec.Command("git", append([]string{"-C", dir}, args...)...)
		c.Env = env
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	if !commit {
		return dir, ""
	}
	git("commit", "-q", "--allow-empty", "-m", "one")
	return dir, git("rev-parse", "HEAD")
}

// DuplicateDevices makes n answer under two devices of the loop registry, op-<name>-1 and op-<name>-2, and drops its own
// op-<name> record: two online peers now answer hello as n.Name. It returns the two device names. The records go when the test ends.
func DuplicateDevices(t testing.TB, n *Node) [2]string {
	t.Helper()
	LoopOnly(t, "the test writes device records into the loop registry")
	reg := filepath.Join(Root(), "net")
	own := filepath.Join(reg, "op-"+n.Name+".json")
	rec, err := os.ReadFile(own)
	if err != nil {
		t.Fatal(err)
	}
	var devs [2]string
	for i := range devs {
		devs[i] = fmt.Sprintf("op-%s-%d", n.Name, i+1)
		path := filepath.Join(reg, devs[i]+".json")
		if err := os.WriteFile(path, bytes.Replace(rec, []byte(`"op-`+n.Name+`"`), []byte(`"`+devs[i]+`"`), 1), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Remove(path) })
	}
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	return devs
}

// record gives a node on the mesh the isolation row the chief would hold for it: the minimum host and driver:docker for
// container, which is what every test node had before the record moved to the chief. A pinned node learns its
// record from the chief and has none without a row. The row goes when the test ends.
func (n *Node) record(t testing.TB, f *Fixture) {
	t.Helper()
	if n.noRecord {
		return
	}
	chief := f.Node(0)
	offer := "container=driver:docker"
	driverScript(t, filepath.Join(chief.Home, ".op"))
	for _, args := range [][]string{{"node", "add", n.Name}, {"node", "set", n.Name, "--isolation", "host", "--offers", offer}} {
		if r := chief.Op(t, args...); r.Exit != 0 {
			t.Fatalf("op %s: exit %d: %s%s", strings.Join(args, " "), r.Exit, r.Stdout, r.Stderr)
		}
	}
	t.Cleanup(func() { chief.Op(t, "node", "rm", n.Name) })
	// The node holds the row after its next pull; the chief sends a nudge, so this wait ends within a moment.
	Eventually(t, 30*time.Second, func() bool {
		r := n.Op(t, "node", "show", "--json")
		return r.Exit == 0 && strings.Contains(r.Stdout, `"isolation":{`)
	})
}

// OnLoopNet records the loop network folder a node joined by hand (op node join --loop dir), for LoopHello and LoopCallHello to dial it.
func (n *Node) OnLoopNet(dir string) { n.netDir = dir }
