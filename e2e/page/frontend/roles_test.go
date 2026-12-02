// feature: C06
// cli: start

package frontend

import (
	"encoding/json"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// roleJS reads one session pane: its role, the computed glyph of its title, its tint image, background alpha, backdrop filter and
// --role-glyph, and the roles on its messages (agent bubbles, and the operator's).
const roleJS = `((id) => {
  const p = document.querySelector('#ws .pane[data-sid="' + id + '"]'), cs = getComputedStyle(p), s = cs.backgroundColor;
  const m = s.match(/\/\s*([\d.]+)/) || (s.startsWith("rgba") && s.match(/,\s*([\d.]+)\s*\)$/));
  const g = (e) => getComputedStyle(e, '::before').content;
  const roles = (q) => [...p.querySelectorAll(q)].map((e) => e.getAttribute("data-role") || "");
  return {Role: p.getAttribute("data-role") || "", Glyph: g(p.querySelector('.phead .ptitle')), Image: cs.backgroundImage,
    Alpha: m ? parseFloat(m[1]) : 1, Filter: cs.backdropFilter || "none", Background: cs.backgroundColor, Edge: cs.borderTopColor, Var: cs.getPropertyValue('--role-glyph').trim(),
    Agent: roles('.msg.agent'), Op: roles('.msg.op'), WhoGlyph: [...p.querySelectorAll('.msg[data-role] .who')].map(g)};
})`

// termJS reads what Terminal style changes on one session pane: opacity, backdrop filter, border width, the backdrop canvas's display, a worker message's gutter and both sender glyphs, and the xterm view's background.
const termJS = `((id) => {
  const p = document.querySelector('#ws .pane[data-sid="' + id + '"]'), cs = getComputedStyle(p);
  const alpha = (s) => { const m = s.match(/\/\s*([\d.]+)/) || (s.startsWith("rgba") && s.match(/,\s*([\d.]+)\s*\)$/)); return m ? parseFloat(m[1]) : 1; };
  const g = (e) => e ? getComputedStyle(e, '::before').content : "";
  const bd = document.getElementById("backdrop"), term = p.querySelector('.term'), agent = p.querySelector('.msg.agent');
  return {Style: document.documentElement.getAttribute("data-style") || "", Alpha: alpha(cs.backgroundColor), Filter: cs.backdropFilter || "none",
    Border: parseFloat(cs.borderTopWidth), Backdrop: bd ? getComputedStyle(bd).display : "absent",
    Gutter: agent ? parseFloat(getComputedStyle(agent).borderLeftWidth) : -1, AgentGlyph: g(agent && agent.querySelector('.who')),
    OpGlyph: g(p.querySelector('.msg.op .who')), TermBg: term ? getComputedStyle(term).backgroundColor : "", TermState: term ? term.getAttribute("data-term") || "" : ""};
})`

type termLook struct {
	Style, Filter, Backdrop, AgentGlyph, OpGlyph, TermBg, TermState string
	Alpha, Border, Gutter                                           float64
}

func termOf(t *testing.T, tab *page.Tab, sid string) termLook {
	t.Helper()
	var l termLook
	tab.Eval(t, "("+termJS+")("+js(sid)+")", &l)
	return l
}

type roleLook struct {
	Role, Glyph, Image, Filter, Var, Background, Edge string
	Alpha                                             float64
	Agent, Op, WhoGlyph                               []string
}

// TestRoleTints: a chief session's pane and its agent messages carry data-role chief and a worker's carry worker, each with a glyph that
// is not colour (◆, ●) and dark role surfaces with faint edges; Status and the operator's own message carry none; Glass Off keeps
// the role surface; High contrast drops the tint and keeps the glyph; the power path (op-page-prefs) keeps the surface. Phone and tablet, light, dark
// and contrast screenshots go to /t/page-artifacts/TestRoleTints.
//
// Kind: per view, the phone zooms one pane at a time. Topic new supplies a real lead; dark surfaces and edges match the reference mockup.
func TestRoleTints(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		const chief = "chief" // the fixture's chief session; a second --role start chief is refused
		worker := op1.Session(t, fx.Prefix("rw"), fx.Message("hello worker"))
		op1.WaitState(t, worker, "idle")
		host := localHost(t, op1)
		var topic struct{ ID, Lead string }
		r := op1.Op(t, "topic", "new", fx.Name(t, "role"), "--json")
		if r.Exit != 0 {
			t.Fatalf("topic new: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		r.JSON(t, &topic)
		t.Cleanup(func() { op1.Op(t, "topic", "done", topic.ID) })
		ids := map[string]string{"chief": host + "/" + chief, "worker": host + "/" + worker, "lead": host + "/" + topic.Lead}
		glyph := map[string]string{"chief": `"◆"`, "worker": `"●"`, "lead": `"▲"`} // computed content is the glyph string then a space string

		tab := v.Open(t)
		// show puts the named sessions on screen and waits for each pane to carry its role (the stamp is set at head sync).
		show := func(roles ...string) {
			t.Helper()
			var open []string
			for _, r := range roles {
				open = append(open, ids[r])
			}
			if v.IsTablet() {
				openPanes(t, tab, open...)
			} else {
				openCards(t, tab, open...)
				tab.Tap(t, `.card[data-sid="`+open[0]+`"]`)
			}
			for _, r := range roles {
				if v.IsTablet() || r == roles[0] {
					tab.WaitSel(t, `#ws .pane[data-sid="`+ids[r]+`"][data-role="`+r+`"] .phead .ptitle`)
					if r == "worker" {
						tab.WaitSel(t, `#ws .pane[data-sid="`+ids[r]+`"] .msg.op`)
					}
				}
			}
		}
		read := func(r string) roleLook {
			t.Helper()
			var l roleLook
			tab.Eval(t, "("+roleJS+")("+js(ids[r])+")", &l)
			return l
		}
		check := func(what, r string, tint bool, alpha float64) {
			t.Helper()
			l := read(r)
			if l.Role != r || !strings.HasPrefix(l.Glyph, glyph[r]) || l.Var == "" {
				t.Fatalf("%s, %s: pane role %q, title glyph %s (want %s), --role-glyph %q", what, r, l.Role, l.Glyph, glyph[r], l.Var)
			}
			if (l.Image != "none") != tint {
				t.Fatalf("%s, %s: tint image %q, want present %v", what, r, l.Image, tint)
			}
			if alpha > 0 && (l.Alpha < alpha-0.01 || l.Alpha > alpha+0.01) {
				t.Fatalf("%s, %s: pane background alpha %.3f, want %.2f", what, r, l.Alpha, alpha)
			}
			for _, a := range l.Agent {
				if a != r {
					t.Fatalf("%s, %s: agent message roles %v, want all %s", what, r, l.Agent, r)
				}
			}
			if r == "worker" && len(l.Op) == 0 {
				t.Fatalf("%s, %s: no operator message on screen", what, r)
			}
			for _, o := range l.Op {
				if o != "" {
					t.Fatalf("%s, %s: operator message carries role %q, want none", what, r, o)
				}
			}
			if r == "worker" && (len(l.WhoGlyph) == 0 || !strings.HasPrefix(l.WhoGlyph[0], glyph[r])) {
				t.Fatalf("%s, %s: message sender glyphs %v, want %s", what, r, l.WhoGlyph, glyph[r])
			}
		}

		// shot closes the Settings sheet (it covers the panes on the phone), takes the picture and opens it again.
		shot := func(name string) {
			t.Helper()
			if v.IsTablet() {
				tab.Tap(t, `#gearBtn`) // the panel has no Done button, the gear toggles it
			} else {
				tab.Tap(t, `#settingsPanel [data-panel="done"]`) // the sheet covers the gear
			}
			tab.WaitGone(t, `#settingsPanel`)
			tab.Shot(t, name)
			openSettings(t, tab)
		}

		show("chief", "worker", "lead")
		// Status carries no role (tablet shows it beside the sessions; the phone's deck has no Status pane).
		if v.IsTablet() {
			if n := tab.Count(t, `#ws .pane[data-kind="status"]:not([data-role])`); n == 0 {
				t.Fatalf("no Status pane without data-role on screen")
			}
			if n := tab.Count(t, `#ws .pane[data-kind="status"][data-role]`); n != 0 {
				t.Fatalf("%d Status panes carry data-role, want none", n)
			}
		}

		openSettings(t, tab)
		choose(t, tab, "backdrop", "matrix")
		waitState(t, tab, "running")
		choose(t, tab, "motion", "reduce")
		waitState(t, tab, "paused")
		choose(t, tab, "theme", "light")
		check("Matrix, Glass on", "chief", false, 0.69)
		shot("role-light")

		choose(t, tab, "glass", "off")
		check("Glass off", "chief", false, 1)
		choose(t, tab, "glass", "on")

		choose(t, tab, "theme", "dark")
		darkLooks := make(map[string]roleLook)
		for _, role := range []string{"chief", "lead", "worker"} {
			if !v.IsTablet() {
				show(role)
				openSettings(t, tab)
			}
			check("dark", role, false, 0.69)
			var reference struct{ Background, Edge string }
			// The reference mockup's --c and --edge, with this page's approved default alpha.
			tab.Eval(t, `((role) => {
				const colours = {chief: ['#0b1424','#6cb8ff'], lead: ['#170f25','#c79bff'], worker: ['#0b1a12','#7dffa8']}[role];
				const e = document.createElement('div');
				e.style.cssText = 'background:color-mix(in srgb,' + colours[0] + ' 69%,transparent);border:1px solid color-mix(in srgb,' + colours[1] + ' 32%,transparent)';
				document.body.appendChild(e); const cs = getComputedStyle(e);
				const result = {Background: cs.backgroundColor, Edge: cs.borderTopColor}; e.remove(); return result;
			})(`+js(role)+`)`, &reference)
			actual := read(role)
			darkLooks[role] = actual
			if actual.Background != reference.Background || actual.Edge != reference.Edge {
				t.Fatalf("%s dark pane: background %s edge %s; mockup surface %s edge %s", role, actual.Background, actual.Edge, reference.Background, reference.Edge)
			}
			t.Logf("%s computed mockup match: background %s; edge %s", role, actual.Background, actual.Edge)
			shot("role-dark-" + role)
		}
		if !v.IsTablet() {
			show("chief")
			openSettings(t, tab)
		}

		choose(t, tab, "theme", "contrast")
		check("contrast", "chief", false, 1)
		shot("role-contrast")
		choose(t, tab, "theme", "light")

		// Terminal style: panes and cards take glass under Matrix and Glass, High contrast hides the backdrop and keeps 2px borders.
		styled := func(what, r string) termLook {
			t.Helper()
			var l termLook
			tab.Eval(t, "("+termJS+")("+js(ids[r])+")", &l)
			alpha, filter := 0.69, "blur(30px)"
			if strings.Contains(what, "contrast") {
				alpha, filter = 1, "none"
			}
			if l.Style != "terminal" || l.Alpha < alpha-0.01 || l.Alpha > alpha+0.01 || l.Filter != filter {
				t.Fatalf("%s, %s: data-style %q, pane alpha %.2f, backdrop filter %q; want terminal, %.2f, %s", what, r, l.Style, l.Alpha, l.Filter, alpha, filter)
			}
			return l
		}
		choose(t, tab, "style", "terminal")
		c := styled("Terminal, Matrix, Glass on", "chief")
		if c.Backdrop == "none" {
			t.Fatalf("Terminal, Matrix, Glass on: backdrop display %q, want shown", c.Backdrop)
		}
		shot("term-light")
		choose(t, tab, "theme", "dark")
		for _, role := range []string{"chief", "lead", "worker"} {
			if !v.IsTablet() {
				show(role)
				openSettings(t, tab)
			}
			styled("Terminal, dark", role)
			actual, reference := read(role), darkLooks[role]
			if actual.Background != reference.Background || actual.Edge != reference.Edge {
				t.Fatalf("Terminal, %s: surface %s edge %s; Chat surface %s edge %s", role, actual.Background, actual.Edge, reference.Background, reference.Edge)
			}
		}
		if !v.IsTablet() {
			show("chief")
			openSettings(t, tab)
		}
		shot("term-dark")
		choose(t, tab, "theme", "contrast")
		if c := styled("Terminal, contrast", "chief"); c.Backdrop != "none" || c.Border != 2 {
			t.Fatalf("Terminal, contrast: backdrop display %q, pane border %vpx; want none, 2", c.Backdrop, c.Border)
		}
		shot("term-contrast")
		choose(t, tab, "theme", "light")
		if !v.IsTablet() {
			show("worker")
		}
		if w := styled("Terminal, Matrix, Glass on", "worker"); w.Gutter <= 0 || w.AgentGlyph != `"●"` || w.OpGlyph != `"›"` {
			t.Fatalf("Terminal, worker: message gutter %vpx, agent sender glyph %s, operator sender glyph %s; want >0, \"●\", \"›\"", w.Gutter, w.AgentGlyph, w.OpGlyph)
		}
		if !v.IsTablet() {
			openSettings(t, tab) // show() reloaded the page, which closed the sheet
		}
		choose(t, tab, "style", "chat")

		if v.IsTablet() {
			check("Matrix, Glass on", "worker", false, 0.69)
		} else {
			show("worker")
			check("Matrix, Glass on", "worker", false, 0.69)
		}

		// A terminal pane keeps its glyph and takes glass under Matrix and Glass.
		tool := "rt-" + v.Name
		keysToolMu.Lock()
		r = op1.Op(t, "tool", "add", "local", tool, "--adapter", "terminal", "--path", fx.Load(t).Standin, "--arg", "term")
		keysToolMu.Unlock()
		if r.Exit != 0 {
			t.Fatalf("tool add: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		term := fx.Name(t, "rterm")
		t.Cleanup(func() { op1.Op(t, "kill", term) })
		if r := op1.Op(t, "start", "local", tool, "--dir", t.TempDir(), "--name", term); r.Exit != 0 {
			t.Fatalf("start: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		ids["term"] = host + "/" + term
		// Not show(): a terminal's refits keep the layout from settling, and Settled would wait for it.
		open, _ := json.Marshal(ids["term"])
		key, _ := json.Marshal("[" + string(open) + "]")
		tab.Eval(t, "(localStorage.setItem('op-page-open', "+string(key)+"), true)", new(bool))
		tab.Reload(t)
		if !v.IsTablet() {
			tab.WaitSel(t, `.card[data-sid="`+ids["term"]+`"]`)
			tab.Tap(t, `.card[data-sid="`+ids["term"]+`"]`)
		}
		tab.WaitSel(t, `#ws .pane[data-sid="`+ids["term"]+`"][data-terminal="1"]`)
		if l := read("term"); l.Role != "worker" || !strings.HasPrefix(l.Glyph, `"●"`) || l.Image != "none" || l.Alpha < 0.68 || l.Alpha > 0.70 || l.Filter != "blur(30px)" {
			t.Fatalf("terminal pane: role %q, glyph %s, tint image %q, alpha %.2f, backdrop filter %q; want worker, ●, none, 0.69, blur(30px)", l.Role, l.Glyph, l.Image, l.Alpha, l.Filter)
		}

		// Terminal style leaves the xterm view alone, and the power path applies glass to its frame on load.
		seed := func(prefs string) {
			t.Helper()
			tab.Eval(t, "(localStorage.setItem('op-page-prefs', "+js(prefs)+"), true)", new(bool))
			tab.Reload(t)
			if !v.IsTablet() {
				// The cards show before a pane is zoomed: they take glass with Matrix and Glass on.
				sel := `.card[data-sid="` + ids["term"] + `"]`
				tab.WaitSel(t, sel)
				var cd struct {
					Alpha  float64
					Filter string
				}
				tab.Eval(t, `(() => { const c = getComputedStyle(document.querySelector('`+sel+`')), m = c.backgroundColor.match(/\/\s*([\d.]+)|^rgba.*,\s*([\d.]+)\s*\)$/);
					return {Alpha: m ? parseFloat(m[1] || m[2]) : 1, Filter: c.backdropFilter || "none"}; })()`, &cd)
				if strings.Contains(prefs, "terminal") && (cd.Alpha < 0.68 || cd.Alpha > 0.70 || cd.Filter != "blur(30px)") {
					t.Fatalf("seeded Terminal, Matrix: card alpha %.2f, backdrop filter %q; want 0.69, blur(30px)", cd.Alpha, cd.Filter)
				}
				tab.Tap(t, sel)
			}
			tab.WaitSel(t, `#ws .pane[data-sid="`+ids["term"]+`"][data-terminal="1"] .term[data-term="live"]`) // the background differs by state; compare at one
		}
		seed(`{"backdrop":"matrix"}`)
		chatTerm := termOf(t, tab, ids["term"])
		seed(`{"style":"terminal","backdrop":"matrix"}`)
		if l := termOf(t, tab, ids["term"]); l.Style != "terminal" || l.Alpha < 0.68 || l.Alpha > 0.70 || l.Filter != "blur(30px)" || l.TermBg != chatTerm.TermBg {
			t.Fatalf("seeded Terminal: data-style %q, pane alpha %.2f, filter %q, xterm background %q in state %q (Chat %q in %q); want terminal, 0.69, blur(30px), equal", l.Style, l.Alpha, l.Filter, l.TermBg, l.TermState, chatTerm.TermBg, chatTerm.TermState)
		}

		// Power path: the prefs set through localStorage, then a reload, keep the tint and the glass surface alpha.
		tab.Eval(t, `(localStorage.setItem('op-page-prefs', '{"style":"terminal","backdrop":"matrix","tint":0.7}'), true)`, new(bool))
		tab.Reload(t)
		show("worker")
		check("seeded tint 0.7", "worker", false, 0.65)
		for _, tc := range []struct {
			prefs, filter string
			alpha         float64
		}{
			{`{"style":"terminal","backdrop":"matrix","tint":0}`, "blur(30px)", 1},
			{`{"style":"terminal","backdrop":"matrix","tint":1.8}`, "blur(30px)", 0.10},
			{`{"style":"terminal","backdrop":"matrix","blur":10}`, "blur(10px)", 0.69},
			{`{"style":"terminal","backdrop":"matrix","glass":"off"}`, "none", 1},
		} {
			tab.Eval(t, "(localStorage.setItem('op-page-prefs', "+js(tc.prefs)+"), true)", new(bool))
			tab.Reload(t)
			show("worker")
			check("seeded "+tc.prefs, "worker", false, tc.alpha)
			if l := read("worker"); l.Filter != tc.filter {
				t.Fatalf("seeded %s: filter %q, want %q", tc.prefs, l.Filter, tc.filter)
			}
		}
	})
}
