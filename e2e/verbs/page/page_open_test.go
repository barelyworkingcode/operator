package page

// verb: page open
// owns: internal/cli/page/, internal/page/, internal/node/

import (
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestPageOpenOK(t *testing.T) {
	f := fx.Load(t)
	n, peer := f.StartNode(t, "pgopen"), f.Node(1)
	n.MustOp(t, "node", "up", "--page")
	local, remote := fx.Name(t, "note")+".md", fx.Name(t, "rep")+".md"
	wd, _ := os.Getwd()
	self, _ := os.Stat("page_open_test.go")
	t.Cleanup(func() { os.Remove(filepath.Join(peer.Home, "dir", remote)) })
	for p, body := range map[string]string{filepath.Join(n.Home, local): "# hello\n", filepath.Join(peer.Home, "dir", remote): "# report\n"} {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	for _, c := range []struct {
		arg, host, path, name, pane string
		size                        int
	}{
		{"page_open_test.go", "local", filepath.Join(wd, "page_open_test.go"), "page_open_test.go", "f1", int(self.Size())},
		{"local:~/" + local, "local", filepath.Join(n.Home, local), local, "f2", 8},
		{peer.Name + ":~/dir/" + remote, peer.Name, filepath.Join(peer.Home, "dir", remote), remote, "f3", 9},
	} {
		var got struct {
			Host, Path, Name, Pane string
			Size, Viewers          int
		}
		n.MustOpJSON(t, &got, "page", "open", c.arg, "--json")
		if got.Host != c.host || got.Path != c.path || got.Name != c.name || got.Pane != c.pane || got.Size != c.size || got.Viewers != 0 {
			t.Fatalf("page open %s: %+v, want %+v", c.arg, got, c)
		}
	}
	if r := n.AsWorker(t, n.Session(t), "page", "open", filepath.Join(n.Home, local)); r.Exit != 13 {
		t.Fatalf("worker page open: exit %d, want 13: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
}
