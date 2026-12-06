package host

// verb: template apply
// owns: internal/cli/host/template_apply.go, internal/template/behind.go

import (
	_ "embed"
	"slices"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

//go:embed testdata/TestTemplateApplyOK.golden
var testTemplateApplyOKGolden string

func TestTemplateApplyOK(t *testing.T) {
	// Not parallel: modifies the shared node's hosts.json.
	f := fx.Load(t)
	n := f.StartNode(t, "op4", fx.NoJoin())
	tmpl := fx.Name(t, "optest-"+f.Run)
	host := f.HostName(t)
	t.Cleanup(func() {
		n.Op(t, "container", "rm", host, "--destroy", "--yes")
		n.Op(t, "template", "destroy", tmpl)
	})
	show := func() (images, containers []string) {
		t.Helper()
		var sd struct {
			Images     []string `json:"images"`
			Containers []string `json:"containers"`
		}
		n.MustOpJSON(t, &sd, "template", "show", tmpl, "--json")
		return sd.Images, sd.Containers
	}
	n.MustOp(t, "template", "create", tmpl)
	n.MustOp(t, "template", "build", tmpl)
	r1, _ := show()
	if len(r1) != 1 {
		t.Fatalf("images after the first build: %v, want one", r1)
	}
	n.MustOp(t, "container", "add", "container", host, "--template", tmpl)
	if _, c := show(); !slices.Equal(c, []string{host}) {
		t.Fatalf("containers after host add: %v, want [%s]", c, host)
	}
	n.MustOp(t, "template", "add", tmpl, "git")
	n.MustOp(t, "template", "build", tmpl)
	both, _ := show()
	if len(both) != 2 || !slices.Contains(both, r1[0]) {
		t.Fatalf("images after the second build: %v, want %s kept (a container uses it) and the new one", both, r1[0])
	}
	var r2 string
	for _, ref := range both {
		if ref != r1[0] {
			r2 = ref
		}
	}
	var d struct {
		Changed      bool   `json:"changed"`
		FromRevision string `json:"from_revision"`
		ToRevision   string `json:"to_revision"`
		State        string `json:"state"`
	}
	r := n.MustOpJSON(t, &d, "template", "apply", tmpl, host, "--json")
	if !d.Changed || d.FromRevision == d.ToRevision || d.State != "stopped" {
		t.Fatalf("apply: %s", r.Stdout)
	}
	var sd struct {
		Behind []any `json:"behind"`
	}
	s := n.MustOpJSON(t, &sd, "template", "show", tmpl, "--json")
	if len(sd.Behind) != 0 {
		t.Fatalf("host still behind: %s", s.Stdout)
	}

	// The host moved to the new revision, so removing it frees nothing: the first image is the previous one and stays.
	var rd struct {
		Destroyed struct {
			Images []string `json:"images"`
		} `json:"destroyed"`
	}
	rm := n.MustOpJSON(t, &rd, "container", "rm", host, "--json")
	if len(rd.Destroyed.Images) != 0 {
		t.Fatalf("container rm: want destroyed.images empty: %s%s", rm.Stdout, rm.Stderr)
	}
	if imgs, c := show(); len(imgs) != 2 || !slices.Contains(imgs, r1[0]) || !slices.Contains(imgs, r2) || len(c) != 0 {
		t.Fatalf("after host rm: images %v containers %v, want %s and %s and no container", imgs, c, r1[0], r2)
	}

	// Taking the recipe back makes the first revision current again: the build keeps the second as the previous one.
	n.MustOp(t, "template", "rm", tmpl, "git")
	var bd struct {
		RemovedImages []string `json:"removed_images"`
	}
	b := n.MustOpJSON(t, &bd, "template", "build", tmpl, "--json")
	if slices.Contains(bd.RemovedImages, r2) {
		t.Fatalf("build: want %s kept as the previous image: %s%s", r2, b.Stdout, b.Stderr)
	}
	if imgs, _ := show(); !slices.Contains(imgs, r2) {
		t.Fatalf("images after the rebuild: %v, want %s and %s", imgs, r1[0], r2)
	}
	fx.Golden(t, testTemplateApplyOKGolden, fx.EngineCalls(t, tmpl, host), map[string]string{n.Home: "<root>/op1", tmpl: "<tmpl>", host: "<host>"})
}
