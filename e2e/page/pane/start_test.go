// feature: B25
// cli: project create, project ls, tool ls, tool add, start, ps, secret add, secret rm, container set, logs, send, peek, node down, node up, node join, chief set, start chief, node sync

package pane

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// configTool records a pi stand-in tool with two configurations, ubuntu (the default) and anthropic, which binds a dummy secret
// by name, and removes all of it when the test ends. The record is node-wide and one file: call it once, before the views run.
func configTool(t *testing.T, n *fx.Node) (tool, secret string) {
	t.Helper()
	tool, secret = fx.Name(t, "cpi"), fx.Name(t, "csec")
	n.AddTool(t, "local", tool, "--adapter", "pi", "--path", fx.Load(t).Standin)
	n.AddSecret(t, secret, "optest-dummy-value")
	for _, c := range [][]string{{"ubuntu"}, {"anthropic", "--secret", secret + "=env:OPTEST_DUMMY_KEY"}} {
		n.MustOp(t, append([]string{"tool", "config", "add", tool}, c...)...)
	}
	return tool, secret
}

func sha(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

// sessionIn waits for op ps to list a session that works in dir (resolved: the node resolves symlinks) and kills it when the test ends.
func sessionIn(t *testing.T, n *fx.Node, dir string) fx.Row {
	t.Helper()
	want, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	var row fx.Row
	fx.Eventually(t, 30*time.Second, func() bool {
		for _, s := range n.PsRows(t, "local") {
			if s.Dir == want {
				row = s
				return true
			}
		}
		return false
	})
	t.Cleanup(func() { n.Op(t, "kill", row.Name) })
	return row
}

// sessionRow is where the page shows a session just started: the tablet lists its row (and opens its pane), and the phone opens the session's pane full screen.
func sessionRow(v *page.View, name string) string {
	if v.Touch {
		return `.pane[data-sid$="/` + name + `"]`
	}
	return `.nodes .srow[data-sid$="/` + name + `"]`
}

// openStart opens the page at the view, taps + on the node's row in the By node list and waits for the picker to be ready.
func openStart(t *testing.T, v *page.View) (*page.Tab, string) {
	t.Helper()
	tab := v.Open(t)
	tab.Tap(t, `.treesw [data-mode="node"]`)
	tab.WaitSel(t, `.nodes .nrow`)
	tab.Tap(t, `.nodes .nrow .newsess[aria-label="New session on local"]`)
	form := `form.pick[data-node="local"]`
	tab.WaitSel(t, form+`[data-state="ready"]`)
	return tab, form
}

// TestStartFolder: Or just a folder, with a folder of the test's own and the stand-in tool, starts a session in that folder with that tool;
// op ps has it and the page shows its row. The first start of each view also carries the secrets bound to the host local, with no passkey:
// two session.secret lines name them, the session holds both values (digest compare), and no value is in the log.
// The binding is node-wide: it is made once, before the views, with names only this test makes, and op secret rm drops it.
func TestStartFolder(t *testing.T) {
	cfgTool, _ := configTool(t, fx.Load(t).Node(0))
	op0 := fx.Load(t).Node(0)
	fdSec, envSec := fx.Name(t, "hfd"), fx.Name(t, "henv")
	fdVal, envVal := "optest-fd-"+fx.Name(t, "v"), "optest-env-"+fx.Name(t, "v")
	for sec, val := range map[string]string{fdSec: fdVal, envSec: envVal} {
		op0.AddSecret(t, sec, val)
	}
	op0.MustOp(t, "container", "set", "local", "--secret", fdSec, "--secret", envSec+"=env:OPTEST_PAGE_GH")
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		dir := t.TempDir()
		tab, form := openStart(t, v)

		if n := tab.Count(t, `.nodes .nrow .nodetools`); n != 0 {
			t.Fatalf("the node row has %d Tools buttons, want 0", n)
		}
		tab.Wait(t, `(s) => { const b = document.querySelector(s), nk = b.closest(".nrow").querySelector(".nk"); if (!nk) return false; const d = b.getBoundingClientRect().left - nk.getBoundingClientRect().right; return d >= 0 && d <= 12; }`,
			`.nodes .nrow .newsess[aria-label="New session on local"]`)

		tab.Tap(t, form+` button.tool[data-tool="claude"]`)
		tab.Fill(t, form+` input[name="dir"]`, dir)
		tab.Tap(t, form+` button[type="submit"]`)

		row := sessionIn(t, op1, dir)
		if row.Tool != "claude" {
			t.Fatalf("ps: session %s runs tool %q, want claude", row.Name, row.Tool)
		}
		tab.WaitSel(t, sessionRow(v, row.Name))
		tab.Wait(t, "(s) => !document.querySelector(s)", `form.pick`)

		// Criteria 1 to 3: the host bindings arrive through the page start, each logged once by name, and no value is logged.
		op1.WaitState(t, row.Name, "idle")
		var doc struct{ Lines []json.RawMessage }
		lg := op1.MustOpJSON(t, &doc, "logs", row.Name, "--event", "session.secret", "--json")
		if len(doc.Lines) != 2 {
			t.Fatalf("session %s has %d session.secret lines, want 2: %s", row.Name, len(doc.Lines), lg.Stdout)
		}
		for _, name := range []string{fdSec, envSec} {
			n := 0
			for _, l := range doc.Lines {
				if strings.Contains(string(l), name) {
					n++
				}
			}
			if n != 1 {
				t.Fatalf("session %s has %d session.secret lines naming %s, want 1: %s", row.Name, n, name, lg.Stdout)
			}
		}
		if all := op1.Op(t, "logs", row.Name, "--json"); strings.Contains(all.Stdout, fdVal) || strings.Contains(all.Stdout, envVal) {
			t.Fatalf("the log of %s holds a secret value", row.Name)
		}
		for _, c := range []struct{ msg, want string }{
			{"standin token-digest", "fd:" + sha(fdVal)},
			{"standin env-digest OPTEST_PAGE_GH", "env:OPTEST_PAGE_GH:" + sha(envVal)},
		} {
			op1.MustOp(t, "send", row.Name, c.msg)
			op1.WaitState(t, row.Name, "idle")
			if p := op1.MustOp(t, "peek", row.Name, "-n", "20"); !strings.Contains(p.Stdout, c.want) {
				t.Fatalf("session %s does not hold the bound value (%s digest compare)", row.Name, c.msg)
			}
		}

		// Criteria 8.2 and 8.4: a tool with configurations shows one choice each with the default preselected; the choice is what starts
		// and what ps reports, and the session shows as <tool> · <config>.
		cdir := t.TempDir()
		tab, form = openStart(t, v)
		tab.Tap(t, form+` button.tool[data-tool="`+cfgTool+`"]`)
		cfgs := form + ` .cfgs`
		tab.Wait(t, `(s) => document.querySelector(s).querySelector('[data-config="ubuntu"]').getAttribute("aria-pressed") === "true"`, cfgs)
		tab.Wait(t, `(s) => document.querySelector(s).querySelector('[data-config="anthropic"]').getAttribute("aria-pressed") === "false"`, cfgs)
		tab.Tap(t, cfgs+` [data-config="anthropic"]`)
		tab.Wait(t, `(s) => document.querySelector(s).querySelector('[data-config="anthropic"]').getAttribute("aria-pressed") === "true"`, cfgs)
		tab.Fill(t, form+` input[name="dir"]`, cdir)
		tab.Tap(t, form+` button[type="submit"]`)
		crow := sessionIn(t, op1, cdir)
		if crow.Tool != cfgTool || crow.Config != "anthropic" {
			t.Fatalf("ps: session %s has tool %q config %q, want %s and anthropic", crow.Name, crow.Tool, crow.Config, cfgTool)
		}
		tab.WaitSel(t, sessionRow(v, crow.Name))
		if !v.Touch {
			tab.Wait(t, `([s, want]) => document.querySelector(s + " .stool").textContent === want`,
				[]any{sessionRow(v, crow.Name), cfgTool + " · anthropic"})
		}
	})
}

