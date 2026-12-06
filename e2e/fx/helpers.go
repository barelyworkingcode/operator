package fx

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// AddTool runs `op tool add <args...>` and registers cleanup to remove the tool.
// args must begin with <host> <tool>.
func (n *Node) AddTool(t testing.TB, args ...string) Result {
	t.Helper()
	if len(args) < 2 {
		t.Fatal("AddTool requires <host> <tool> ...")
	}
	r := n.MustOp(t, append([]string{"tool", "add"}, args...)...)
	host, name := args[0], args[1]
	t.Cleanup(func() { n.Op(t, "tool", "rm", host, name) })
	return r
}

// AddSecret stores secret name with value on stdin and registers cleanup to remove it.
func (n *Node) AddSecret(t testing.TB, name, value string) Result {
	t.Helper()
	stdin := value
	if !strings.HasSuffix(stdin, "\n") {
		stdin += "\n"
	}
	r := n.MustOpStdin(t, stdin, "secret", "add", name)
	t.Cleanup(func() { n.Op(t, "secret", "rm", name, "--yes") })
	return r
}

// NewTopic creates a topic with `op topic new` and registers cleanup to mark it done.
// It returns the topic ID.
func (n *Node) NewTopic(t testing.TB, title string, extraArgs ...string) string {
	t.Helper()
	args := append([]string{"topic", "new", title}, extraArgs...)
	if !slices.Contains(args, "--json") {
		args = append(args, "--json")
	}
	var rec struct {
		ID string `json:"id"`
	}
	r := n.MustOpJSON(t, &rec, args...)
	if rec.ID == "" {
		t.Fatalf("topic new returned no id: %s", r.Stdout)
	}
	t.Cleanup(func() { n.Op(t, "topic", "done", rec.ID) })
	return rec.ID
}

