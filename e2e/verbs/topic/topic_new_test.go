// Package topic holds the verb tests of internal/cli/topic.
package topic

// verb: topic new
// owns: internal/cli/topic/topic.go, internal/session/topic_handlers.go, internal/session/topic_route.go, internal/session/topic_lead.go, internal/topic/record.go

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
	Workflow   string `json:"workflow"`

	LeadTool   string `json:"lead_tool"`
	LeadModel  string `json:"lead_model"`
	LeadEffort string `json:"lead_effort"`
}

// newTopic makes a topic on node and closes it when the test ends.
func newTopic(t *testing.T, n *fx.Node, title string) record {
	t.Helper()
	var rec record
	r := n.MustOpJSON(t, &rec, "topic", "new", title, "--json")
	if rec.ID == "" {
		t.Fatalf("no id: %s", r.Stdout)
	}
	t.Cleanup(func() { n.Op(t, "topic", "done", rec.ID) })
	return rec
}

func show(t *testing.T, n *fx.Node, id string) record {
	t.Helper()
	var rec record
	n.MustOpJSON(t, &rec, "topic", "show", id, "--json")
	return rec
}

func TestTopicNewOK(t *testing.T) {
	// Serial: changes node-wide host bindings and tool registry on shared op1.
	op1 := fx.Load(t).Node(0)
	bound := fx.Name(t, "optest-lead")
	op1.MustOpStdin(t, "optest-fake-value\n", "secret", "add", bound)
	t.Cleanup(func() {
		if r := op1.Op(t, "secret", "rm", bound, "--yes"); r.Exit != 0 {
			t.Errorf("secret rm: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
	})
	op1.MustOp(t, "container", "set", "local", "--secret", bound+"=env:OPTEST_LEAD")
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
	var got record
	rShow := op1.MustOpJSON(t, &got, "topic", "show", rec.ID, "--json")
	if got.Status != "open" || got.Lead == "" {
		t.Fatalf("show: %+v", got)
	}
	for _, k := range []string{`"lead_tool"`, `"lead_model"`, `"lead_effort"`} {
		if strings.Contains(rShow.Stdout, k) {
			t.Fatalf("no-flag topic show includes %s: %s", k, rShow.Stdout)
		}
	}
	if r := op1.MustOp(t, "logs", got.Lead, "--event", "session.secret", "--json"); !strings.Contains(r.Stdout, bound) {
		t.Fatalf("the lead's log has no session.secret line naming %s: %s%s", bound, r.Stdout, r.Stderr)
	}

	// Per-topic lead --tool, --model, and --effort persist across topic done and reopen.
	const wantTool, wantModel, wantEffort = "agy", "agy-lead-model", "high"
	op1.AddTool(t, "local", wantTool, "--path", fx.Load(t).Standin)

	var leadRec record
	op1.MustOpJSON(t, &leadRec, "topic", "new", fx.Name(t, "topic"), "--tool", wantTool, "--model", wantModel, "--effort", wantEffort, "--json")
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
		var row fx.Row
		waited := true
		defer func() {
			if waited {
				t.Logf("%s: waited 15s for ps lead %s model=%s state=%q; last=%+v", when, name, wantModel, wantState, row)
			}
		}()
		fx.Eventually(t, 15*time.Second, func() bool {
			var ok bool
			row, ok = op1.PsRow(t, strings.TrimPrefix(name, "local/"), "local")
			return ok && row.Model == wantModel && (wantState == "" || row.State == wantState)
		})
		waited = false
		if row.Tool != wantTool || row.Model != wantModel || row.Effort != wantEffort || row.Role != "lead" || row.LeadOf != leadRec.ID || (wantState != "" && row.State != wantState) {
			t.Fatalf("%s: ps lead = %+v, want state=%q tool=%s model=%s effort=%s role=lead lead_of=%s", when, row, wantState, wantTool, wantModel, wantEffort, leadRec.ID)
		}
	}

	checkLeadRecord("new")
	waitLeadPS("new", leadRec.Lead, "")
	op1.MustOp(t, "topic", "done", leadRec.ID)
	op1.MustOp(t, "topic", "reopen", leadRec.ID)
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
		var doc struct {
			Refusals []struct {
				Caller string `json:"caller"`
				Method string `json:"method"`
			} `json:"refusals"`
		}
		r = op1.MustOpJSON(t, &doc, "node", "refusals", "--json")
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
	var doc struct {
		Topics []record `json:"topics"`
	}
	n.MustOpJSON(t, &doc, "topic", "ls", "--json")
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
	s := n.MustPsRow(t, strings.TrimPrefix(name, "local/"), "local")
	return s.Agent, s.Revision
}

// peeked returns the lines of op peek for the session.
func peeked(t *testing.T, n *fx.Node, name string) []string {
	t.Helper()
	return n.PeekLines(t, name, "-n", "200")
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

// TestTopicNewAgentBrief: the PM starts with the named agent and the file as its one first message, which replaces the workflow
// line while the topic still records workflow and issue; done and reopen keep the agent
// and do not send the brief again. --project records the project name and its resolved folder, kept through done and reopen.
// evidence: the PM started on a bare "run X on #N" line and lost its role after a clear or resume; it did not know its project or folder.
func TestTopicNewAgentBrief(t *testing.T) {
	// Serial: projects.json is one file per node; parallel writers lose each other's entries.
	op1 := fx.Load(t).Node(0)
	pname, pdir := fx.Name(t, "tproj"), t.TempDir()
	op1.MustOp(t, "project", "create", pname, "--scope", "local", "--dir", pdir, "--tool", "claude")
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
	op1.MustOpJSON(t, &want, "agent", "show", agent, "--json")

	token := fx.Name(t, "brieftext")
	brief := writeBrief(t, token+"\n")
	title := fx.Name(t, "topic")
	var rec record
	op1.MustOpJSON(t, &rec, "topic", "new", title, "--agent", agent, "--brief", brief, "--project", pname, "--workflow", "dev", "--issue", "42", "--json")
	t.Cleanup(func() { op1.Op(t, "topic", "done", rec.ID) })
	checkProject(rec, "new")
	if got := show(t, op1, rec.ID); got.ID != pname+"-42" || got.Workflow != "dev" || got.Issue != 42 {
		t.Fatalf("topic show: id=%q workflow=%q issue=%d, want %s-42 dev 42", got.ID, got.Workflow, got.Issue, pname)
	}

	if a, rev := agentOf(t, op1, rec.Lead); a != agent || rev != want.Revision {
		t.Fatalf("ps agent %q revision %q, want %s %q", a, rev, agent, want.Revision)
	}
	op1.MustOp(t, "wait", rec.Lead, "--timeout", "15s")
	lines := peeked(t, op1, rec.Lead)
	if count(lines, token) == 0 {
		t.Fatalf("the brief is not in the PM's transcript: %v", lines)
	}
	if count(lines, " on #") != 0 {
		t.Fatalf("the PM got a run line besides the brief: %v", lines)
	}
	first := count(lines, token)

	op1.MustOp(t, "topic", "done", rec.ID)
	op1.MustOp(t, "topic", "reopen", rec.ID)
	checkProject(rec, "reopen")
	lead := show(t, op1, rec.ID).Lead
	if a, rev := agentOf(t, op1, lead); a != agent || rev != want.Revision {
		t.Fatalf("after reopen: ps agent %q revision %q, want %s %q", a, rev, agent, want.Revision)
	}
	if got := count(peeked(t, op1, lead), token); got != first {
		t.Fatalf("the brief shows %d times after reopen, was %d", got, first)
	}

	// A brief that opens with @<project> binds the topic to the project and drops the token from the first message.
	atTopic := func(t *testing.T, brief, want string) (record, fx.Row, []string) {
		t.Helper()
		var rec record
		op1.MustOpJSON(t, &rec, "topic", "new", fx.Name(t, "topic"), "--brief", writeBrief(t, brief+"\n"), "--json")
		t.Cleanup(func() { op1.Op(t, "topic", "done", rec.ID) })
		var lines []string
		fx.Eventually(t, 30*time.Second, func() bool { lines = peeked(t, op1, rec.Lead); return count(lines, want) > 0 })
		return rec, op1.MustPsRow(t, rec.Lead, "local"), lines
	}
	direct := fx.Name(t, "direct")
	d, row, lines := atTopic(t, "@"+pname+" "+direct, direct)
	if d.Project != pname || row.Role != "worker" || row.Project != pname || row.LeadOf != "" || count(lines, "@"+pname) != 0 {
		t.Fatalf("@%s: topic project %q, lead row %+v, want a worker of the project with the token dropped: %v", pname, d.Project, row, lines)
	}
	// The owner's send to the topic resumes its stopped worker and leaves it unbound; done stops it and reopen resumes it.
	op1.MustOp(t, "stop", d.Lead)
	op1.WaitState(t, d.Lead, "exited")
	hi := fx.Name(t, "hi")
	op1.MustOp(t, "send", "chief", "--topic", d.ID, hi)
	fx.Eventually(t, 30*time.Second, func() bool { return count(peeked(t, op1, d.Lead), "echo: "+hi) > 0 })
	if row := op1.MustPsRow(t, d.Lead, "local"); row.Topic != "" {
		t.Fatalf("the owner's send bound the worker %s to topic %q", d.Lead, row.Topic)
	}
	op1.MustOp(t, "topic", "done", d.ID)
	op1.WaitState(t, d.Lead, "exited")
	op1.MustOp(t, "topic", "reopen", d.ID)
	op1.WaitState(t, d.Lead, "idle")
	unknown := "@" + fx.Name(t, "nope") + " hello"
	if u, row, _ := atTopic(t, unknown, unknown); u.Project != "" || row.Role != "lead" {
		t.Fatalf("%s: topic project %q, lead role %q, want an unbound PM", unknown, u.Project, row.Role)
	}

	t.Run("global_project_issue", func(t *testing.T) {
		name := fx.Name(t, "global")
		op1.MustOp(t, "project", "create", name, "--scope", "global", "--git-url", "https://github.com/acme/app", "--tool", "claude", "--nodes", "op2")
		t.Cleanup(func() { op1.Op(t, "project", "rm", name) })
		newIssue := func() (rec record) {
			op1.MustOpJSON(t, &rec, "topic", "new", fx.Name(t, "topic"), "--project", name, "--issue", "2646", "--json")
			return rec
		}
		created := newIssue()
		t.Cleanup(func() { op1.Op(t, "topic", "done", created.ID) })
		wantID, ref, wantLead := name+"-2646", name+"#2646", "lead-2646-"+name
		wantLead = wantLead[:min(len(wantLead), 24)]
		if created.ID != wantID || created.Lead != wantLead {
			t.Fatalf("topic new: id=%q lead=%q, want %q %q", created.ID, created.Lead, wantID, wantLead)
		}
		var listed struct{ Topics []record }
		r := op1.MustOpJSON(t, &listed, "topic", "ls", "--json")
		if !slices.ContainsFunc(listed.Topics, func(row record) bool {
			return row.ID == created.ID && row.Project == name && row.ProjectDir == "" && row.Issue == 2646
		}) {
			t.Fatalf("topic ls has no row for topic %s with project %q, no folder: %s", created.ID, name, r.Stdout)
		}
		if got := show(t, op1, ref); got.ID != wantID {
			t.Fatalf("topic show %s: id=%q, want %q", ref, got.ID, wantID)
		}
		op1.WaitState(t, created.Lead, "idle")
		tok := fx.Name(t, "tok")
		op1.MustOp(t, "send", created.Lead, tok)
		var peekOut string
		fx.Eventually(t, 30*time.Second, func() bool {
			pr := op1.Op(t, "peek", created.Lead, "-n", "200")
			peekOut = pr.Stdout
			return pr.Exit == 0 && strings.Contains(peekOut, tok)
		})
		if wantTag := `topic="` + ref + `"`; !strings.Contains(peekOut, wantTag) {
			t.Fatalf("peek missing %s: %s", wantTag, peekOut)
		}
		if reused := newIssue(); reused.ID != wantID || reused.Lead != wantLead {
			t.Fatalf("reuse: id=%q lead=%q, want %q %q", reused.ID, reused.Lead, wantID, wantLead)
		}
		op1.MustOp(t, "topic", "done", wantID)
		if reopened := newIssue(); reopened.ID != wantID || show(t, op1, wantID).Status != "open" {
			t.Fatalf("reopen on reuse: id=%q, want %q open", reopened.ID, wantID)
		}
		if g, row, lines := atTopic(t, "@"+name+" fix #12", "fix #12"); g.Project != name || row.Role != "lead" || count(lines, "@"+name) != 0 {
			t.Fatalf("@%s: topic project %q, lead role %q, want its PM with the token dropped: %v", name, g.Project, row.Role, lines)
		}
	})
}