func TestStartProject(t *testing.T) {
	op1 := fx.Load(t).Node(0)
	// the tool record is node-wide and one file: add it once here, before the two views run
	toolDir := t.TempDir()
	tool := fx.Name(t, "tdir")
	op1.AddTool(t, "local", tool, "--adapter", "claude", "--path", fx.Bin("claude"), "--dir", toolDir)
	// likewise projects.json: one project per view, made one after the other
	type made struct{ name, dir string }
	projects := map[string]made{}
	for _, v := range page.AllViews() {
		m := made{fx.Name(t, "proj"), t.TempDir()}
		op1.MustOp(t, "project", "create", m.name, "--scope", "local", "--dir", m.dir, "--tool", "claude")
		t.Cleanup(func() { op1.Op(t, "project", "rm", m.name) })
		op1.MustOp(t, "project", "set", m.name, "--hosts", "local")
		projects[v.Name] = m
	}

	page.Views(t, func(t *testing.T, v *page.View) {
		proj, dir := projects[v.Name].name, projects[v.Name].dir
		tab, form := openStart(t, v)
		card := form + ` button.proj[data-project="` + proj + `"]`
		tab.WaitSel(t, card)

		// the tool chip fills the folder field with the tool's own folder
		tab.Tap(t, form+` button.tool[data-tool="`+tool+`"]`)
		tab.Wait(t, `([f, want]) => document.querySelector(f + ' input[name="dir"]').value === want`, []any{form, toolDir})

		tab.Tap(t, card)
		tab.Wait(t, `(s) => document.querySelector(s).getAttribute("aria-pressed") === "true"`, card)
		tab.Tap(t, form+` button[type="submit"]`)

		row := sessionIn(t, op1, dir)
		if row.Project != proj || row.Tool != "claude" {
			t.Fatalf("ps: session %s has project %q tool %q, want %s and claude", row.Name, row.Project, row.Tool, proj)
		}
		var ls struct {
			Projects []struct{ Name, Dir, Tool string }
		}
		op1.MustOpJSON(t, &ls, "project", "ls", "--json")
		found := false
		for _, p := range ls.Projects {
			if p.Name == proj {
				found = true
				if p.Dir != row.Dir || p.Tool != row.Tool {
					t.Fatalf("project ls has %s at %s with %s, ps has the session at %s with %s", proj, p.Dir, p.Tool, row.Dir, row.Tool)
				}
			}
		}
		if !found {
			t.Fatalf("project ls does not list %s", proj)
		}
		tab.WaitSel(t, sessionRow(v, row.Name))
	})
}

