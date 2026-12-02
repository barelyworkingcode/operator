package node

// verb: node sweep
// owns: internal/cli/node/node_sweep.go, internal/cli/node/node_jobs.go

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

// evidence: the owner could not dry-run a peer's sweep or inspect its job.
func TestNodeSweepHostOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	op1, op2 := f.Node(0), f.Node(1)
	id, err := os.ReadFile(filepath.Join(op2.Home, ".op", "authz", "node.id"))
	if err != nil {
		t.Fatal(err)
	}
	vol := fx.Name(t, "optest-"+f.Run+"-swhost") + "-vol"
	nodeID := strings.TrimSpace(string(id))
	sweepDocker(t, "", "volume", "create", "--label", sweepOpLabel+"=1", "--label", sweepNodeLabel+"="+nodeID, vol)
	t.Cleanup(func() {
		sweepDocker(t, "", "volume", "rm", "-f", vol)
	})

	r := op1.Op(t, "node", "sweep", "--host", op2.Name, "--dry-run", "--older-than", "0s", "--json")
	if r.Exit != 0 {
		t.Fatalf("node sweep --host %s: exit %d: %s%s", op2.Name, r.Exit, r.Stdout, r.Stderr)
	}
	var sweep sweepDoc
	r.JSON(t, &sweep)
	if !sweep.DryRun {
		t.Fatalf("node sweep --host %s: dry_run is false", op2.Name)
	}
	if !slices.ContainsFunc(sweep.Volumes, func(item sweepItem) bool { return item.Name == vol }) {
		t.Fatalf("node sweep --host %s: volumes %v do not include %s", op2.Name, sweep.Volumes, vol)
	}
	if !dockerHas("volume", vol) {
		t.Fatalf("node sweep --host %s: dry run removed volume %s", op2.Name, vol)
	}

	peerJobsRequests := func() int {
		log, err := os.ReadFile(filepath.Join(op2.Home, ".op", "log", "op.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(log), `"op":"rpc.node.jobs"`)
	}
	before := peerJobsRequests()
	r = op1.Op(t, "node", "jobs", "ls", "--host", op2.Name, "--json")
	if r.Exit != 0 {
		t.Fatalf("node jobs ls --host %s: exit %d: %s%s", op2.Name, r.Exit, r.Stdout, r.Stderr)
	}
	var jobs struct {
		Jobs []jobStatus `json:"jobs"`
	}
	r.JSON(t, &jobs)
	if !slices.ContainsFunc(jobs.Jobs, func(job jobStatus) bool { return job.Name == "sweep" }) {
		t.Fatalf("node jobs ls --host %s: jobs %v do not include sweep", op2.Name, jobs.Jobs)
	}
	fx.Eventually(t, 2*time.Second, func() bool { return peerJobsRequests() > before })
}
