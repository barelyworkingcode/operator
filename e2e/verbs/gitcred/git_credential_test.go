// Package gitcred holds the verb test of internal/cli/gitcred (git-credential).
package gitcred

// verb: git-credential
// owns: internal/cli/gitcred/, internal/gitcred/

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func run(t *testing.T, n *fx.Node, stdin string, env []string, args ...string) fx.Result {
	t.Helper()
	c := exec.Command(fx.Bin("op"), args...)
	c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL=", "OP_SESSION=")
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

const req = "protocol=https\nhost=github.com\n\n"

func TestGitCredentialOK(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	tok := "optest-fake-" + fx.Name(t, "g")
	r := run(t, op1, req, []string{"GH_TOKEN=" + tok}, "git-credential", "get")
	if r.Exit != 0 {
		t.Fatalf("exit %d: %s", r.Exit, r.Stderr)
	}
	if !strings.Contains(r.Stdout, "password="+tok+"\n") {
		t.Fatal("stdout has no password line with the token")
	}
	if strings.Contains(r.Stderr, tok) {
		t.Fatal("the token appeared on stderr")
	}
}
