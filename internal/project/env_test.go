package project

import "testing"

func TestEnvDefaultAndHash(t *testing.T) {
	def := DefaultEnv()
	if def.CPUs != 4 || def.Memory != "2g" || def.Base.Linux != "debian:trixie-slim" || def.Base.MacOS != "op-macos-base" {
		t.Fatalf("DefaultEnv = %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultEnv.Validate: %v", err)
	}

	hDef := def.Hash()
	if len(hDef) != 12 {
		t.Fatalf("Hash length = %d (%q), want 12", len(hDef), hDef)
	}
	if got := (Env{}).Hash(); got != hDef {
		t.Fatalf("empty Env hash %q != DefaultEnv hash %q", got, hDef)
	}

	e1 := Env{
		CPUs:   2,
		Memory: "4g",
		Base:   EnvBase{Linux: "debian:trixie-slim", MacOS: "op-macos-base"},
		Tools:  map[string]string{"go": "1.27.4", "jq": "latest"},
		Setup:  EnvSetup{Linux: []string{"apt-get update"}},
	}
	e2 := Env{
		CPUs:   8,
		Memory: "16g",
		Base:   EnvBase{Linux: "debian:trixie-slim", MacOS: "op-macos-base"},
		Tools:  map[string]string{"jq": "latest", "go": "1.27.4"},
		Setup:  EnvSetup{Linux: []string{"apt-get update"}},
	}
	if e1.Hash() != e2.Hash() {
		t.Fatalf("CPUs/Memory or map order changed Hash: %q vs %q", e1.Hash(), e2.Hash())
	}
	if e1.Hash() == hDef {
		t.Fatalf("Env with tools/setup matched DefaultEnv hash %q", hDef)
	}

	e3 := e1
	e3.Base.Linux = "ubuntu:24.04"
	if e3.Hash() == e1.Hash() {
		t.Fatalf("changing base.linux did not change hash")
	}

	if got := e1.ImageHash("aaaa"); got == e1.ImageHash("bbbb") {
		t.Fatalf("ImageHash does not change with the op binary: %q", got)
	}
	if got, want := e1.ImageHash("aaaa"), e1.ImageHash("aaaa"); got != want || len(got) != 12 {
		t.Fatalf("ImageHash = %q, want stable 12-hex %q", got, want)
	}
	if e1.ImageHash("aaaa") != e2.ImageHash("aaaa") {
		t.Fatalf("CPUs/Memory or map order changed ImageHash: %q vs %q", e1.ImageHash("aaaa"), e2.ImageHash("aaaa"))
	}
	if e1.ImageHash("aaaa") == e3.ImageHash("aaaa") {
		t.Fatalf("changing base.linux did not change ImageHash")
	}

	p := Project{
		Name:  "demo",
		Scope: ScopeLocal,
		Node:  "local",
		Dir:   "/tmp/demo",
		Tool:  "claude",
		Env:   &e1,
	}
	if err := Validate(p); err != nil {
		t.Fatalf("Validate(Project with Env): %v", err)
	}
}
