// Package secret holds the verb tests of internal/cli/secret (add, ls, rm).
package secret

// verb: secret add
// owns: internal/cli/secret/secret.go, internal/cli/vault/secret.go, internal/secret/

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

type entry struct {
	Name       string  `json:"name"`
	Path       string  `json:"path"`
	ReplacedAt *string `json:"replaced_at"`
	Bindings   []struct {
		Host string `json:"host"`
	} `json:"bindings"`
}

// fake is a secret value that is unique per call and never printed by a passing test.
func fake(t *testing.T) string { return "optest-fake-" + fx.Name(t, "v") }

// opIn runs op on the node as the operator with stdin and env.
func opIn(t *testing.T, n *fx.Node, stdin string, env []string, args ...string) fx.Result {
	t.Helper()
	cred, err := os.ReadFile(n.Credential)
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(fx.Bin("op"), args...)
	c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL="+strings.TrimSpace(string(cred)), "OP_SESSION=")
	c.Env = append(c.Env, env...)
	c.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	r := fx.Result{}
	if err := c.Run(); err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		r.Exit = ee.ExitCode()
	}
	r.Stdout, r.Stderr = out.String(), errb.String()
	return r
}

func list(t *testing.T, n *fx.Node) (map[string]entry, string) {
	t.Helper()
	r := n.Op(t, "secret", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("secret ls: exit %d: %s", r.Exit, r.Stderr)
	}
	var doc struct {
		Secrets []entry `json:"secrets"`
	}
	r.JSON(t, &doc)
	m := map[string]entry{}
	for _, e := range doc.Secrets {
		m[e.Name] = e
	}
	return m, r.Stdout + r.Stderr
}

func noValue(t *testing.T, value string, rs ...fx.Result) {
	t.Helper()
	for _, r := range rs {
		if strings.Contains(r.Stdout+r.Stderr, value) {
			t.Fatal("a secret value appeared in op output")
		}
	}
}

func TestSecretAddOK(t *testing.T) {
	// Serial: the store is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	name, v := fx.Name(t, "sadd"), fake(t)
	r := opIn(t, op1, v+"\n", nil, "secret", "add", name)
	if r.Exit != 0 {
		t.Fatalf("secret add: exit %d: %s", r.Exit, r.Stderr)
	}
	m, out := list(t, op1)
	if _, ok := m[name]; !ok {
		t.Fatalf("secret %s is not in secret ls", name)
	}
	noValue(t, v, r, fx.Result{Stdout: out})
	tok := fake(t)
	src := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(src, []byte(`{"tokens":{"access_token":"`+tok+`","account_id":"acct-fake"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	pname := fx.Name(t, "saddp")
	if r := opIn(t, op1, "", nil, "secret", "add", pname, "--path", src); r.Exit != 0 {
		t.Fatalf("secret add --path: exit %d: %s", r.Exit, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "secret", "rm", pname, "--yes") })
	m, out = list(t, op1)
	if m[pname].Path != src {
		t.Fatalf("secret ls --json path of %s = %q, want %q", pname, m[pname].Path, src)
	}
	noValue(t, tok, fx.Result{Stdout: out})
	if b, err := os.ReadFile(filepath.Join(op1.Home, ".op", "secrets.json")); err != nil || strings.Contains(string(b), tok) {
		t.Fatalf("secrets.json holds the file's token, or is unreadable: %v", err)
	}
}
