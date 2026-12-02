// Package topic holds the verb tests of internal/cli/topic.
package topic

// verb: topic new
// owns: internal/cli/topic/topic.go, internal/session/topic_handlers.go, internal/session/topic_lead.go, internal/topic/record.go

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

type record struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Lead   string `json:"lead"`

	Project    string `json:"project"`
	ProjectDir string `json:"project_dir"`
	Issue      int    `json:"issue"`

	LeadTool   string `json:"lead_tool"`
	LeadModel  string `json:"lead_model"`
	LeadEffort string `json:"lead_effort"`
}

// newTopic makes a topic on node and closes it when the test ends.
func newTopic(t *testing.T, n *fx.Node, title string) record {
	t.Helper()
	r := n.Op(t, "topic", "new", title, "--json")
	if r.Exit != 0 {
		t.Fatalf("topic new: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var rec record
	r.JSON(t, &rec)
	if rec.ID == "" {
		t.Fatalf("no id: %s", r.Stdout)
	}
	t.Cleanup(func() { n.Op(t, "topic", "done", rec.ID) })
	return rec
}

func show(t *testing.T, n *fx.Node, id string) record {
	t.Helper()
	r := n.Op(t, "topic", "show", id, "--json")
	if r.Exit != 0 {
		t.Fatalf("topic show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var rec record
	r.JSON(t, &rec)
	return rec
}

func TestTopicNewOK(t *testing.T) {
	// Serial: changes node-wide host bindings and tool registry on shared op1.
	op1 := fx.Load(t).Node(0)
	bound := fx.Name(t, "optest-lead")
	if r := op1.OpStdin(t, "optest-fake-value\n", "secret", "add", bound); r.Exit != 0 {
		t.Fatalf("secret add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() {
		if r := op1.Op(t, "secret", "rm", bound, "--yes"); r.Exit != 0 {
			t.Errorf("secret rm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
	if r := op1.Op(t, "container", "set", "local", "--secret", bound+"=env:OPTEST_LEAD"); r.Exit != 0 {
		t.Fatalf("container set local: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() {
		if r := op1.Op(t, "container", "set", "local", "--no-secret", bound); r.Exit != 0 {
			t.Errorf("container set local --no-secret: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
	rec := newTopic(t, op1, fx.Name(t, "topic"))
	topicDir := filepath.Join(op1.Home, "chief", "topics", rec.ID)
	entries, err := os.ReadDir(topicDir)
	if err != nil {
		t.Fatalf("read topic dir %s: %v", topicDir, err)
	}
	if len(entries) != 0 {
		t.Fatalf("topic dir %s is not empty: %d entries (want no notes.md)", topicDir, len(entries))
	}
	rShow := op1.Op(t, "topic", "show", rec.ID, "--json")
	if rShow.Exit != 0 {
		t.Fatalf("topic show: exit %d: %s%s", rShow.Exit, rShow.Stdout, rShow.Stderr)
	}
	var got record
	rShow.JSON(t, &got)
	if got.Status != "open" || got.Lead == "" {
		t.Fatalf("show: %+v", got)
	}
	for _, k := range []string{`"lead_tool"`, `"lead_model"`, `"lead_effort"`} {
		if strings.Contains(rShow.Stdout, k) {
			t.Fatalf("no-flag topic show includes %s: %s", k, rShow.Stdout)
		}
	}
	r := op1.Op(t, "logs", got.Lead, "--event", "session.secret", "--json")
	if r.Exit != 0 || !strings.Contains(r.Stdout, bound) {
		t.Fatalf("the lead's log has no session.secret line naming %s: exit %d: %s%s", bound, r.Exit, r.Stdout, r.Stderr)
	}

	// Per-topic lead --tool, --model, and --effort persist across topic done and reopen.
	const wantTool, wantModel, wantEffort = "agy", "agy-lead-model", "high"
	if r := op1.Op(t, "tool", "add", "local", wantTool, "--path", fx.Load(t).Standin); r.Exit != 0 {
		t.Fatalf("tool add %s: exit %d: %s%s", wantTool, r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "tool", "rm", "local", wantTool) })

	r = op1.Op(t, "topic", "new", fx.Name(t, "topic"), "--tool", wantTool, "--model", wantModel, "--effort", wantEffort, "--json")
	if r.Exit != 0 {
		t.Fatalf("topic new --tool: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var leadRec record
	r.JSON(t, &leadRec)
	if leadRec.ID == "" || leadRec.Lead == "" || leadRec.LeadTool != wantTool || leadRec.LeadModel != wantModel || leadRec.LeadEffort != wantEffort {
		t.Fatalf("topic new --tool: %+v", leadRec)
	}
	t.Cleanup(func() { op1.Op(t, "topic", "done", leadRec.ID) })

	checkLeadRecord := func(when string) record {
		t.Helper()
		s := show(t, op1, leadRec.ID)
		if s.Status != "open" || s.LeadTool != wantTool || s.LeadModel != wantModel || s.LeadEffort != wantEffort {
			t.Fatalf("%s: topic show = %+v, want open %s/%s/%s", when, s, wantTool, wantModel, wantEffort)
		}
		return s
	}
	waitLeadPS := func(when, name, wantState string) {
		t.Helper()
		type psRow struct {
			Name, State, Tool, Model, Effort, Role string
			LeadOf                                 string `json:"lead_of"`
		}
		var row psRow
		waited := true
		defer func() {
			if waited {
				t.Logf("%s: waited 15s for ps lead %s model=%s state=%q; last=%+v", when, name, wantModel, wantState, row)
			}
		}()
		fx.Eventually(t, 15*time.Second, func() bool {
			pr := op1.Op(t, "ps", "local", "--json")
			if pr.Exit != 0 {
				t.Fatalf("%s: ps: exit %d: %s%s", when, pr.Exit, pr.Stdout, pr.Stderr)
			}
			var doc struct{ Sessions []psRow }
			pr.JSON(t, &doc)
			for _, s := range doc.Sessions {
				if s.Name == name || "local/"+s.Name == name || s.Name == "local/"+name {
					row = s
					return s.Model == wantModel && (wantState == "" || s.State == wantState)
				}
			}
			return false
		})
		waited = false
		if row.Tool != wantTool || row.Model != wantModel || row.Effort != wantEffort || row.Role != "lead" || row.LeadOf != leadRec.ID || (wantState != "" && row.State != wantState) {
			t.Fatalf("%s: ps lead = %+v, want state=%q tool=%s model=%s effort=%s role=lead lead_of=%s", when, row, wantState, wantTool, wantModel, wantEffort, leadRec.ID)
		}
	}

	checkLeadRecord("new")
	waitLeadPS("new", leadRec.Lead, "")
	if r := op1.Op(t, "topic", "done", leadRec.ID); r.Exit != 0 {
		t.Fatalf("topic done: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "topic", "reopen", leadRec.ID); r.Exit != 0 {
		t.Fatalf("topic reopen: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	reopened := checkLeadRecord("reopen")
	waitLeadPS("reopen", reopened.Lead, "idle")
}

// TestTopicNewFails: a worker may not make a topic; it exits 13 and makes none.
// evidence: the PM started on a bare "run X on #N" line with no role; the PM did not know its project or folder.
func TestTopicNewFails(t *testing.T) {
	t.Parallel()
	op1 := fx.Load(t).Node(0)
	w := op1.Session(t)
	t.Run("worker", func(t *testing.T) {
		title := fx.Name(t, "topic")
		r := op1.AsWorker(t, w, "topic", "new", title)
		if r.Exit != 13 {
			t.Fatalf("exit %d, want 13: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		noTopic(t, op1, title)
		r = op1.Op(t, "node", "refusals", "--json")
		if r.Exit != 0 {
			t.Fatalf("refusals: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var doc struct {
			Refusals []struct {
				Caller string `json:"caller"`
				Method string `json:"method"`
			} `json:"refusals"`
		}
		r.JSON(t, &doc)
		for _, e := range doc.Refusals {
			if strings.Contains(e.Caller, w) && e.Method == "topic.new" {
				return
			}
		}
		t.Fatalf("op node refusals lists no topic.new refusal for %s: %s", w, r.Stdout)
	})
}

// titles lists the titles of every topic on the node.
func titles(t *testing.T, n *fx.Node) []string {
	t.Helper()
	r := n.Op(t, "topic", "ls", "--json")
	if r.Exit != 0 {
		t.Fatalf("topic ls: exit %d: %s", r.Exit, r.Stderr)
	}
	var doc struct {
		Topics []record `json:"topics"`
	}
	r.JSON(t, &doc)
	var out []string
	for _, x := range doc.Topics {
		out = append(out, x.Title)
	}
	return out
}

func noTopic(t *testing.T, n *fx.Node, title string) {
	t.Helper()
	for _, x := range titles(t, n) {
		if x == title {
			t.Fatalf("a refused topic new made a topic titled %q", title)
		}
	}
}

// agentOf returns the agent and revision op ps shows for the session.
func agentOf(t *testing.T, n *fx.Node, name string) (string, string) {
	t.Helper()
	r := n.Op(t, "ps", "local", "--json")
	if r.Exit != 0 {
		t.Fatalf("ps: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct {
		Sessions []struct {
			Name     string `json:"name"`
			Agent    string `json:"agent"`
			Revision string `json:"agent_revision"`
		} `json:"sessions"`
	}
	r.JSON(t, &doc)
	for _, s := range doc.Sessions {
		if s.Name == name || "local/"+s.Name == name || s.Name == "local/"+name {
			return s.Agent, s.Revision
		}
	}
	t.Fatalf("session %s not in ps: %s", name, r.Stdout)
	return "", ""
}

// peeked returns the lines of op peek for the session.
func peeked(t *testing.T, n *fx.Node, name string) []string {
	t.Helper()
	r := n.Op(t, "peek", name, "-n", "200", "--json")
	if r.Exit != 0 {
		t.Fatalf("peek: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var doc struct{ Lines []string }
	r.JSON(t, &doc)
	return doc.Lines
}

func count(lines []string, text string) int {
	n := 0
	for _, l := range lines {
		if strings.Contains(l, text) {
			n++
		}
	}
	return n
}

func writeBrief(t *testing.T, body string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "brief.md")
	if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

// TestTopicNewAgentBrief: the PM starts with the named agent and the file as its one first message; done and reopen keep the agent
// and do not send the brief again. --project records the project name and its resolved folder, kept through done and reopen.
// evidence: the PM started on a bare "run X on #N" line and lost its role after a clear or resume; it did not know its project or folder.
func TestTopicNewAgentBrief(t *testing.T) {
	// Serial: projects.json is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	pname, pdir := fx.Name(t, "tproj"), t.TempDir()
	if r := op1.Op(t, "project", "create", pname, "--scope", "local", "--dir", pdir, "--tool", "claude"); r.Exit != 0 {
		t.Fatalf("project create: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	t.Cleanup(func() { op1.Op(t, "project", "rm", pname) })
	realDir, err := filepath.EvalSymlinks(pdir)
	if err != nil {
		t.Fatal(err)
	}
	checkProject := func(rec record, when string) {
		got := show(t, op1, rec.ID)
		if got.Project != pname || got.ProjectDir != realDir {
			t.Fatalf("%s: project %q dir %q, want %q %q", when, got.Project, got.ProjectDir, pname, realDir)
		}
	}
	agent := fx.Name(t, "ag")
	dir := filepath.Join(op1.Home, ".op", "agents", agent)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.WriteFile(filepath.Join(dir, "agent.md"), []byte("---\nformat: 1\nname: "+agent+"\ndescription: Test agent\n---\n# Test agent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var want struct{ Revision string }
	r := op1.Op(t, "agent", "show", agent, "--json")
	if r.Exit != 0 {
		t.Fatalf("agent show: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	r.JSON(t, &want)

	token := fx.Name(t, "brieftext")
	brief := writeBrief(t, token+"\n")
	title := fx.Name(t, "topic")
	r = op1.Op(t, "topic", "new", title, "--agent", agent, "--brief", brief, "--project", pname, "--json")
	if r.Exit != 0 {
		t.Fatalf("topic new: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var rec record
	r.JSON(t, &rec)
	t.Cleanup(func() { op1.Op(t, "topic", "done", rec.ID) })
	checkProject(rec, "new")

	if a, rev := agentOf(t, op1, rec.Lead); a != agent || rev != want.Revision {
		t.Fatalf("ps agent %q revision %q, want %s %q", a, rev, agent, want.Revision)
	}
	if r := op1.Op(t, "wait", rec.Lead, "--timeout", "15s"); r.Exit != 0 {
		t.Fatalf("wait for the PM's first turn: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	lines := peeked(t, op1, rec.Lead)
	if count(lines, token) == 0 {
		t.Fatalf("the brief is not in the PM's transcript: %v", lines)
	}
	if count(lines, " on #") != 0 {
		t.Fatalf("the PM got a run line besides the brief: %v", lines)
	}
	first := count(lines, token)

	if r := op1.Op(t, "topic", "done", rec.ID); r.Exit != 0 {
		t.Fatalf("topic done: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if r := op1.Op(t, "topic", "reopen", rec.ID); r.Exit != 0 {
		t.Fatalf("topic reopen: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	checkProject(rec, "reopen")
	lead := show(t, op1, rec.ID).Lead
	if a, rev := agentOf(t, op1, lead); a != agent || rev != want.Revision {
		t.Fatalf("after reopen: ps agent %q revision %q, want %s %q", a, rev, agent, want.Revision)
	}
	if got := count(peeked(t, op1, lead), token); got != first {
		t.Fatalf("the brief shows %d times after reopen, was %d", got, first)
	}

	t.Run("global_project_issue", func(t *testing.T) {
		name := fx.Name(t, "global")
		if r := op1.Op(t, "project", "create", name, "--scope", "global", "--git-url", "https://github.com/acme/app", "--tool", "claude", "--nodes", "op2"); r.Exit != 0 {
			t.Fatalf("project create: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		t.Cleanup(func() { op1.Op(t, "project", "rm", name) })
		r := op1.Op(t, "topic", "new", fx.Name(t, "topic"), "--project", name, "--issue", "2646", "--json")
		if r.Exit != 0 {
			t.Fatalf("topic new: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var created record
		r.JSON(t, &created)
		t.Cleanup(func() { op1.Op(t, "topic", "done", created.ID) })
		r = op1.Op(t, "topic", "ls", "--json")
		if r.Exit != 0 {
			t.Fatalf("topic ls: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var listed struct{ Topics []record }
		r.JSON(t, &listed)
		if !slices.ContainsFunc(listed.Topics, func(row record) bool {
			return row.ID == created.ID && row.Project == name && row.ProjectDir == "" && row.Issue == 2646
		}) {
			t.Fatalf("topic ls has no row for topic %s with project %q, no folder: %s", created.ID, name, r.Stdout)
		}
	})
}
