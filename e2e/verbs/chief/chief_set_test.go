// Package chief holds the verb tests of internal/cli/chief.
package chief

// verb: chief set
// owns: internal/cli/chief/, internal/chiefdir/

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func chiefJSON(t *testing.T, n *fx.Node) (r struct{ Dir, Tool, Config string }) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(n.Home, ".op", "chief.json"))
	if err != nil || json.Unmarshal(b, &r) != nil {
		t.Fatalf("chief.json: err=%v body=%s", err, b)
	}
	return r
}

func TestChiefSetOK(t *testing.T) {
	// A scratch node: the recorded chief folder is node-wide state.
	op2 := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	dir := filepath.Join(op2.Home, fx.Name(t, "chief"))
	t.Cleanup(func() { os.RemoveAll(dir) })
	r := op2.Op(t, "chief", "set", "--tool", "claude", "--dir", dir, "--json")
	if r.Exit != 0 {
		t.Fatalf("chief set: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Dir  string `json:"dir"`
		Tool string `json:"tool"`
	}
	r.JSON(t, &doc)
	if doc.Dir != dir || doc.Tool != "claude" {
		t.Fatalf("json dir=%q tool=%q, want %q claude", doc.Dir, doc.Tool, dir)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("chief dir not empty: err=%v len=%d", err, len(entries))
	}
	if rec := chiefJSON(t, op2); rec.Dir != dir || rec.Tool != "claude" {
		t.Fatalf("chief.json %+v, want dir=%q tool=claude", rec, dir)
	}
	keep := filepath.Join(dir, "keep.txt")
	if err := os.WriteFile(keep, []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r = op2.Op(t, "chief", "set", "--dir", dir); r.Exit != 0 || !strings.Contains(r.Stdout, "folder already has files; left them alone") {
		t.Fatalf("chief set existing: exit %d stdout=%q stderr=%q", r.Exit, r.Stdout, r.Stderr)
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "mine\n" {
		t.Fatalf("keep.txt: err=%v body=%q", err, b)
	}
	initWithConfig(t, op2)
	chiefAgy(t, op2)
}

// initWithConfig covers chief.json recording tool/config: a later set without --config keeps it,
// --config "" clears it, and start chief starts the tool with the configuration.
func initWithConfig(t *testing.T, op2 *fx.Node) {
	t.Helper()
	// A chief tool is one of claude, codex or pi, so the configuration goes on the node's own claude record.
	tool := "claude"
	if r := op2.Op(t, "tool", "config", "add", tool, "ubuntu"); r.Exit != 0 {
		t.Fatalf("config add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op2.Op(t, "tool", "config", "rm", tool, "ubuntu") })
	dir := filepath.Join(op2.Home, fx.Name(t, "chiefc"))
	t.Cleanup(func() { os.RemoveAll(dir) })
	read := func() string {
		r := chiefJSON(t, op2)
		return strings.TrimSpace(r.Tool + " " + r.Config)
	}
	r := op2.Op(t, "chief", "set", "--tool", tool, "--config", "ubuntu", "--dir", dir, "--json")
	if r.Exit != 0 {
		t.Fatalf("chief set --config: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Config string `json:"config"`
	}
	r.JSON(t, &doc)
	if doc.Config != "ubuntu" || read() != tool+" ubuntu" {
		t.Fatalf("init --config: json config %q, chief.json %q", doc.Config, read())
	}
	if r := op2.Op(t, "chief", "set", "--tool", tool, "--dir", dir); r.Exit != 0 || read() != tool+" ubuntu" {
		t.Fatalf("init with no --config: exit %d, chief.json %q, want the recorded configuration kept", r.Exit, read())
	}
	t.Cleanup(func() { op2.Op(t, "kill", "chief") })
	if r := op2.Op(t, "start", "chief"); r.Exit != 0 {
		t.Fatalf("start chief: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op2.WaitState(t, "chief", "idle")
	if got := chiefConfig(t, op2); got != "ubuntu" {
		t.Fatalf("chief row config %q, want ubuntu", got)
	}
	stopChief(t, op2)
	// Amended 7.5: chief.json with no configuration resumes under the tool's default.
	if r := op2.Op(t, "chief", "set", "--tool", tool, "--config", "", "--dir", dir); r.Exit != 0 || read() != tool {
		t.Fatalf("init --config \"\": exit %d, chief.json %q, want %q", r.Exit, read(), tool)
	}
	if r := op2.Op(t, "start", "chief"); r.Exit != 0 {
		t.Fatalf("start chief with no configuration in the folder: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	op2.WaitState(t, "chief", "idle")
	if got := chiefConfig(t, op2); got != "ubuntu" {
		t.Fatalf("chief row config %q after the restart, want the default ubuntu", got)
	}
}

func stopChief(t *testing.T, n *fx.Node) {
	t.Helper()
	if r := n.Op(t, "stop", "chief"); r.Exit != 0 {
		t.Fatalf("stop chief: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	n.WaitState(t, "chief", "exited")
}

// chiefConfig is the config of the chief row in ps.
func chiefConfig(t *testing.T, n *fx.Node) string {
	t.Helper()
	ls := n.Op(t, "ps", "local", "--json")
	var ps struct {
		Sessions []struct {
			Name   string `json:"name"`
			Config string `json:"config"`
		} `json:"sessions"`
	}
	ls.JSON(t, &ps)
	for _, s := range ps.Sessions {
		if s.Name == "chief" {
			return s.Config
		}
	}
	t.Fatal("the chief is not in ps")
	return ""
}

// chiefAgy covers chief set --tool agy, start chief with chief instructions, and topic new starting an agy lead.
func chiefAgy(t *testing.T, op2 *fx.Node) {
	t.Helper()
	must := func(label string, args ...string) fx.Result {
		t.Helper()
		r := op2.Op(t, args...)
		if r.Exit != 0 {
			t.Fatalf("%s: exit %d: %s%s", label, r.Exit, r.Stdout, r.Stderr)
		}
		return r
	}
	must("kill prior chief", "kill", "chief")
	must("tool add agy", "tool", "add", "local", "agy", "--path", fx.Load(t).Standin)
	t.Cleanup(func() { op2.Op(t, "tool", "rm", "local", "agy") })

	dir := filepath.Join(op2.Home, fx.Name(t, "chiefagy"))
	t.Cleanup(func() { os.RemoveAll(dir) })
	var doc struct{ Dir, Tool string }
	must("chief set agy", "chief", "set", "--tool", "agy", "--dir", dir, "--json").JSON(t, &doc)
	if doc.Dir != dir || doc.Tool != "agy" {
		t.Fatalf("chief set dir=%q tool=%q, want %q agy", doc.Dir, doc.Tool, dir)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("agy chief dir not empty: err=%v len=%d", err, len(entries))
	}

	t.Cleanup(func() { op2.Op(t, "kill", "chief") })
	must("start chief agy", "start", "chief")
	op2.WaitState(t, "chief", "idle")
	must("send chief", "send", "chief", "standin prompt-has Finding tools and projects")
	must("wait chief", "wait", "chief", "--timeout", "15s")
	if p := must("peek chief", "peek", "chief", "-n", "40"); !strings.Contains(p.Stdout, "prompt:yes") {
		t.Fatalf("agy chief missing chief instructions: %s", p.Stdout)
	}
	if h := must("help chief set", "help", "chief", "set"); !strings.Contains(h.Stdout+h.Stderr, "agy") {
		t.Fatalf("help chief set does not mention agy: %s%s", h.Stdout, h.Stderr)
	}

	var topic struct{ ID, Lead string }
	tr := must("topic new", "topic", "new", "agy lead", "--json")
	tr.JSON(t, &topic)
	if topic.ID == "" || topic.Lead == "" {
		t.Fatalf("topic new returned no id or lead: %s", tr.Stdout)
	}
	t.Cleanup(func() { op2.Op(t, "topic", "done", topic.ID) })
	var psDoc struct {
		Sessions []struct {
			Name, Tool string
			LeadOf     string `json:"lead_of"`
		}
	}
	ps := must("ps", "ps", "local", "--json")
	ps.JSON(t, &psDoc)
	for _, s := range psDoc.Sessions {
		if s.Name == topic.Lead || "local/"+s.Name == topic.Lead {
			if s.Tool != "agy" || s.LeadOf != topic.ID {
				t.Fatalf("lead %s: tool %q lead_of %q, want agy %q", topic.Lead, s.Tool, s.LeadOf, topic.ID)
			}
			return
		}
	}
	t.Fatalf("lead session %s not in ps: %s", topic.Lead, ps.Stdout)
}