// TestStartProjectOnPeer: a project made on this node is a card in the + dialog of a peer; Start there starts a session on the peer in the
// project's folder with the project's tool.
func TestStartProjectOnPeer(t *testing.T) {
	f := fx.Load(t)
	op1, op2, op3 := f.Node(0), f.Node(1), f.Node(2)
	// projects.json is one file on op1: one project per view, made one after the other
	type made struct{ name, dir, rootOnly, otherAllowed, nodeScoped, selfScoped string }
	projects := map[string]made{}
	for _, v := range page.AllViews() {
		// The checkout at op2's ~/op/<name> has origin = url, so the peer uses it as it is and clones nothing.
		const url = "https://github.com/acme/app"
		pname := fx.Name(t, "pp")
		dir := filepath.Join(op2.Home, "op", pname)
		src, _ := fx.GitRepo(t, true)
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(src, dir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		cfg, err := os.OpenFile(filepath.Join(dir, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.WriteString("[remote \"origin\"]\n\turl = " + url + "\n"); err != nil {
			t.Fatal(err)
		}
		cfg.Close()
		m := made{pname, dir, fx.Name(t, "ppr"), fx.Name(t, "ppo"), fx.Name(t, "ppn"), fx.Name(t, "pps")}
		op1.MustOp(t, "project", "create", m.rootOnly, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude")
		t.Cleanup(func() { op1.Op(t, "project", "rm", m.rootOnly) })
		op1.MustOp(t, "project", "create", m.name, "--scope", "global", "--tool", "claude", "--git-url", url, "--nodes", op1.Name+","+op2.Name)
		t.Cleanup(func() { op1.Op(t, "project", "rm", m.name) })
		op1.MustOp(t, "project", "create", m.otherAllowed, "--scope", "global", "--tool", "claude", "--git-url", url, "--nodes", op3.Name)
		t.Cleanup(func() { op1.Op(t, "project", "rm", m.otherAllowed) })
		op1.MustOp(t, "project", "set", m.otherAllowed, "--hosts", op3.Name)
		for _, sc := range []struct{ name, node string }{{m.nodeScoped, op2.Name}, {m.selfScoped, op1.Name}} {
			op1.MustOp(t, "project", "create", sc.name, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude", "--node", sc.node)
			t.Cleanup(func() { op1.Op(t, "project", "rm", sc.name) })
		}
		projects[v.Name] = m
	}

	page.Views(t, func(t *testing.T, v *page.View) {
		m := projects[v.Name]
		tab, form := openPickerOn(t, v, op2.Name)
		card := form + ` button.proj[data-project="` + m.name + `"]`
		tab.WaitSel(t, card)
		tab.WaitSel(t, form+` button.proj[data-project="`+m.nodeScoped+`"]`)
		for _, hide := range []string{m.rootOnly, m.otherAllowed, m.selfScoped} {
			if n := tab.Count(t, form+` button.proj[data-project="`+hide+`"]`); n != 0 {
				t.Fatalf("the %s picker lists project %s", op2.Name, hide)
			}
		}
		tab.Tap(t, card)
		tab.Wait(t, `(s) => document.querySelector(s).getAttribute("aria-pressed") === "true"`, card)
		tab.Tap(t, form+` button[type="submit"]`)

		row := sessionIn(t, op2, m.dir)
		if row.Tool != "claude" {
			t.Fatalf("op ps on %s: session %s runs tool %q, want claude", op2.Name, row.Name, row.Tool)
		}
		op2.WaitState(t, row.Name, "idle")

		ltab, lform := openPickerOn(t, v, "local")
		ltab.WaitSel(t, lform+` button.proj[data-project="`+m.name+`"]`)
		ltab.WaitSel(t, lform+` button.proj[data-project="`+m.rootOnly+`"]`)
		ltab.WaitSel(t, lform+` button.proj[data-project="`+m.selfScoped+`"]`)
		for _, hide := range []string{m.otherAllowed, m.nodeScoped} {
			if n := ltab.Count(t, lform+` button.proj[data-project="`+hide+`"]`); n != 0 {
				t.Fatalf("the local picker lists project %s", hide)
			}
		}
	})
}

func TestStartProjectOnPinnedPeer(t *testing.T) {
	f := fx.Load(t)
	chief := f.StartNode(t, "ppc", fx.NoJoin())
	chief.MustOp(t, "node", "down")
	chief.MustOp(t, "node", "up", "--page")
	peer, netDir := f.StartNode(t, "ppp", fx.NoJoin(), fx.NoTool()), t.TempDir()
	chief.MustOp(t, "node", "join", "--loop", netDir, "--name", chief.Name, "--tag", "tag:op-chief")
	peer.MustOp(t, "node", "join", "--loop", netDir, "--name", peer.Name, "--tag", "tag:op")
	chief.MustOp(t, "node", "add", peer.Name)
	chief.MustOp(t, "node", "set", peer.Name, "--isolation", "host", "--offers", "container=docker")
	chief.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(chief.Home, "chief"))
	chief.MustOp(t, "start", "chief")
	sec, val := fx.Name(t, "ppsec"), "optest-fake-"+fx.Name(t, "v")
	chief.AddSecret(t, sec, val)
	type made struct{ name, dir string }
	projects := map[string]made{}
	for _, v := range page.AllViews() {
		m := made{fx.Name(t, "ppp"), t.TempDir()}
		chief.MustOp(t, "project", "create", m.name, "--scope", "local", "--node", peer.Name, "--dir", m.dir, "--tool", "claude", "--secret", sec+"=env:OPTEST_PP_VAR")
		projects[v.Name] = m
	}
	chief.MustOp(t, "node", "sync", peer.Name)
	fx.Eventually(t, 30*time.Second, func() bool {
		r := peer.Op(t, "project", "ls", "--json")
		return r.Exit == 0 && strings.Contains(r.Stdout, `"`+projects["phone"].name+`"`) && strings.Contains(r.Stdout, `"`+projects["tablet"].name+`"`)
	})
	page.Views(t, func(t *testing.T, v *page.View) {
		m := projects[v.Name]
		tab := v.OpenURL(t, chief.PageURL(t))
		tab.WaitSel(t, "#ws")
		tab.Tap(t, `.treesw [data-mode="node"]`)
		btn := `.nodes .nrow .newsess[aria-label="New session on ` + peer.Name + `"]`
		tab.WaitSel(t, btn)
		tab.Tap(t, btn)
		form := `form.pick[data-node="` + peer.Name + `"]`
		tab.WaitSel(t, form+`[data-state="ready"]`)
		card := form + ` button.proj[data-project="` + m.name + `"]`
		tab.WaitSel(t, card)
		tab.Tap(t, card)
		tab.Wait(t, `(s) => document.querySelector(s).getAttribute("aria-pressed") === "true"`, card)
		tab.Tap(t, form+` button[type="submit"]`)
		row := sessionIn(t, peer, m.dir)
		peer.WaitState(t, row.Name, "idle")
		chief.MustOp(t, "send", peer.Name+"/"+row.Name, "standin env-digest OPTEST_PP_VAR")
		peer.WaitState(t, row.Name, "idle")
		if p := chief.MustOp(t, "peek", peer.Name+"/"+row.Name, "-n", "40"); !strings.Contains(p.Stdout, "env:OPTEST_PP_VAR:"+sha(val)) {
			t.Fatalf("session %s on %s does not hold the bound secret: %s", row.Name, peer.Name, p.Stdout)
		}
	})
}
