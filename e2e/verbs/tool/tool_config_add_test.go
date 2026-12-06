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
	var doc struct {
		Tools []withConfigs `json:"tools"`
	}
	n.MustOpJSON(t, &doc, "tool", "ls", "local", "--json")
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
	n.AddTool(t, "local", name, "--adapter", "pi", "--path", fx.Load(t).Standin)
	return name
}

func TestToolConfigAddOK(t *testing.T) {
	// Serial: modifies tools on the shared fixture node.
	op1 := fx.Load(t).Node(0)
	name := addPi(t, op1, "tcfg")
	op1.MustOp(t, "tool", "config", "add", name, "ubuntu", "--model", "qwen3-32b",
		"--arg", "--thinking", "--arg", "high", "--env", "PI_CODING_AGENT_DIR=/home/dev/.pi/lab")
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
	op1.MustOp(t, "tool", "add", "local", name, "--adapter", "pi", "--path", fx.Load(t).Standin)
	if got, _ := record1(t, op1, name); len(got.Configs) != 1 || got.Default != "ubuntu" {
		t.Fatalf("a second tool add wiped the configurations: %+v", got)
	}
	net := fx.LoopNet(t.TempDir())
	configSecrets(t, fx.Load(t).StartNode(t, "op4", net), fx.Load(t).StartNode(t, "op5", net))
	// A second one without --default leaves the default; with --default it moves.
	op1.MustOp(t, "tool", "config", "add", name, "plain")
	if got, _ := record1(t, op1, name); len(got.Configs) != 2 || got.Default != "ubuntu" {
		t.Fatalf("a second configuration moved the default: %+v", got)
	}
	op1.MustOp(t, "tool", "config", "add", name, "anthropic", "--model", "claude-sonnet-5-5", "--default")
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
	op1.MustOp(t, "tool", "config", "add", tool, "files", "--file", "models.json="+writeTemp(t, "m.json", modelsText),
		"--env", "STANDIN_ENV_FILE="+envFile)
	var doc struct {
		Configs []struct {
			Files []struct{ Name, Content string } `json:"files"`
		} `json:"configs"`
	}
	show := op1.MustOpJSON(t, &doc, "tool", "show", "local", tool, "--json")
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
	op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", sess, "--config", "files", "--", "standin env-digest PI_CODING_AGENT_DIR")
	t.Cleanup(func() { op1.Op(t, "kill", sess) })
	op1.MustOp(t, "wait", sess, "--timeout", "15s")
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
	op1.MustOp(t, "stop", sess)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	op1.MustOp(t, "resume", sess)
	if got := lastEnv(t, envFile, 2)["PI_CODING_AGENT_DIR"]; got != dir {
		t.Fatalf("after resume PI_CODING_AGENT_DIR %q, want %q", got, dir)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != modelsText {
		t.Fatalf("resume did not write models.json back: %q, %v", b, err)
	}
}

func digest(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func configSecrets(t *testing.T, op1, op2 *fx.Node) {
	t.Helper()
	tool := fx.Name(t, "pis")
	op1.AddTool(t, "local", tool, "--adapter", "claude", "--path", fx.Load(t).Standin)
	key, ws := fx.Name(t, "optest-key"), fx.Name(t, "optest-ws")
	keyVal, wsVal := fx.Name(t, "optest-fake-key"), fx.Name(t, "optest-fake-ws")
	op1.AddSecret(t, key, keyVal)
	op1.AddSecret(t, ws, wsVal)
	op1.MustOp(t, "tool", "config", "add", tool, "bound", "--secret", key+"=env:OPTEST_BOUND_KEY", "--secret", ws+"=env:OPTEST_BOUND_WS")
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
	ls := op1.MustOpJSON(t, &doc, "tool", "ls", "local", "--json")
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
	start := op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", sess, "--config", "bound", "--",
		"standin env-digest OPTEST_BOUND_KEY")
	t.Cleanup(func() { op1.Op(t, "kill", sess) })
	op1.MustOp(t, "wait", sess, "--timeout", "15s")
	if p := op1.MustOp(t, "peek", sess, "-n", "20"); !strings.Contains(p.Stdout, "env:OPTEST_BOUND_KEY:"+digest(keyVal)) {
		t.Fatalf("the bound value is not in the session's environment (digest compare): %s", p.Stdout)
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
	op2.MustOp(t, "start", op1.Name, "claude", "--dir", t.TempDir(), "--name", other, "--", "standin env-digest OPTEST_BOUND_KEY")
	t.Cleanup(func() { op1.Op(t, "kill", other) })
	op2.MustOp(t, "wait", op1.Name+"/"+other, "--timeout", "15s")
	if p := op1.MustOp(t, "peek", other, "-n", "20"); !strings.Contains(p.Stdout, "env:OPTEST_BOUND_KEY:unset") {
		t.Fatalf("a configuration value joined the held set: %s", p.Stdout)
	}
}

func modelSources(t *testing.T, op1 *fx.Node, tool string) {
	t.Helper()
	key, val := fx.Name(t, "optest-mkey"), fx.Name(t, "optest-fake-mkey")
	op1.AddSecret(t, key, val)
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
		op1.MustOp(t, args...)
	}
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
	ls := op1.MustOpJSON(t, &doc, "tool", "ls", "local", "--json")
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
