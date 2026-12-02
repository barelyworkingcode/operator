package wire

// verb: container set
// set: wire
// owns: internal/fleet/bundle.go

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// TestContainerSetSecretOK: over real tailnet device names, a node takes the secrets bound to its own row on the chief by its pull.
// evidence: a container host's bound secrets were pushed over the exec pipe; only the pull carries them now.
func TestContainerSetSecretOK(t *testing.T) {
	// Not parallel: hosts.json and the secret store are one file per node.
	onTailnet(t)
	f := fx.Load(t)
	opc := f.Node(0) // the fixture chief; the choice rule refuses a second one
	opn := f.StartNode(t, "opn", fx.NoTool())

	secret, value, envName := fx.Name(t, "row"), fx.Name(t, "optest-fake-row"), "OPT_ROW"
	if r := opc.OpStdin(t, value+"\n", "secret", "add", secret); r.Exit != 0 {
		t.Fatalf("secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { opc.Op(t, "secret", "rm", secret, "--yes") })
	if r := opc.Op(t, "container", "set", opn.Name, "--secret", secret+"=env:"+envName); r.Exit != 0 {
		t.Fatalf("container set --secret: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	fx.Eventually(t, 60*time.Second, func() bool {
		r := opn.Op(t, "secret", "ls", "--json")
		return r.Exit == 0 && strings.Contains(r.Stdout, `"`+secret+`"`)
	})

	sess := fx.Name(t, "rowsess")
	t.Cleanup(func() { opn.Op(t, "kill", sess) })
	if r := opn.Op(t, "start", "local", "claude", "--dir", t.TempDir(), "--name", sess, "--", "standin env-digest "+envName); r.Exit != 0 {
		t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := opn.Op(t, "wait", sess, "--timeout", "30s"); r.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	sum := sha256.Sum256([]byte(value))
	if p := opn.Op(t, "peek", sess, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, "env:"+envName+":"+hex.EncodeToString(sum[:])) {
		t.Fatalf("the session on the node does not hold %s (digest compare): peek exit %d", envName, p.Exit)
	}
}
