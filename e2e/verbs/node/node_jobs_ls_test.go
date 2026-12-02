package node

// verb: node jobs ls
// owns: internal/cli/node/node_jobs.go, internal/schedule/

import (
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type jobStatus struct {
	Name       string `json:"name"`
	Every      string `json:"every"`
	LastResult string `json:"last_result"`
	NextRun    string `json:"next_run"`
}

// TestNodeJobsLsOK: a fresh node lists its sweep, trash, sync, outbox, usage, reap, replies, watch and watchdog jobs, each with its interval and a next run.
func TestNodeJobsLsOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op1", fx.NoJoin())
	r := n.Op(t, "node", "jobs", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("node jobs ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d struct {
		Jobs []jobStatus `json:"jobs"`
	}
	r.JSON(t, &d)
	for name, every := range map[string]string{"sweep": "24h0m0s", "trash": "24h0m0s", "sync": "10m0s", "outbox": "30s", "usage": "5m0s", "reap": "2m0s", "replies": "2m0s", "watch": "1s", "watchdog": "10s"} {
		found := false
		for _, j := range d.Jobs {
			if j.Name != name {
				continue
			}
			found = true
			if j.Every != every {
				t.Fatalf("%s job has every %q, want %s", name, j.Every, every)
			}
			if _, err := time.Parse(time.RFC3339, j.NextRun); err != nil {
				t.Fatalf("%s next_run %q: %v", name, j.NextRun, err)
			}
		}
		if !found {
			t.Fatalf("jobs %+v, want one named %s", d.Jobs, name)
		}
	}
}