// SendJournal writes lines to a temporary journal file and sends `standin journal <file>` to session.
func (n *Node) SendJournal(t testing.TB, session string, lines ...string) Result {
	t.Helper()
	path := filepath.Join(t.TempDir(), "journal")
	body := ""
	if len(lines) > 0 {
		body = strings.Join(lines, "\n") + "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return n.MustOp(t, "send", session, "standin journal "+path)
}

// PeekLines runs `op peek <session> <args...> --json` and returns the lines.
func (n *Node) PeekLines(t testing.TB, session string, args ...string) []string {
	t.Helper()
	cmd := append([]string{"peek", session}, args...)
	if !slices.Contains(cmd, "--json") {
		cmd = append(cmd, "--json")
	}
	var doc struct {
		Lines []string `json:"lines"`
	}
	n.MustOpJSON(t, &doc, cmd...)
	return doc.Lines
}

// MkFIFO creates a named pipe at dir/name (using t.TempDir() if dir == "") with 0o777
// permissions and registers cleanup that opens O_WRONLY|O_NONBLOCK to unblock any reader.
func MkFIFO(t testing.TB, dir, name string) string {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := syscall.Mkfifo(p, 0o777); err != nil {
		t.Fatalf("mkfifo %s: %v", p, err)
	}
	if err := os.Chmod(p, 0o777); err != nil {
		t.Fatalf("chmod %s: %v", p, err)
	}
	t.Cleanup(func() {
		if w, err := os.OpenFile(p, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			w.Close()
		}
	})
	return p
}

// AssertNoSecretLeak walks root and fails t if any regular file contains secret.
func AssertNoSecretLeak(t testing.TB, root, secret string) {
	t.Helper()
	if secret == "" {
		t.Fatal("AssertNoSecretLeak: empty secret")
	}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		if b, rerr := os.ReadFile(path); rerr == nil && strings.Contains(string(b), secret) {
			t.Errorf("secret value leaked in %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}

type pipeShimCfg struct {
	logFile    string
	cases      []string
	defaultRes string
}

// PipeShimOpt configures the docker `op node pipe` shim created by PipeShim.
type PipeShimOpt func(*pipeShimCfg)

// PipeLog appends each JSON-RPC request line seen by the pipe shim to path.
func PipeLog(path string) PipeShimOpt { return func(c *pipeShimCfg) { c.logFile = path } }

// PipeMethod adds a response arm for a JSON-RPC method with the given result JSON literal.
func PipeMethod(method, resultJSON string) PipeShimOpt {
	return func(c *pipeShimCfg) {
		esc := strings.ReplaceAll(resultJSON, "'", `'\''`)
		c.cases = append(c.cases, fmt.Sprintf(`  *'"method":"%s"'*) printf '{"id":"%%s","type":"response","result":%s}\n' "$id";;`, method, esc))
	}
}

// PipeCase adds a raw sh `case "$l" in` arm to the pipe shim (with access to $l, $id, $args).
func PipeCase(shArm string) PipeShimOpt {
	return func(c *pipeShimCfg) { c.cases = append(c.cases, "  "+shArm) }
}

// PipeDefault sets the fallback JSON result returned for unmatched methods (default "{}").
func PipeDefault(resultJSON string) PipeShimOpt {
	return func(c *pipeShimCfg) { c.defaultRes = resultJSON }
}

// PipeShim writes a `docker` executable in dir (or t.TempDir() if dir == "") that intercepts
// `op node pipe` invocations to answer hello and configured methods, forwarding all other docker
// calls to the real docker binary on PATH. It returns dir.
func PipeShim(t testing.TB, dir string, opts ...PipeShimOpt) string {
	t.Helper()
	realDocker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	if dir == "" {
		dir = t.TempDir()
	}
	cfg := pipeShimCfg{defaultRes: "{}"}
	for _, o := range opts {
		o(&cfg)
	}
	var b strings.Builder
	b.WriteString("#!/bin/sh\ncase \"$*\" in *\"op node pipe\"*) ;; *) exec ")
	b.WriteString(quote(realDocker))
	b.WriteString(" \"$@\";; esac\nargs=\"$*\"\nwhile IFS= read -r l; do\n")
	if cfg.logFile != "" {
		b.WriteString("  printf '%s\\n' \"$l\" >> ")
		b.WriteString(quote(cfg.logFile))
		b.WriteByte('\n')
	}
	b.WriteString("  id=$(printf '%s' \"$l\" | sed 's/.*\"id\":\"\\([^\"]*\\)\".*/\\1/')\n  case \"$l\" in\n")
	b.WriteString("  *'\"method\":\"hello\"'*) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":{\"proto\":9,\"min_proto\":1,\"op_version\":\"v0.0.0\",\"commit\":\"0\",\"boot\":\"0f3a9c2e51b7d8a4\",\"os\":\"linux\",\"arch\":\"amd64\",\"path\":\"/usr/local/bin/op\",\"name\":\"\",\"caller\":{\"carrier\":\"pipe\",\"role\":\"operator\"}}}\\n' \"$id\";;\n")
	for _, c := range cfg.cases {
		b.WriteString(c)
		b.WriteByte('\n')
	}
	escDef := strings.ReplaceAll(cfg.defaultRes, "'", `'\''`)
	b.WriteString("  *) printf '{\"id\":\"%s\",\"type\":\"response\",\"result\":" + escDef + "}\\n' \"$id\";; esac\ndone\n")
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(b.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// GitCloneShim writes a `git` executable in dir (or t.TempDir() if dir == "") that intercepts
// non-file:// `git clone` calls, records them in recDir/calls and recDir/args (when recDir != ""),
// and initializes a repo with origin pointing at the cloned URL and an initial empty commit.
// Other git commands and file:// clones pass through to the real git binary. It returns dir.
func GitCloneShim(t testing.TB, dir, recDir string) string {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if dir == "" {
		dir = t.TempDir()
	}
	rec := ""
	if recDir != "" {
		rec = fmt.Sprintf("echo clone >> %s; printf '%%s\\n' \"$@\" > %s\n",
			quote(filepath.Join(recDir, "calls")), quote(filepath.Join(recDir, "args")))
	}
	rg := quote(realGit)
	script := "#!/bin/sh\nfor a in \"$@\"; do prev=\"$last\"; last=\"$a\"; [ \"$a\" = clone ] && c=1; done\n" +
		"if [ -n \"$c\" ]; then\n" +
		"case \"$prev\" in file://*) exec " + rg + " \"$@\" ;; esac\n" +
		rec +
		rg + " init -q -b main \"$last\" && " + rg + " -C \"$last\" remote add origin \"$prev\" &&\n" +
		"exec " + rg + " -C \"$last\" -c user.name=t -c user.email=t@t commit -q --allow-empty -m init; fi\n" +
		"exec " + rg + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// PipeRPC performs a hello + single JSON-RPC request over `op node pipe` and decodes the response
// result into dst (when non-nil).
func (n *Node) PipeRPC(t testing.TB, method string, params, dst any) {
	t.Helper()
	pb := []byte("{}")
	if params != nil {
		var err error
		pb, err = json.Marshal(params)
		if err != nil {
			t.Fatalf("node pipe %s marshal params: %v", method, err)
		}
	}
	reqs := `{"id":"1","type":"request","method":"hello","params":{"proto":9,"min_proto":9,"op_version":"","commit":""}}` + "\n" +
		fmt.Sprintf(`{"id":"2","type":"request","method":%q,"params":%s}`+"\n", method, pb)
	r := n.MustOpStdin(t, reqs, "node", "pipe")
	for _, line := range strings.Split(strings.TrimSpace(r.Stdout), "\n") {
		var f struct {
			ID, Type string
			Result   json.RawMessage
		}
		if json.Unmarshal([]byte(line), &f) == nil && f.ID == "2" {
			if f.Type != "response" {
				t.Fatalf("node pipe %s: %s", method, line)
			}
			if dst != nil {
				if err := json.Unmarshal(f.Result, dst); err != nil {
					t.Fatalf("node pipe %s result: %v: %s", method, err, f.Result)
				}
			}
			return
		}
	}
	t.Fatalf("node pipe %s returned no response: %s", method, r.Stdout)
}
