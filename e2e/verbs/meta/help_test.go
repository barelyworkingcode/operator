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
	r := n.Op(t, "help", "--json")
	if r.Exit != 0 {
		t.Fatalf("exit %d: %s", r.Exit, r.Stderr)
	}
	var d struct {
		Verbs []struct{ Name string } `json:"verbs"`
	}
	r.JSON(t, &d)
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
	if r := n.Op(t, "help", "git-credential"); r.Exit != 0 {
		t.Fatalf("op help git-credential: exit %d: %s", r.Exit, r.Stderr)
	}
	r = n.Op(t, "help", "whoami", "--json")
	if r.Exit != 0 {
		t.Fatalf("help whoami: exit %d: %s", r.Exit, r.Stderr)
	}
	var h struct{ Name, Usage string }
	r.JSON(t, &h)
	if h.Name != "whoami" || h.Usage == "" {
		t.Fatalf("unexpected help doc: %+v", h)
	}

	t.Run("offline", func(t *testing.T) {
		home := t.TempDir()
		offline := func(args ...string) fx.Result {
			return n.OpEnv(t, []string{"HOME=" + home, "OP_CREDENTIAL=", "OP_TOKEN=", "OP_SESSION="}, args...)
		}
		if r := offline("help"); r.Exit != 0 || !strings.Contains(r.Stdout, "op help --all") {
			t.Fatalf("offline help: exit %d, stdout=%q stderr=%q", r.Exit, r.Stdout, r.Stderr)
		}
		assertExactSet(t, "offline help --json", helpNames(t, "offline help --json", offline("help", "--json")), "chief", "help", "node", "setup", "version")
		assertExactSet(t, "offline help node --json", helpNames(t, "offline help node --json", offline("help", "node", "--json")), "up", "join", "repair", "show")
		all := helpNames(t, "offline help --all --json", offline("help", "--all", "--json"))
		for _, want := range []string{"start", "secret", "send"} {
			if !all[want] {
				t.Fatalf("offline help --all --json missing %q", want)
			}
		}
		if r := offline("help", "start", "--json"); r.Exit != 0 {
			t.Fatalf("offline help start --json: exit %d: %s", r.Exit, r.Stderr)
		}
		if _, err := os.Stat(filepath.Join(home, ".op", "node", "op.sock")); !os.IsNotExist(err) {
			t.Fatalf("offline op help created op.sock (err=%v)", err)
		}
	})

	t.Run("worker", func(t *testing.T) {
		w := n.Session(t)
		assertExactSet(t, "worker help --json", helpNames(t, "worker help --json", n.AsWorker(t, w, "help", "--json")), "send", "ps", "rename", "ask", "note", "waiting", "whoami", "help", "owner", "topic", "version")
		assertExactSet(t, "worker help owner --json", helpNames(t, "worker help owner --json", n.AsWorker(t, w, "help", "owner", "--json")), "login", "status")
		assertExactSet(t, "worker help topic --json", helpNames(t, "worker help topic --json", n.AsWorker(t, w, "help", "topic", "--json")), "members")
	})

	t.Run("lead", func(t *testing.T) {
		r := n.Op(t, "topic", "new", fx.Name(t, "helplead"), "--json")
		if r.Exit != 0 {
			t.Fatalf("topic new: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var rec struct{ ID, Lead string }
		r.JSON(t, &rec)
		t.Cleanup(func() { n.Op(t, "topic", "done", rec.ID) })
		n.WaitState(t, rec.Lead, "idle")

		got := helpNames(t, "lead help --json", n.AsWorker(t, rec.Lead, "help", "--json"))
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
		assertExactSet(t, "lead help owner --json", helpNames(t, "lead help owner --json", n.AsWorker(t, rec.Lead, "help", "owner", "--json")), "login", "status")
		assertExactSet(t, "lead help pair --json", helpNames(t, "lead help pair --json", n.AsWorker(t, rec.Lead, "help", "pair", "--json")), "ls")
	})
}
