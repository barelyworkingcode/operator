package projecthost

import (
	"context"
	"path/filepath"
	"testing"
)

// What a container worker's clone is made from: the folder's branch, commit, origin and Git identity.
func TestCheckoutOK(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ctx := context.Background()
	run := func(dir string, args ...string) string {
		t.Helper()
		out, err := git(ctx, dir, args...)
		if err != nil {
			t.Fatalf("git %v in %s: %v", args, dir, err)
		}
		return out
	}
	commit := func(dir, msg string) {
		run(dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", msg)
	}
	root := t.TempDir()
	dir, origin, ahead := filepath.Join(root, "app"), filepath.Join(root, "origin.git"), filepath.Join(root, "ahead")
	run(root, "init", "-q", "-b", "main", dir)
	commit(dir, "one")
	head := run(dir, "rev-parse", "HEAD")
	run(root, "clone", "-q", "--bare", dir, origin)
	run(root, "clone", "-q", origin, ahead)
	commit(ahead, "two")
	run(ahead, "push", "-q", "origin", "HEAD")
	run(dir, "remote", "add", "origin", origin)
	run(dir, "config", "user.name", "Acme Dev")
	run(dir, "config", "user.email", "dev@acme.example")

	branch, got, gotOrigin, err := Checkout(ctx, dir)
	if err != nil || branch != "main" || got != head || gotOrigin != origin {
		t.Fatalf("Checkout: %q %q %q %v, want main %s %s", branch, got, gotOrigin, err, head, origin)
	}
	if name, email := Identity(ctx, dir); name != "Acme Dev" || email != "dev@acme.example" {
		t.Fatalf("Identity: %q %q, want Acme Dev and dev@acme.example", name, email)
	}
}
