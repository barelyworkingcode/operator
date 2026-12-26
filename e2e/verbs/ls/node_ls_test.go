// Package ls holds the verb tests of internal/cli/ls.
package ls

// verb: node ls
// owns: internal/cli/ls/, internal/mesh/peers.go, internal/mesh/stamp.go

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestNodeLsOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	n := f.Node(0)
	type host struct {
		Name              string
		Kind              string
		NodeKind          string `json:"node_kind"`
		State             string
		OpVersion         string `json:"op_version"`
		DiskFreeBytes     *int64 `json:"disk_free_bytes"`
		DiskTotalBytes    *int64 `json:"disk_total_bytes"`
		NotFollowingChief string `json:"not_following_chief"`
		Mesh              struct{ State string }
		Facts             *struct {
			Engine         string `json:"engine"`
			OpVersion      string `json:"op_version"`
			DiskFreeBytes  *int64 `json:"disk_free_bytes"`
			DiskTotalBytes *int64 `json:"disk_total_bytes"`
		} `json:"facts"`
	}
	var d struct{ Hosts []host }
	r := n.MustOpJSON(t, &d, "node", "ls", "--json")
	hosts := map[string]host{}
	for _, h := range d.Hosts {
		if h.Name == "local" || h.Mesh.State == "online" || h.State == "online" {
			hosts[h.Name] = h
		}
	}
	txt := n.MustOp(t, "node", "ls")
	for _, name := range []string{"local", f.Node(1).Name, f.Node(2).Name} {
		h := hosts[name]
		if h.OpVersion == "" {
			t.Fatalf("%s not listed online with op_version: %s", name, r.Stdout)
		}
		if name == "local" && (h.DiskFreeBytes == nil || *h.DiskFreeBytes <= 0 || h.DiskTotalBytes == nil || *h.DiskTotalBytes < *h.DiskFreeBytes) {
			t.Fatalf("local expected positive disk_free_bytes <= disk_total_bytes: %+v (%s)", h, r.Stdout)
		}
		if name != "local" && (h.Kind != "node" || h.NodeKind != "host" ||
			h.Facts == nil || h.Facts.Engine != "" || h.Facts.OpVersion == "" ||
			h.Facts.DiskFreeBytes == nil || *h.Facts.DiskFreeBytes <= 0 || h.Facts.DiskTotalBytes == nil || *h.Facts.DiskTotalBytes < *h.Facts.DiskFreeBytes ||
			h.NotFollowingChief != "") {
			t.Fatalf("%s expected a host-mode node with facts and no not_following_chief flag: %+v (%s)", name, h, r.Stdout)
		}
		found := false
		lines := strings.Split(txt.Stdout, "\n")
		for i, line := range lines {
			if fields := strings.Fields(line); len(fields) > 0 && fields[0] == name && strings.Contains(line, h.OpVersion) {
				found = true
				if name == "local" {
					if k := strings.LastIndex(line, "free "); k < 0 || !strings.Contains(line[k+5:], "/") {
						t.Fatalf("local row missing 'free <free>/<total>': %q", line)
					}
				} else {
					if strings.Contains(lines[i+1], "; engine:") {
						t.Fatalf("facts line for host-mode %s contains engine note: %q", name, lines[i+1])
					}
					if k := strings.LastIndex(lines[i+1], "; free: "); k < 0 || !strings.Contains(lines[i+1][k+8:], "/") || strings.Contains(lines[i+1][k+2:], ";") {
						t.Fatalf("facts line for %s does not end with '; free: <free>/<total>': %q", name, lines[i+1])
					}
				}
			}
		}
		if !found {
			t.Fatalf("text row for %s missing version %q:\n%s", name, h.OpVersion, txt.Stdout)
		}
	}
	// evidence: the owner's page listed "chief lead-<topic> tried op config.facts" after each PM ran op node ls.
	var topic struct{ ID, Lead string }
	n.MustOpJSON(t, &topic, "topic", "new", fx.Name(t, "lsl"), "--json")
	t.Cleanup(func() { n.Op(t, "topic", "done", topic.ID) })
	if r := n.AsClaim(t, topic.Lead, "node", "ls", "--json"); r.Exit != 0 {
		t.Fatalf("lead node ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var refused struct {
		Refusals []struct{ Caller, Method string }
	}
	rr := n.MustOpJSON(t, &refused, "node", "refusals", "--json")
	for _, e := range refused.Refusals {
		if strings.Contains(e.Caller, topic.Lead) {
			t.Fatalf("lead node ls left a refusal: %s", rr.Stdout)
		}
	}
	for _, tc := range []struct {
		mode, engine, kind, container string
		wantWarn                      bool
	}{
		{"host", "", "host", "", false},
		{"container", "", "ctr-host", "", true},
		{"vm", "", "vm-host", "", true},
		{"host", "", "ctr-node", "1", false},
	} {
		home := t.TempDir()
		_ = os.MkdirAll(filepath.Join(home, ".op"), 0o700)
		offers := `"container":"driver:docker","vm":"driver:cloudhv"`
		switch {
		case tc.mode == "vm":
			offers = `"vm":"driver:cloudhv"`
		case tc.mode == "container":
			offers = `"container":"driver:docker"`
		}
		rows := `{"name":"local","kind":"local","isolation":{"minimum":"` + tc.mode + `","offers":{` + offers + `},"nested":true}}`
		engineName := "driver:docker"
		if tc.mode == "vm" {
			engineName = "driver:cloudhv"
		}
		withHosts := tc.container == "1"
		if withHosts {
			rows += `,
				{"name":"project-box","kind":"container","container":{"template":"worker","image":"op-worker","lifetime":"persistent","runtime":"driver:docker","project":"acme"}},
				{"name":"vm-box","kind":"container","container":{"template":"worker","image":"op-worker","lifetime":"persistent","runtime":"driver:cloudhv","project":"acme"}},
				{"name":"plain-box","kind":"container","container":{"template":"worker","image":"op-worker","lifetime":"persistent","runtime":"driver:docker"}}`
		}
		if err := os.WriteFile(filepath.Join(home, ".op", "hosts.json"), []byte(`{"hosts":[`+rows+`]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		env := []string{"HOME=" + home, "PATH=", "OP_CONTAINER=" + tc.container}
		lr := n.OpEnv(t, env, "node", "ls")
		if lr.Exit != 0 || tc.container == "" && strings.Contains(lr.Stdout, "runtime "+engineName+" unavailable:") != tc.wantWarn {
			t.Fatalf("%+v text exit=%d:\n%s%s", tc, lr.Exit, lr.Stdout, lr.Stderr)
		}
		kinds := map[string]string{}
		for line := range strings.SplitSeq(lr.Stdout, "\n") {
			if fields := strings.Fields(line); len(fields) >= 3 {
				kinds[fields[0]] = strings.Join(fields[1:3], " ")
			}
		}
		if kinds["local"] != tc.kind+" up" {
			t.Fatalf("expected local %s up:\n%s", tc.kind, lr.Stdout)
		}
		if withHosts && (kinds["project-box"] != "container unknown" || kinds["vm-box"] != "vm unknown" || !strings.HasPrefix(kinds["plain-box"], "ctr-node ")) {
			t.Fatalf("expected project-box container unknown, vm-box vm unknown and plain-box ctr-node:\n%s", lr.Stdout)
		}
		if tc.container != "" {
			continue
		}
		var doc struct {
			Hosts    []host
			Runtime  *struct{ Available bool } `json:"runtime"`
			Runtimes []struct{ Name string }   `json:"runtimes"`
		}
		jr := n.MustOpEnv(t, env, "node", "ls", "--json")
		jr.JSON(t, &doc)
		if (!tc.wantWarn && (doc.Runtime != nil || len(doc.Runtimes) != 0)) || (tc.wantWarn && (doc.Runtime == nil || doc.Runtime.Available || len(doc.Runtimes) == 0)) {
			t.Fatalf("%+v json exit=%d: %s%s", tc, jr.Exit, jr.Stdout, jr.Stderr)
		}
		if tc.mode == "host" && !slices.ContainsFunc(doc.Hosts, func(h host) bool {
			return h.Name == "local" && h.Kind == "local" && h.NodeKind == "host"
		}) {
			t.Fatalf("expected a local host row with kind=local and node_kind=host: %s", jr.Stdout)
		}
	}
}
