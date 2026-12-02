package fx

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// lifecycle limits how many node starts and restarts run at once in the box; a restart under a crowd of them was seen to hang.
var lifecycle = make(chan struct{}, 2)

// LifecycleWait is how long a start or restart may take before the test fails with the tail of the node's log.
const LifecycleWait = 20 * time.Second

// Lifecycle runs a node-wide op command (node up, node restart) as the operator, at most two at once in the box, and fails the test
// naming the command and the tail of the node's err.log when it has not finished in LifecycleWait.
func (n *Node) Lifecycle(t testing.TB, args ...string) Result {
	t.Helper()
	lifecycle <- struct{}{}
	defer func() { <-lifecycle }()
	ctx, cancel := context.WithTimeout(context.Background(), LifecycleWait)
	defer cancel()
	c := exec.CommandContext(ctx, opBin, args...)
	c.Env = append(os.Environ(), "HOME="+n.Home, "OP_CREDENTIAL="+n.credential(t), "OP_SESSION=", "OP_USAGE_POLL=off")
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	err := c.Run()
	if ctx.Err() != nil {
		tail := ""
		if b, e := os.ReadFile(filepath.Join(n.Home, ".op", "node", "err.log")); e == nil {
			if len(b) > 2000 {
				b = b[len(b)-2000:]
			}
			tail = string(b)
		}
		t.Fatalf("op %s on %s took over %s; node err.log tail:\n%s", strings.Join(args, " "), n.Home, LifecycleWait, tail)
	}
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
