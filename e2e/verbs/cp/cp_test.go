package cp

// verb: cp
// owns: internal/cli/cp/, internal/node/

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestCpOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	n, peer, peer2 := f.StartNode(t, "cp", fx.ChiefTag()), f.Node(1), f.Node(2)
	dir, src, dst := fx.Name(t, "in"), fx.Name(t, "a")+".bin", fx.Name(t, "d")+".bin"
	t.Cleanup(func() { os.RemoveAll(filepath.Join(peer.Home, dir)) })
	body := make([]byte, 2<<20)
	rand.Read(body)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	same := func(path string, want []byte) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: err %v, %d bytes, want %d equal bytes", path, err, len(got), len(want))
		}
	}
	must(os.WriteFile(filepath.Join(n.Home, src), body, 0o755))
	must(os.MkdirAll(filepath.Join(peer.Home, dir), 0o755))
	peerDst := filepath.Join(peer.Home, dir, dst)

	var got struct {
		Src, Dst struct{ Node, Path string }
		Size     int
	}
	n.MustOpJSON(t, &got, "cp", "~/"+src, peer.Name+":~/"+dir+"/"+dst, "--json")
	if got.Src.Node != "local" || got.Src.Path != filepath.Join(n.Home, src) ||
		got.Dst.Node != peer.Name || got.Dst.Path != peerDst || got.Size != len(body) {
		t.Fatalf("cp json: %+v", got)
	}
	same(peerDst, body)
	if st, err := os.Stat(peerDst); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("mode of %s: %v %v, want 0755", peerDst, st, err)
	}

	back := filepath.Join(n.Home, "back-"+dst)
	n.MustOp(t, "cp", peer.Name+":~/"+dir+"/"+dst, back)
	same(back, body)

	p2 := filepath.Join(peer2.Home, "c-"+dst)
	t.Cleanup(func() { os.Remove(p2) })
	n.MustOp(t, "cp", peer.Name+":~/"+dir+"/"+dst, peer2.Name+":~/c-"+dst)
	same(p2, body)

	next := []byte("replacement bytes")
	must(os.WriteFile(filepath.Join(n.Home, src), next, 0o644))
	n.MustOp(t, "cp", "~/"+src, peer.Name+":~/"+dir+"/"+dst, "--force")
	same(peerDst, next)

	log, err := os.ReadFile(filepath.Join(peer.Home, ".op", "log", "op.jsonl"))
	if err != nil || !strings.Contains(string(log), `"op":"node.file.write"`) {
		t.Fatalf("peer log has no node.file.write line: %v", err)
	}

	if r := n.AsWorker(t, n.Session(t), "cp", "~/"+src, peer.Name+":~/"+dir+"/w.bin"); r.Exit != 13 {
		t.Fatalf("worker cp: exit %d, want 13: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if _, err := os.Stat(filepath.Join(peer.Home, dir, "w.bin")); !os.IsNotExist(err) {
		t.Fatalf("worker cp wrote on the peer: %v", err)
	}
}
