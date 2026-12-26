package meta

// verb: help
// owns: internal/cli/help.go, internal/cli/base/text.go

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func assertExactSet(t *testing.T, label string, got map[string]bool, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
	for _, w := range want {
		if !got[w] {
			t.Fatalf("%s: missing %q in %v", label, w, got)
		}
	}
}

func helpNames(t *testing.T, label string, r fx.Result) map[string]bool {
	t.Helper()
	if r.Exit != 0 {
		t.Fatalf("%s: exit %d: %s%s", label, r.Exit, r.Stdout, r.Stderr)
	}
	var d struct {
		Verbs    []struct{ Name string } `json:"verbs"`
		Subverbs []struct{ Name string } `json:"subverbs"`
	}
	r.JSON(t, &d)
	out := map[string]bool{}
	for _, v := range append(d.Verbs, d.Subverbs...) {
		out[v.Name] = true
	}
	return out
}

func TestHelpOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).Node(0)
	var d struct {
		Verbs []struct{ Name string } `json:"verbs"`
	}
	n.MustOpJSON(t, &d, "help", "--json")
	found := false
	prev := ""
	afterSessions := false
	for i, v := range d.Verbs {
		found = found || v.Name == "whoami"
		if i == 0 && v.Name != "start" {
			t.Fatalf("op help --json starts with %s, want start", v.Name)
		}
		if afterSessions && v.Name < prev {
			t.Fatalf("op help --json lists %s after %s: the verbs after whoami are not A to Z", v.Name, prev)
		}
		afterSessions = afterSessions || v.Name == "whoami"
		if afterSessions && v.Name != "whoami" {
			prev = v.Name
		}
		if v.Name == "git-credential" {
			t.Fatalf("op help --json lists the plumbing verb git-credential")
		}
		switch v.Name {
		case "clear", "events", "mockups", "run", "watch", "asset":
			t.Fatalf("op help --json lists the removed verb %s", v.Name)
		}
	}
	if !found {
		t.Fatalf("whoami not listed: %+v", d.Verbs)
	}
	for _, c := range []struct{ verb, hidden string }{{"mcp", "bridge"}, {"node", "pipe"}} {
		r := n.Op(t, "help", c.verb, "--json")
		if r.Exit != 0 || strings.Contains(r.Stdout, `"name":"`+c.hidden+`"`) {
			t.Fatalf("op help %s --json: exit %d, lists %s: %s", c.verb, r.Exit, c.hidden, r.Stdout)
		}
	}
	n.MustOp(t, "help", "git-credential")
	var h struct{ Name, Usage string }
	n.MustOpJSON(t, &h, "help", "whoami", "--json")
	if h.Name != "whoami" || h.Usage == "" {
		t.Fatalf("unexpected help doc: %+v", h)
	}

	t.Run("offline", func(t *testing.T) {
		home := t.TempDir()
		offline := func(args ...string) fx.Result {
			t.Helper()
			return n.MustOpEnv(t, []string{"HOME=" + home, "OP_CREDENTIAL=", "OP_TOKEN=", "OP_SESSION="}, args...)
		}
		if r := offline("help"); !strings.Contains(r.Stdout, "op help --all") {
			t.Fatalf("offline help: stdout=%q stderr=%q", r.Stdout, r.Stderr)
		}
		assertExactSet(t, "offline help --json", helpNames(t, "offline help --json", offline("help", "--json")), "chief", "help", "node", "setup", "version")
		assertExactSet(t, "offline help node --json", helpNames(t, "offline help node --json", offline("help", "node", "--json")), "up", "join", "repair", "show")
		all := helpNames(t, "offline help --all --json", offline("help", "--all", "--json"))
		for _, want := range []string{"start", "secret", "send"} {
			if !all[want] {
				t.Fatalf("offline help --all --json missing %q", want)
			}
		}
		offline("help", "start", "--json")
		if _, err := os.Stat(filepath.Join(home, ".op", "node", "op.sock")); !os.IsNotExist(err) {
			t.Fatalf("offline op help created op.sock (err=%v)", err)
		}
	})

	t.Run("worker", func(t *testing.T) {
		w := n.Session(t)
		assertExactSet(t, "worker help --json", helpNames(t, "worker help --json", n.MustAsWorker(t, w, "help", "--json")), "send", "ps", "rename", "ask", "note", "waiting", "whoami", "help", "owner", "topic", "mcp", "service", "version")
		assertExactSet(t, "worker help owner --json", helpNames(t, "worker help owner --json", n.MustAsWorker(t, w, "help", "owner", "--json")), "login", "status")
		assertExactSet(t, "worker help topic --json", helpNames(t, "worker help topic --json", n.MustAsWorker(t, w, "help", "topic", "--json")), "members")
		assertExactSet(t, "worker help service --json", helpNames(t, "worker help service --json", n.MustAsWorker(t, w, "help", "service", "--json")), "ls", "test")
	})

	t.Run("lead", func(t *testing.T) {
		var rec struct{ ID, Lead string }
		n.MustOpJSON(t, &rec, "topic", "new", fx.Name(t, "helplead"), "--json")
		t.Cleanup(func() { n.Op(t, "topic", "done", rec.ID) })
		n.WaitState(t, rec.Lead, "idle")

		got := helpNames(t, "lead help --json", n.MustAsWorker(t, rec.Lead, "help", "--json"))
		for _, want := range []string{"start", "wait", "peek", "usage", "owner", "pair", "topic"} {
			if !got[want] {
				t.Fatalf("lead help --json missing %q in %v", want, got)
			}
		}
		for _, omit := range []string{"secret", "setup", "release", "chief", "container", "template", "tool", "page"} {
			if got[omit] {
				t.Fatalf("lead help --json unexpectedly lists chiefOnly verb %q", omit)
			}
		}
		assertExactSet(t, "lead help owner --json", helpNames(t, "lead help owner --json", n.MustAsWorker(t, rec.Lead, "help", "owner", "--json")), "login", "status")
		assertExactSet(t, "lead help pair --json", helpNames(t, "lead help pair --json", n.MustAsWorker(t, rec.Lead, "help", "pair", "--json")), "ls")
	})
}
