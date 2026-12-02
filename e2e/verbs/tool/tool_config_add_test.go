package tool

// verb: tool config add
// owns: internal/cli/tool/config.go, internal/hosts/hosts.go, internal/session/tools.go

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// config is one configuration in tool ls --json.
type config struct {
	Name  string   `json:"name"`
	Model string   `json:"model"`
	Args  []string `json:"args"`
	Env   []string `json:"env"`
}

// withConfigs is a tool record as tool ls --json prints it once it holds configurations.
type withConfigs struct {
	Name    string   `json:"name"`
	Configs []config `json:"configs"`
	Default string   `json:"default"`
}

func record1(t *testing.T, n *fx.Node, name string) (withConfigs, bool) {
	t.Helper()
	r := n.Op(t, "tool", "ls", "local", "--json")
	if r.Exit != 0 {
		t.Fatalf("tool ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Tools []withConfigs `json:"tools"`
	}
	r.JSON(t, &doc)
	for _, x := range doc.Tools {
		if x.Name == name {
			return x, true
		}
	}
	return withConfigs{}, false
}

// addPi records a pi tool under a unique name on the node and removes it when the test ends.
func addPi(t *testing.T, n *fx.Node, prefix string) string {
	t.Helper()
	name := fx.Name(t, prefix)
	if r := n.Op(t, "tool", "add", "local", name, "--adapter", "pi", "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { n.Op(t, "tool", "rm", "local", name) })
	return name
}

func TestToolConfigAddOK(t *testing.T) {
	// Serial: the store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name := addPi(t, op1, "tcfg")
	r := op1.Op(t, "tool", "config", "add", name, "ubuntu", "--model", "qwen3-32b",
		"--arg", "--thinking", "--arg", "high", "--env", "PI_CODING_AGENT_DIR=/home/dev/.pi/lab")
	if r.Exit != 0 {
		t.Fatalf("config add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	got, ok := record1(t, op1, name)
	if !ok || len(got.Configs) != 1 || got.Configs[0].Name != "ubuntu" || got.Default != "ubuntu" {
		t.Fatalf("tool ls does not hold ubuntu as the first and default configuration: %+v", got)
	}
	c := got.Configs[0]
	if c.Model != "qwen3-32b" || len(c.Args) != 2 || c.Args[0] != "--thinking" || c.Args[1] != "high" ||
		len(c.Env) != 1 || c.Env[0] != "PI_CODING_AGENT_DIR=/home/dev/.pi/lab" {
		t.Fatalf("configuration lost a flag: %+v", c)
	}
	// Adding the tool again must not wipe its configurations or its default.
	if r := op1.Op(t, "tool", "add", "local", name, "--adapter", "pi", "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add again: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got, _ := record1(t, op1, name); len(got.Configs) != 1 || got.Default != "ubuntu" {
		t.Fatalf("a second tool add wiped the configurations: %+v", got)
	}
	configSecrets(t, op1, fx.Load(t).Node(1))
	// A second one without --default leaves the default; with --default it moves.
	if r := op1.Op(t, "tool", "config", "add", name, "plain"); r.Exit != 0 {
		t.Fatalf("config add plain: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got, _ := record1(t, op1, name); len(got.Configs) != 2 || got.Default != "ubuntu" {
		t.Fatalf("a second configuration moved the default: %+v", got)
	}
	if r := op1.Op(t, "tool", "config", "add", name, "anthropic", "--model", "claude-sonnet-5-5", "--default"); r.Exit != 0 {
		t.Fatalf("config add --default: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got, _ := record1(t, op1, name); len(got.Configs) != 3 || got.Default != "anthropic" {
		t.Fatalf("--default did not move the default: %+v", got)
	}
	modelSources(t, op1, name)
	configFiles(t, op1)
}

const modelsText = "{\"providers\":{}}\n"

// writeTemp writes content to a new file in a temp folder and returns its path.
func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// lastEnv returns the environment of the stand-in's latest launch recorded in file, once it holds count launches.
func lastEnv(t *testing.T, file string, count int) map[string]string {
	t.Helper()
	var env map[string]string
	fx.Eventually(t, 15*time.Second, func() bool {
		b, _ := os.ReadFile(file)
		lines := bytes.Split(bytes.TrimSpace(b), []byte("\n"))
		if len(lines) < count || json.Unmarshal(lines[len(lines)-1], &env) != nil {
			return false
		}
		return true
	})
	return env
}

func configFiles(t *testing.T, op1 *fx.Node) {
	t.Helper()
	tool := addPi(t, op1, "tfil")
	envFile := filepath.Join(t.TempDir(), "env.jsonl")
	r := op1.Op(t, "tool", "config", "add", tool, "files", "--file", "models.json="+writeTemp(t, "m.json", modelsText),
		"--env", "STANDIN_ENV_FILE="+envFile)
	if r.Exit != 0 {
		t.Fatalf("config add --file: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	show := op1.Op(t, "tool", "show", "local", tool, "--json")
	var doc struct {
		Configs []struct {
			Files []struct{ Name, Content string } `json:"files"`
		} `json:"configs"`
	}
	show.JSON(t, &doc)
	if len(doc.Configs) != 1 || len(doc.Configs[0].Files) != 1 || doc.Configs[0].Files[0].Name != "models.json" || doc.Configs[0].Files[0].Content != modelsText {
		t.Fatalf("tool show --json does not hold the file text: %s", show.Stdout)
	}
	for _, args := range [][]string{{"tool", "show", "local", tool}, {"tool", "ls", "local"}} {
		o := op1.Op(t, args...)
		if !strings.Contains(o.Stdout, "files: models.json") || strings.Contains(o.Stdout, "providers") {
			t.Fatalf("%v: want the file name and not its content: %s%s", args, o.Stdout, o.Stderr)
		}
	}
	sess := fx.Name(t, "cfil")
	if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", sess, "--config", "files", "--", "standin env-digest PI_CODING_AGENT_DIR"); r.Exit != 0 {
		t.Fatalf("start --config files: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "kill", sess) })
	if w := op1.Op(t, "wait", sess, "--timeout", "15s"); w.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", w.Exit, w.Stdout, w.Stderr)
	}
	dir := filepath.Join(op1.Home, ".op", "sessions", sess, "tool-config")
	if got := lastEnv(t, envFile, 1)["PI_CODING_AGENT_DIR"]; got != dir {
		t.Fatalf("PI_CODING_AGENT_DIR %q, want %q", got, dir)
	}
	file := filepath.Join(dir, "models.json")
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("models.json: %v, %v", st, err)
	}
	// 2.5: resume writes the files again from the session's record.
	// Choice: op kill removes the whole session, so the file is deleted after op stop, which keeps it resumable.
	if r := op1.Op(t, "stop", sess); r.Exit != 0 {
		t.Fatalf("stop: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if r := op1.Op(t, "resume", sess); r.Exit != 0 {
		t.Fatalf("resume: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := lastEnv(t, envFile, 2)["PI_CODING_AGENT_DIR"]; got != dir {
		t.Fatalf("after resume PI_CODING_AGENT_DIR %q, want %q", got, dir)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != modelsText {
		t.Fatalf("resume did not write models.json back: %q, %v", b, err)
	}
}

// addSecret stores a dummy value under name in the node's secret store and removes it when the test ends.
func addSecret(t *testing.T, n *fx.Node, name, value string) {
	t.Helper()
	t.Cleanup(func() { n.Op(t, "secret", "rm", name, "--yes") })
	if r := n.OpStdin(t, value+"\n", "secret", "add", name); r.Exit != 0 {
		t.Fatalf("secret add %s: exit %d: %s%s", name, r.Exit, r.Stdout, r.Stderr)
	}
}

func digest(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func configSecrets(t *testing.T, op1, op2 *fx.Node) {
	t.Helper()
	tool := fx.Name(t, "pis")
	if r := op1.Op(t, "tool", "add", "local", tool, "--adapter", "claude", "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", tool) })
	key, ws := fx.Name(t, "optest-key"), fx.Name(t, "optest-ws")
	keyVal, wsVal := fx.Name(t, "optest-fake-key"), fx.Name(t, "optest-fake-ws")
	addSecret(t, op1, key, keyVal)
	addSecret(t, op1, ws, wsVal)
	r := op1.Op(t, "tool", "config", "add", tool, "bound", "--secret", key+"=env:OPTEST_BOUND_KEY", "--secret", ws+"=env:OPTEST_BOUND_WS")
	if r.Exit != 0 {
		t.Fatalf("config add --secret: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	ls := op1.Op(t, "tool", "ls", "local", "--json")
	var doc struct {
		Tools []struct {
			Name    string `json:"name"`
			Configs []struct {
				Secrets []struct {
					Secret string `json:"secret"`
					Env    string `json:"env"`
				} `json:"secrets"`
			} `json:"configs"`
		} `json:"tools"`
	}
	ls.JSON(t, &doc)
	bound := false
	for _, x := range doc.Tools {
		if x.Name == tool && len(x.Configs) == 1 && len(x.Configs[0].Secrets) == 2 &&
			x.Configs[0].Secrets[0].Secret == key && x.Configs[0].Secrets[0].Env == "OPTEST_BOUND_KEY" {
			bound = true
		}
	}
	if !bound {
		t.Fatalf("tool ls does not show the bindings: %s", ls.Stdout)
	}
	sess := fx.Name(t, "csec")
	start := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", sess, "--config", "bound", "--",
		"standin env-digest OPTEST_BOUND_KEY")
	if start.Exit != 0 {
		t.Fatalf("start --config bound: exit %d: %s%s", start.Exit, start.Stdout, start.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "kill", sess) })
	if w := op1.Op(t, "wait", sess, "--timeout", "15s"); w.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", w.Exit, w.Stdout, w.Stderr)
	}
	if p := op1.Op(t, "peek", sess, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, "env:OPTEST_BOUND_KEY:"+digest(keyVal)) {
		t.Fatalf("the bound value is not in the session's environment (digest compare): exit %d: %s", p.Exit, p.Stdout)
	}
	// 2.3: no value in the listing, the launch line, the show, or the start's own output.
	all := ls.Stdout + start.Stdout + start.Stderr
	for _, args := range [][]string{{"tool", "ls", "local"}, {"tool", "show", "local", tool}, {"ps", "local", "--launch", "--json"}} {
		o := op1.Op(t, args...)
		all += o.Stdout + o.Stderr
	}
	if strings.Contains(all, keyVal) || strings.Contains(all, wsVal) {
		t.Fatal("a bound secret value appeared in op output")
	}
	// 2.5: the values did not join the node's held set, so a tailnet start of claude from the peer gets none.
	other := fx.Name(t, "chold")
	if r := op2.Op(t, "start", op1.Name, "claude", "--dir", t.TempDir(), "--name", other, "--", "standin env-digest OPTEST_BOUND_KEY"); r.Exit != 0 {
		t.Fatalf("tailnet start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "kill", other) })
	if w := op2.Op(t, "wait", op1.Name+"/"+other, "--timeout", "15s"); w.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", w.Exit, w.Stdout, w.Stderr)
	}
	if p := op1.Op(t, "peek", other, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, "env:OPTEST_BOUND_KEY:unset") {
		t.Fatalf("a configuration value joined the held set: exit %d: %s", p.Exit, p.Stdout)
	}
}

func modelSources(t *testing.T, op1 *fx.Node, tool string) {
	t.Helper()
	key, val := fx.Name(t, "optest-mkey"), fx.Name(t, "optest-fake-mkey")
	addSecret(t, op1, key, val)
	for _, c := range []struct {
		name, from, kind, url string
	}{
		{"oai", "openai=http://127.0.0.1:9/v1", "openai", "http://127.0.0.1:9/v1"},
		{"ant", "anthropic", "anthropic", ""},
		{"antu", "anthropic=http://127.0.0.1:9/v1", "anthropic", "http://127.0.0.1:9/v1"},
	} {
		args := []string{"tool", "config", "add", tool, c.name, "--models-from", c.from}
		if c.kind == "anthropic" {
			args = append(args, "--secret", key+"=env:ANTHROPIC_API_KEY")
		}
		if r := op1.Op(t, args...); r.Exit != 0 {
			t.Fatalf("config add --models-from %s: exit %d: %s%s", c.from, r.Exit, r.Stdout, r.Stderr)
		}
	}
	ls := op1.Op(t, "tool", "ls", "local", "--json")
	var doc struct {
		Tools []struct {
			Name    string `json:"name"`
			Configs []struct {
				Name   string `json:"name"`
				Models *struct {
					Kind string `json:"kind"`
					URL  string `json:"url"`
				} `json:"models"`
			} `json:"configs"`
		} `json:"tools"`
	}
	ls.JSON(t, &doc)
	got := map[string]string{}
	for _, x := range doc.Tools {
		if x.Name != tool {
			continue
		}
		for _, c := range x.Configs {
			if c.Models != nil {
				got[c.Name] = c.Models.Kind + " " + c.Models.URL
			}
		}
	}
	want := map[string]string{"oai": "openai http://127.0.0.1:9/v1", "ant": "anthropic ", "antu": "anthropic http://127.0.0.1:9/v1"}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("models of %s: %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
	if strings.Contains(ls.Stdout, val) {
		t.Fatal("the key value appeared in tool ls")
	}
}
