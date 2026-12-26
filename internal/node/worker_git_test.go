package node

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
	"barelyworkingcode/operator/internal/transport"
)

type pipeTransport struct {
	transport.Transport
	conn net.Conn
}

func (pipeTransport) Kind() string                                       { return "pipe" }
func (p pipeTransport) Dial(context.Context) (io.ReadWriteCloser, error) { return p.conn, nil }

// TestCloneScriptOK runs the worker's clone script with /mirror and /work in temporary folders: the checkout is on the
// branch at the commit, keeps the origin URL and the folder's identity, and git answers GitHub through op.
func TestCloneScriptOK(t *testing.T) {
	tmp := t.TempDir()
	src, mirror, work := filepath.Join(tmp, "src"), filepath.Join(tmp, "mirror"), filepath.Join(tmp, "work")
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") && !strings.HasPrefix(e, "HOME=") {
			env = append(env, e)
		}
	}
	env = append(env, "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1")
	git := func(args ...string) string {
		t.Helper()
		c := exec.Command("git", args...)
		c.Env = env
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main", src)
	git("-C", src, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "one")
	commit := git("-C", src, "rev-parse", "HEAD")
	git("clone", "-q", "--bare", src, mirror)
	git("config", "--global", "--add", "credential.helper", "store")
	git("config", "--global", "--add", "credential.helper", "osxkeychain")
	script := strings.ReplaceAll(strings.ReplaceAll(cloneScript, "/mirror", mirror), "/work", work)
	c := exec.Command("sh", "-c", script, "sh", "fix-1", commit, "git@github.com:acme/x.git", "Acme Dev", "dev@acme.example")
	c.Env = env
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("clone script: %v: %s", err, out)
	}
	for _, w := range []struct{ got, want string }{
		{git("-C", work, "rev-parse", "HEAD"), commit},
		{git("-C", work, "symbolic-ref", "--short", "HEAD"), "fix-1"},
		{git("-C", work, "config", "remote.origin.url"), "git@github.com:acme/x.git"},
		{git("-C", work, "config", "user.name"), "Acme Dev"},
		{git("-C", work, "config", "user.email"), "dev@acme.example"},
		{git("config", "--global", "--get-all", "credential.helper"), ""},
		{git("config", "--global", "credential.https://github.com.helper"), "!op git-credential"},
		{git("config", "--global", "--get-all", "url.https://github.com/.insteadOf"), "git@github.com:\nssh://git@github.com/"},
	} {
		if w.got != w.want {
			t.Errorf("got %q, want %q", w.got, w.want)
		}
	}
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("-C", work, "add", "a.txt")
	git("-C", work, "commit", "-q", "-m", "unpushed")
	for _, f := range []struct{ name, body string }{{"a.txt", "v2\n"}, {"new.txt", "untracked\n"}} {
		if err := os.WriteFile(filepath.Join(work, f.name), []byte(f.body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	wg := workerGit{container: func() bool { return true }, work: work}
	srv := serve.New(telemetry.NewJSONL(os.DevNull), protocol.Caller{Carrier: "pipe", Role: protocol.RoleOperator})
	srv.Handle("worker.status", wg.status)
	srv.HandleStream("worker.archive", wg.archive)
	ctx := context.Background()
	hc, gc := net.Pipe()
	go func() { _ = srv.Serve(ctx, gc, gc); gc.Close() }()
	conn, err := client.Connect(ctx, pipeTransport{conn: hc}, "")
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer conn.Close()
	var st WorkerStatus
	if err := conn.Call(ctx, "worker.status", WorkerStatusParams{Want: "git"}, &st); err != nil || !st.Checked || st.NoOrigin || st.Unmerged == "" {
		t.Fatalf("worker.status git: st=%+v err=%v", st, err)
	}
	var buf bytes.Buffer
	var res WorkerArchiveResult
	if err := conn.Stream(ctx, "worker.archive", struct{}{}, func(raw json.RawMessage) error {
		var ch WorkerArchiveChunk
		err := json.Unmarshal(raw, &ch)
		buf.Write(ch.Data)
		return err
	}, &res); err != nil || !res.Git || res.Bytes == 0 {
		t.Fatalf("worker.archive: res=%+v err=%v", res, err)
	}
	gz, err := gzip.NewReader(&buf)
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	defer gz.Close()
	got := map[string]bool{}
	tr := tar.NewReader(gz)
	for hdr, err := tr.Next(); err != io.EOF; hdr, err = tr.Next() {
		if err != nil {
			t.Fatalf("tar: %v", err)
		}
		got[hdr.Name] = true
	}
	for _, want := range []string{"bundle.git", "changes.patch", "status.txt", "untracked/new.txt"} {
		if !got[want] {
			t.Errorf("archive missing %q; got %v", want, got)
		}
	}
}
