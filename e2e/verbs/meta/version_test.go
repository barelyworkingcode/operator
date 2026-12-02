// Package meta holds the verb tests of internal/cli (version, help) and internal/cli/whoami.
package meta

// verb: version
// owns: internal/buildinfo/, internal/cli/verbs.go, scripts/build.sh

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/scripts"
)

func TestVersionOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).Node(0)
	r := n.Op(t, "version", "--json")
	if r.Exit != 0 {
		t.Fatalf("exit %d: %s", r.Exit, r.Stderr)
	}
	var v struct{ Version, Commit, OS, Arch string }
	r.JSON(t, &v)
	if v.Version == "" || v.OS != "linux" || v.Arch == "" {
		t.Fatalf("unexpected version doc: %+v", v)
	}
	t.Run("op --version equals op version", func(t *testing.T) {
		flag := n.Op(t, "--version")
		if flag.Exit != 0 {
			t.Fatalf("op --version: exit %d, want 0: %s%s", flag.Exit, flag.Stdout, flag.Stderr)
		}
		if verb := n.Op(t, "version"); flag.Stdout != verb.Stdout {
			t.Fatalf("op --version prints %q, op version prints %q", flag.Stdout, verb.Stdout)
		}
	})
	t.Run("release tags leave the build id", func(t *testing.T) {
		_, rest, _ := strings.Cut(scripts.Build, "version=$(")
		cmd, _, _ := strings.Cut(rest, ")\n")
		dir := t.TempDir()
		run := func(script string) string {
			x := exec.Command("bash", "-ec", script)
			x.Dir = dir
			x.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_AUTHOR_NAME=op", "GIT_AUTHOR_EMAIL=op@example.com", "GIT_COMMITTER_NAME=op", "GIT_COMMITTER_EMAIL=op@example.com"}
			out, err := x.CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v: %s", script, err, out)
			}
			return strings.TrimSpace(string(out))
		}
		before := run("c() { git commit -q --allow-empty -m c; }; git init -q; c; git tag pre-testing-v2; c; c; c; " + cmd)
		if !strings.HasPrefix(before, "pre-testing-v2-3-g") {
			t.Fatalf("build id %q, want prefix pre-testing-v2-3-g", before)
		}
		if after := run("git tag release-x HEAD~2; " + cmd); after != before {
			t.Fatalf("a release tag changed the build id: %q -> %q", before, after)
		}
	})
}
