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
	// Not parallel: op writes hosts.json with no lock, so two host adds at once lose one.
	f := fx.Load(t)
	n := f.StartNode(t, "op4", fx.NoJoin())
	tmpl := fx.Name(t, "optest-"+f.Run)
	host := f.HostName(t)
	t.Cleanup(func() {
		n.Op(t, "container", "rm", host, "--destroy", "--yes")
		n.Op(t, "template", "destroy", tmpl)
	})
	run := func(args ...string) {
		t.Helper()
		if r := n.Op(t, args...); r.Exit != 0 {
			t.Fatalf("op %v: exit %d: %s%s", args, r.Exit, r.Stdout, r.Stderr)
		}
	}
	show := func() (images, containers []string) {
		t.Helper()
		r := n.Op(t, "template", "show", tmpl, "--json")
		var sd struct {
			Images     []string `json:"images"`
			Containers []string `json:"containers"`
		}
		r.JSON(t, &sd)
		if r.Exit != 0 {
			t.Fatalf("template show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		return sd.Images, sd.Containers
	}
	run("template", "create", tmpl)
	run("template", "build", tmpl)
	r1, _ := show()
	if len(r1) != 1 {
		t.Fatalf("images after the first build: %v, want one", r1)
	}
	run("container", "add", "container", host, "--template", tmpl)
	if _, c := show(); !slices.Equal(c, []string{host}) {
		t.Fatalf("containers after host add: %v, want [%s]", c, host)
	}
	run("template", "add", tmpl, "git")
	run("template", "build", tmpl)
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
	r := n.Op(t, "template", "apply", tmpl, host, "--json")
	if r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d struct {
		Changed      bool   `json:"changed"`
		FromRevision string `json:"from_revision"`
		ToRevision   string `json:"to_revision"`
		State        string `json:"state"`
	}
	r.JSON(t, &d)
	if !d.Changed || d.FromRevision == d.ToRevision || d.State != "stopped" {
		t.Fatalf("apply: %s", r.Stdout)
	}
	s := n.Op(t, "template", "show", tmpl, "--json")
	var sd struct {
		Behind []any `json:"behind"`
	}
	s.JSON(t, &sd)
	if len(sd.Behind) != 0 {
		t.Fatalf("host still behind: %s", s.Stdout)
	}

	// The host moved to the new revision, so removing it frees nothing: the first image is the previous one and stays.
	rm := n.Op(t, "container", "rm", host, "--json")
	var rd struct {
		Destroyed struct {
			Images []string `json:"images"`
		} `json:"destroyed"`
	}
	rm.JSON(t, &rd)
	if rm.Exit != 0 || len(rd.Destroyed.Images) != 0 {
		t.Fatalf("container rm: exit %d, want destroyed.images empty: %s%s", rm.Exit, rm.Stdout, rm.Stderr)
	}
	if imgs, c := show(); len(imgs) != 2 || !slices.Contains(imgs, r1[0]) || !slices.Contains(imgs, r2) || len(c) != 0 {
		t.Fatalf("after host rm: images %v containers %v, want %s and %s and no container", imgs, c, r1[0], r2)
	}

	// Taking the recipe back makes the first revision current again: the build keeps the second as the previous one.
	run("template", "rm", tmpl, "git")
	b := n.Op(t, "template", "build", tmpl, "--json")
	var bd struct {
		RemovedImages []string `json:"removed_images"`
	}
	b.JSON(t, &bd)
	if b.Exit != 0 || slices.Contains(bd.RemovedImages, r2) {
		t.Fatalf("build: exit %d, want %s kept as the previous image: %s%s", b.Exit, r2, b.Stdout, b.Stderr)
	}
	if imgs, _ := show(); !slices.Contains(imgs, r2) {
		t.Fatalf("images after the rebuild: %v, want %s and %s", imgs, r1[0], r2)
	}
	fx.Golden(t, testTemplateApplyOKGolden, fx.EngineCalls(t, tmpl, host), map[string]string{n.Home: "<root>/op1", tmpl: "<tmpl>", host: "<host>"})
}
