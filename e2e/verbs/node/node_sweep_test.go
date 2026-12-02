package node

// verb: node sweep
// owns: internal/cli/node/node_sweep.go, internal/sweep/, internal/container/engine/inventory.go

import (
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

const (
	sweepNodeLabel = "com.barelyworkingcode.op.node-id"
	sweepTmplLabel = "com.barelyworkingcode.op.template"
	sweepBuilt     = "com.barelyworkingcode.op.built"
	sweepOpLabel   = "com.barelyworkingcode.op"
)

type sweepItem struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

type sweepDoc struct {
	DryRun     bool        `json:"dry_run"`
	Containers []sweepItem `json:"containers"`
	Volumes    []sweepItem `json:"volumes"`
	Images     []sweepItem `json:"images"`
	Kept       []sweepItem `json:"kept"`
}

func (d sweepDoc) removed(name string) bool {
	for _, l := range [][]sweepItem{d.Containers, d.Volumes, d.Images} {
		for _, i := range l {
			if i.Name == name {
				return true
			}
		}
	}
	return false
}

func (d sweepDoc) kept(name string, reason ...string) bool {
	for _, i := range d.Kept {
		if i.Name == name && (len(reason) == 0 || i.Reason == reason[0]) {
			return true
		}
	}
	return false
}

func sweepDocker(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	c := exec.Command("docker", args...)
	if stdin != "" {
		c.Stdin = strings.NewReader(stdin)
	}
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("docker %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func dockerHas(kind, name string) bool {
	return exec.Command("docker", kind, "inspect", name).Run() == nil
}

//go:embed testdata/TestNodeSweepOK.golden
var testNodeSweepOKGolden string

// TestNodeSweepOK: a node's first automatic sweep is dry and writes sweep.json; op node sweep then removes this node's
// exited container, unused volume and oldest surplus image, and keeps what is not this node's.
func TestNodeSweepOK(t *testing.T) {
	f := fx.Load(t)
	n := f.StartNode(t, "op4", fx.NoJoin())
	state := filepath.Join(n.Home, ".op")

	var first struct {
		DryRun  bool `json:"dry_run"`
		Removed int  `json:"removed"`
	}
	fx.Eventually(t, 15*time.Second, func() bool {
		b, err := os.ReadFile(filepath.Join(state, "sweep.json"))
		return err == nil && json.Unmarshal(b, &first) == nil
	})
	if !first.DryRun || first.Removed != 0 {
		t.Fatalf("first automatic sweep: %+v, want dry_run true and removed 0", first)
	}
	id, err := os.ReadFile(filepath.Join(state, "authz", "node.id"))
	if err != nil {
		t.Fatal(err)
	}
	nodeID := strings.TrimSpace(string(id))

	pre := fx.Name(t, "optest-"+f.Run+"-sw")
	own, plain, other := pre+"-own", pre+"-plain", pre+"-other"
	vol, legacyOld, legacyInUse := pre+"-vol", "op-history-"+pre+"-old", "op-cache-"+pre+"-inuse"
	imgs := []string{pre + ":1", pre + ":2", pre + ":3"}
	t.Cleanup(func() {
		for _, c := range []string{own, plain, other} {
			exec.Command("docker", "rm", "-f", c).Run()
		}
		for _, v := range []string{vol, legacyOld, legacyInUse} {
			exec.Command("docker", "volume", "rm", "-f", v).Run()
		}
		for _, i := range imgs {
			exec.Command("docker", "rmi", "-f", i).Run()
		}
	})
	exited := func(name string, labels ...string) {
		t.Helper()
		args := []string{"run", "--name", name}
		for _, l := range labels {
			args = append(args, "--label", l)
		}
		sweepDocker(t, "", append(args, "debian:trixie-slim", "true")...)
	}
	sweepDocker(t, "", "volume", "create", "--label", sweepOpLabel+"=1", legacyInUse)
	exited(own, sweepNodeLabel+"="+nodeID, "com.barelyworkingcode.op.project="+pre)
	sweepDocker(t, "", "run", "--name", plain, "--mount", "type=volume,src="+legacyInUse+",dst=/cache", "debian:trixie-slim", "true")
	exited(other, sweepNodeLabel+"=ffffffffffffffff", "com.barelyworkingcode.op.project="+pre)
	sweepDocker(t, "", "volume", "create", "--label", sweepOpLabel+"=1", "--label", sweepNodeLabel+"="+nodeID, vol)
	sweepDocker(t, "", "volume", "create", "--label", sweepOpLabel+"=1", legacyOld)
	ids := make([]string, len(imgs))
	for i, ref := range imgs {
		ids[i] = sweepDocker(t, "FROM scratch\n", "build", "-q", "-t", ref, "-f", "-", "--label", "com.barelyworkingcode.op.built-by="+nodeID,
			"--label", sweepTmplLabel+"="+pre, "--label", sweepBuilt+"=2026-01-0"+strconv.Itoa(i+1)+"T00:00:00Z", t.TempDir())
	}

	ls := n.Op(t, "node", "ls", "--json")
	var lsDoc struct {
		Hosts []struct {
			Name      string
			DiskBytes int64 `json:"disk_bytes"`
		}
	}
	ls.JSON(t, &lsDoc)
	if ls.Exit != 0 || len(lsDoc.Hosts) == 0 || lsDoc.Hosts[0].Name != "local" || lsDoc.Hosts[0].DiskBytes != 5000000 {
		t.Fatalf("node ls local disk_bytes: exit %d, %s, want 5000000 (own container, volume, three images)", ls.Exit, ls.Stdout)
	}
	txt := n.Op(t, "node", "ls")
	if i := strings.Index(txt.Stdout, "local"); i < 0 || !strings.Contains(strings.SplitN(txt.Stdout[i:], "\n", 2)[0], "disk ") {
		t.Fatalf("node ls local line has no disk figure:\n%s", txt.Stdout)
	}

	sweep := func(args ...string) sweepDoc {
		t.Helper()
		r := n.Op(t, append([]string{"node", "sweep", "--json"}, args...)...)
		if r.Exit != 0 {
			t.Fatalf("node sweep %v: exit %d: %s%s", args, r.Exit, r.Stdout, r.Stderr)
		}
		var d sweepDoc
		r.JSON(t, &d)
		return d
	}
	if d := sweep("--dry-run"); !d.kept(legacyOld, "young") || !dockerHas("volume", legacyOld) {
		t.Fatalf("default-age sweep kept %+v, want %s as young", d.Kept, legacyOld)
	}
	if r := n.Op(t, "node", "sweep", "--dry-run", "--older-than", "0s"); r.Exit != 0 || !strings.Contains(r.Stdout, "would remove volume "+legacyOld) {
		t.Fatalf("dry-run text: exit %d, stdout:\n%s", r.Exit, r.Stdout)
	}
	d := sweep("--dry-run", "--older-than", "0s")
	if !d.DryRun || !d.removed(own) || !d.removed(vol) || !d.removed(legacyOld) || len(d.Images) == 0 {
		t.Fatalf("dry run lists %+v, want the own container, the volumes and an image", d)
	}
	if !dockerHas("container", own) || !dockerHas("volume", vol) || !dockerHas("volume", legacyOld) || !dockerHas("image", imgs[0]) {
		t.Fatal("a dry run removed something")
	}

	d = sweep("--older-than", "0s")
	if d.DryRun || !d.removed(own) || !d.removed(vol) || !d.removed(legacyOld) {
		t.Fatalf("sweep lists %+v, want the own container and the volumes removed", d)
	}
	if dockerHas("container", own) || dockerHas("volume", vol) || dockerHas("volume", legacyOld) || dockerHas("image", imgs[0]) {
		t.Fatal("the own container, a sweepable volume or the oldest image is still there after the sweep")
	}
	if !dockerHas("image", imgs[1]) || !dockerHas("image", imgs[2]) {
		t.Fatal("the two newest images were removed")
	}
	if !dockerHas("container", plain) || !dockerHas("container", other) || !dockerHas("volume", legacyInUse) {
		t.Fatal("the sweep removed a container or in-use volume that must be kept")
	}
	if !d.kept(plain) || !d.kept(other) || !d.kept(legacyInUse, "in_use") {
		t.Fatalf("kept %+v, want the unlabelled container, other node's container and in-use volume", d.Kept)
	}
	fx.Golden(t, testNodeSweepOKGolden, fx.EngineCalls(t, pre, ids[0]), map[string]string{pre: "<pre>"})
}
