// feature: B22
// cli: send, peek, wait, tool add, tool rm, start, stop, resume, kill

package pane

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

func hasLine(lines []string, want string) bool {
	for _, l := range lines {
		if l == want {
			return true
		}
	}
	return false
}

// TestTranscriptFolds: a turn with a reminder line, two tool calls and a skill load shows the calls behind one fold row (collapsed), a tap on
// the row lists the calls, each call's line is the line op peek gives for it and its detail holds the command and the result the harness
// journalled; the skill is one folded row whose tap shows the text op peek shows, and the reminder is a feed fold that opens to its text.
func TestTranscriptFolds(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")

		use := func(id, tool, in string) string {
			return fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":%q,"input":%s}]}}`, id, tool, in)
		}
		res := func(id, out string) string {
			return fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":%q}]}}`, id, out)
		}
		worker := op1.Name + "/claude-412"
		wrap := func(tag, attrs, body string) string {
			return fmt.Sprintf(`{"type":"user","message":{"role":"user","content":[{"type":"text","text":%q}]}}`,
				"<"+tag+"-a1b2c3 "+attrs+">\nFrom the sender.\n"+body+"\n</"+tag+"-a1b2c3>")
		}
		skill := "Base directory for this skill: /skills/fold-skill\nskill line a\nskill line b"
		journal := []string{
			`{"type":"user","message":{"role":"user","content":[{"type":"text","text":"<system-reminder>feed note one</system-reminder>"}]}}`,
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"claude prose one"}]}}`,
			use("tu-1", "Bash", `{"command":"echo fold-one"}`), res("tu-1", "out-one"),
			use("tu-2", "Read", `{"file_path":"/tmp/fold-two"}`), res("tu-2", "out-two"),
			use("tu-3", "Bash", `{"command":"echo run-three"}`), res("tu-3", "out-three"),
			`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"claude prose two"}]}}`,
			use("toolu_1", "Bash", `{"command":"echo live-call"}`), res("toolu_1", "claude tool out"),
			wrap("op-notice", `from="op" role="monitor" node="local"`, "notice: finished"),
			wrap("op-message", `from="`+worker+`" role="worker" node="local"`, "worker says hi"),
			wrap("op-message", `from="local/claude-413" role="worker"`, "slim says hi"),
			fmt.Sprintf(`{"type":"user","isMeta":true,"message":{"role":"user","content":[{"type":"text","text":%q}]}}`, skill),
		}
		dir := t.TempDir()
		path, cpath, rpath := filepath.Join(dir, "journal"), filepath.Join(dir, "commit"), filepath.Join(dir, "run")
		if err := os.WriteFile(cpath, []byte(strings.Join(journal[:2], "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rpath, []byte(strings.Join(journal[2:8], "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Join(journal[8:], "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		mkFifo := func(label string) (string, func()) {
			p := fx.MkFIFO(t, "", label)
			return p, func() {
				if f, err := os.OpenFile(p, os.O_WRONLY, 0); err == nil {
					f.Close()
				}
			}
		}
		delta := func(s string) string {
			return fmt.Sprintf(`{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}}`+"\n", s)
		}
		spath := path + "-stream"
		if err := os.WriteFile(spath, []byte(delta("claude prose ")+delta("one")), 0o644); err != nil {
			t.Fatal(err)
		}
		sfifo, releaseStream := mkFifo("claude-stream")
		kfifo, releaseCommit := mkFifo("claude-commit")
		rfifo, releaseRun := mkFifo("claude-run")
		cfifo, releaseClaude := mkFifo("claude-hold")
		op1.MustOp(t, "send", name, "standin journal "+spath+"\nstandin hold "+sfifo+"\nstandin journal "+cpath+"\nstandin hold "+kfifo+"\nstandin journal "+rpath+"\nstandin hold "+rfifo+"\nstandin journal "+path+"\nstandin hold "+cfifo)
		op1.WaitState(t, name, "busy")
		tab, pane := v.OpenPane(t, op1, name)
		checkClaudeOrder := func() {
			tab.Wait(t, `(a) => { const els=[...document.querySelectorAll(a.s)], i1=els.findIndex(e=>e.matches(".msg.agent")&&e.textContent.includes(a.p1)), ifold=els.findIndex((e,i)=>i>i1&&e.matches(".foldrow")&&e.textContent.includes(a.fold)), i2=els.findIndex((e,i)=>i>ifold&&e.matches(".msg.agent")&&e.textContent.includes(a.p2)); return i1>=0&&ifold>i1&&i2>ifold }`,
				map[string]string{"s": pane + " .log .msg.agent, " + pane + " .log .toolfold > .foldrow", "p1": "claude prose one", "fold": "3 tool calls · Bash, Read", "p2": "claude prose two"})
		}
		tab.Wait(t, `(s) => !!document.querySelector(s)?.textContent.includes("working")`, pane+" .log")
		tab.Wait(t, `(s) => !!document.querySelector(s)?.textContent.includes("claude prose one")`, pane+" .log .msg.agent.streaming")
		proseOnce := `(s) => document.querySelectorAll(s+" .msg.agent.streaming").length===0 && [...document.querySelectorAll(s+" .msg.agent")].filter(e=>e.textContent.includes("claude prose one")).length===1`
		releaseStream()
		tab.Wait(t, proseOnce, pane+" .log")
		releaseCommit()
		// Active trailing tool run while busy: single collapsed row with running summary, zero call cards below; tap expands and collapses.
		activeFold := pane + ` .toolfold[data-active="1"]`
		activeRow := activeFold + " > .foldrow"
		tab.WaitText(t, activeRow, "3 tool calls · running Bash: echo run-three…")
		tab.Wait(t, `(s) => { const f=document.querySelector(s), r=f?.querySelector(":scope > .foldrow"), cs=r&&getComputedStyle(r); return !!r && r.getAttribute("aria-expanded")==="false" && cs.whiteSpace==="nowrap" && cs.textOverflow==="ellipsis" }`, activeFold)
		if n := tab.Count(t, activeFold+" .callline"); n != 0 {
			t.Fatalf("active collapsed fold shows %d calls before a tap", n)
		}
		tab.Tap(t, activeRow)
		tab.Wait(t, `(s) => document.querySelector(s+" > .foldrow")?.getAttribute("aria-expanded")==="true" && document.querySelectorAll(s+" .callline").length===3`, activeFold)
		tab.Tap(t, activeRow)
		tab.Wait(t, `(s) => document.querySelector(s+" > .foldrow")?.getAttribute("aria-expanded")==="false" && document.querySelectorAll(s+" .callline").length===0`, activeFold)
		releaseRun()
		underCall := `(a) => { const l=document.querySelector(a.log); return !!l && l.textContent.includes("working") && [...l.querySelectorAll(".callline")].some(c => c.textContent.includes(a.call) && !c.closest(".toolfold") && !!c.closest(".callwrap")?.querySelector(".callresult")?.textContent.includes(a.res)) }`
		tab.Wait(t, underCall, map[string]string{"log": pane + " .log", "call": "echo live-call", "res": "claude tool out"})
		tab.Wait(t, `(s) => { const f=document.querySelector(s); return !!f && f.dataset.active==="0" && f.querySelectorAll(".callline").length===0 }`, pane+" .toolfold")
		checkClaudeOrder()
		releaseClaude()
		var lines []string
		fx.Eventually(t, 30*time.Second, func() bool {
			lines = op1.PeekLines(t, name, "-n", "1000")
			return hasLine(lines, "> skill line b")
		})
		op1.WaitState(t, name, "idle")
		// the page has drawn the end of the turn (both status idle and the final echo reply): a pinned log that still reflows can move the row under a tap
		sk := pane + " .skillwrap"
		tab.WaitText(t, sk+" .skillrow", "skill · fold-skill")
		tab.Wait(t, `(s) => { const l=document.querySelector(s); return !!l && !l.textContent.includes("working") && l.textContent.includes("echo: standin journal") }`, pane+" .log")

		// the tool run: collapsed, then listed
		fold := pane + " .toolfold"
		tab.WaitSel(t, fold)
		row := fold + " > .foldrow"
		tab.WaitText(t, row, "3 tool calls · Bash, Read")
		if n := tab.Count(t, fold+" .callline"); n != 0 {
			t.Fatalf("the fold shows %d calls before a tap", n)
		}
		tab.Tap(t, row)
		tab.Wait(t, `(s) => document.querySelectorAll(s).length === 3`, fold+" .callline")
		for i, want := range []struct{ line, in, out string }{
			{"Bash: echo fold-one", "echo fold-one", "out-one"},
			{"Read: /tmp/fold-two", "/tmp/fold-two", "out-two"},
			{"Bash: echo run-three", "echo run-three", "out-three"},
		} {
			if !hasLine(lines, want.line) {
				t.Fatalf("op peek holds no line %q: %q", want.line, lines)
			}
			call := fmt.Sprintf("%s .callwrap:nth-of-type(%d)", fold, i+1)
			tab.WaitText(t, call+" .callline", want.line)
			if got := tab.Text(t, call+" .callline"); got != want.line {
				t.Fatalf("call %d line %q, peek says %q", i+1, got, want.line)
			}
			tab.Tap(t, call+" .callline")
			tab.WaitSel(t, call+" .callpre")
			tab.Wait(t, `(a) => { const p=document.querySelectorAll(a[0]); return p.length===2 && p[0].textContent.includes(a[1]) && p[1].textContent===a[2] }`,
				[]string{call + " .callpre", want.in, want.out})
		}

		// the skill: one folded row, the text as sent behind a tap
		if got := tab.Text(t, sk+" .skilltext"); got != "" {
			t.Fatalf("the skill text shows before a tap: %q", got)
		}
		tab.Tap(t, sk+" .skillrow")
		var want []string
		for _, l := range lines {
			if strings.HasPrefix(l, "> Base directory for this skill: ") || (len(want) > 0 && strings.HasPrefix(l, "> skill line")) {
				want = append(want, strings.TrimPrefix(l, "> "))
			}
		}
		tab.WaitText(t, sk+" .skilltext", strings.Join(want, "\n"))
		if len(want) != 3 {
			t.Fatalf("op peek holds %d skill lines, want 3: %q", len(want), lines)
		}

		// the feed fold: the reminder is one row, opened by a tap
		if !hasLine(lines, "> <system-reminder>feed note one</system-reminder>") {
			t.Fatalf("op peek holds no reminder line: %q", lines)
		}
		ff := pane + ` .feedfold[data-kind="reminder"]`
		tab.WaitText(t, ff+" .foldrow", "reminder · feed note one")
		if n := tab.Count(t, ff+" .feedbody *"); n != 0 {
			t.Fatalf("the feed fold is open before a tap (%d nodes)", n)
		}
		tab.Tap(t, ff+" .foldrow")
		tab.WaitText(t, ff+" .feedbody", "<system-reminder>feed note one</system-reminder>")

		// an op notice and a worker message: folded inbound rows labelled by sender; the owner's line stays "you"
		in := pane + ` .feedfold[data-kind="inbound"]`
		for _, w := range []struct{ row, who, body string }{
			{"op · notice: finished", "op", "notice: finished"},
			{worker + " · worker says hi", worker, "worker says hi"},
			{op1.Name + "/claude-413 · slim says hi", op1.Name + "/claude-413", "slim says hi"},
		} {
			tab.Wait(t, `(a) => [...document.querySelectorAll(a.s+" .foldrow")].some(r => r.textContent.includes(a.t))`,
				map[string]string{"s": in, "t": w.row})
			tab.Eval(t, `(() => { const f=[...document.querySelectorAll(`+page.JS(in)+`)].find(x => x.querySelector(".foldrow").textContent.includes(`+page.JS(w.row)+`)); f.querySelector(".foldrow").click(); return true })()`, new(bool))
			tab.Wait(t, `(a) => [...document.querySelectorAll(a.s)].some(f => f.querySelector(".foldrow").textContent.includes(a.t) && f.querySelector(".feedbody .who") && f.querySelector(".feedbody .who").textContent.startsWith(a.w) && f.querySelector(".feedbody").textContent.includes(a.b))`,
				map[string]string{"s": in, "t": w.row, "w": w.who, "b": w.body})
		}
		// claude top-level assistant prose still brackets the tool fold after turn end
		checkClaudeOrder()
		tab.Wait(t, `(s) => { const w=document.querySelector(s); return !!w && w.textContent.startsWith("you") }`, pane+" .msg.op .who")
		tab.Close()
		ftab, fpane := v.OpenPane(t, op1, name)
		ftab.Wait(t, proseOnce, fpane+" .log")
		ftab.Close()

		tool, agyName := fx.Name(t, "agy"), fx.Name(t, "agys")
		op1.AddTool(t, "local", tool, "--adapter", "agy", "--path", fx.Load(t).Standin)
		op1.MustOp(t, "start", "local", tool, "--dir", t.TempDir(), "--name", agyName)
		t.Cleanup(func() { op1.Op(t, "kill", agyName) })
		op1.WaitState(t, agyName, "idle")
		atab, apane := v.OpenPane(t, op1, agyName)
		agyDir := t.TempDir()
		writeAgyJ := func(label string, lines ...string) string {
			p := filepath.Join(agyDir, label)
			if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			return p
		}
		agyTool := func(idx int, cmd string) string {
			return fmt.Sprintf(`{"event":"step_update","step_update":{"step_index":%d,"state":"ACTIVE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":%q}}}}`+"\n"+
				`{"event":"step_update","step_update":{"step_index":%d,"state":"DONE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":%q},"output":"ok"}}}`, idx, cmd, idx, cmd)
		}
		aj1 := writeAgyJ("agy1", `{"event":"step_update","step_update":{"step_index":10,"state":"ACTIVE","step_type":"agent_response","text_delta":"agy prose "}}`)
		aj2 := writeAgyJ("agy2", `{"event":"step_update","step_update":{"step_index":10,"state":"ACTIVE","step_type":"agent_response","text_delta":"one"}}`)
		aj3 := writeAgyJ("agy3",
			`{"event":"step_update","step_update":{"step_index":10,"state":"DONE","step_type":"agent_response"}}`,
			agyTool(11, "echo a1"), agyTool(12, "echo a2"),
			`{"event":"step_update","step_update":{"step_index":13,"state":"ACTIVE","step_type":"agent_response","text_delta":"agy prose two"}}`,
			`{"event":"step_update","step_update":{"step_index":13,"state":"DONE","step_type":"agent_response"}}`,
			agyTool(14, "echo a3"),
			`{"event":"step_update","step_update":{"step_index":15,"state":"ACTIVE","step_type":"subagent","tool_info":{"name":"invoke_subagent","parameters":{"Subagents":[{"TypeName":"researcher","Prompt":"read x"}]}}}}`,
		)
		aj4 := writeAgyJ("agy4", `{"event":"step_update","step_update":{"step_index":15,"state":"DONE","step_type":"subagent","tool_info":{"name":"invoke_subagent","output":"sub done"}}}`)
		af1, relA1 := mkFifo("agy-f1")
		af2, relA2 := mkFifo("agy-f2")
		af3, relA3 := mkFifo("agy-f3")
		op1.MustOp(t, "send", agyName, fmt.Sprintf("agy final\nstandin journal %s\nstandin hold %s\nstandin journal %s\nstandin hold %s\nstandin journal %s\nstandin hold %s\nstandin journal %s", aj1, af1, aj2, af2, aj3, af3, aj4))
		op1.WaitState(t, agyName, "busy")

		// Live streaming before DONE: first text_delta renders in .msg.agent.streaming while working; second updates the same DOM node in place.
		streamSel := apane + " .log .msg.agent.streaming"
		atab.Wait(t, `(a) => { const log=document.querySelector(a.log), st=document.querySelector(a.st); return !!log && log.textContent.includes("working") && !!st && st.textContent.includes(a.want) }`,
			map[string]string{"log": apane + " .log", "st": streamSel, "want": "agy prose"})
		var streamMarked bool
		atab.Eval(t, `(() => { document.querySelector(`+page.JS(streamSel)+`)._mark = "stream"; return true })()`, &streamMarked)
		relA1()
		atab.Wait(t, `(a) => { const log=document.querySelector(a.log), st=document.querySelector(a.st); return !!log && log.textContent.includes("working") && !!st && st.textContent.includes(a.want) }`,
			map[string]string{"log": apane + " .log", "st": streamSel, "want": "agy prose one"})
		var streamIntact bool
		atab.Eval(t, `(() => { const st=document.querySelector(`+page.JS(streamSel)+`); return !!st && st._mark === "stream" && st.isConnected })()`, &streamIntact)
		if !streamIntact {
			t.Fatal("streaming agy DOM node was replaced on text_delta update")
		}

		// Mid-stream reload (after: 0) shows the buffered in-flight text while still busy.
		rtab, rpane := v.OpenPane(t, op1, agyName)
		rtab.Wait(t, `(a) => { const log=document.querySelector(a.log), st=document.querySelector(a.st); return !!log && log.textContent.includes("working") && !!st && st.textContent.includes(a.want) }`,
			map[string]string{"log": rpane + " .log", "st": rpane + " .log .msg.agent.streaming", "want": "agy prose one"})
		rtab.Close()

		// DONE commits the streamed prose cleanly with no duplicate and no leftover .msg.agent.streaming.
		relA2()
		agySel := apane + " .log .msg.agent, " + apane + " .log .toolfold > .foldrow, " + apane + " .log .callline, " + apane + " .log .tool"
		atab.Wait(t, `(a) => { const log=document.querySelector(a.log); if(!log||!log.textContent.includes("working")) return false; if(document.querySelectorAll(a.st).length!==0) return false; const els=[...document.querySelectorAll(a.s)], i1=els.findIndex(e=>e.matches(".msg.agent")&&e.textContent.includes(a.p1)), i2=els.findIndex((e,i)=>i>i1&&e.matches(".foldrow")&&e.textContent.includes(a.fold)), i3=els.findIndex((e,i)=>i>i2&&e.matches(".msg.agent")&&e.textContent.includes(a.p2)), i4=els.findIndex((e,i)=>i>i3&&!e.matches(".msg.agent")&&e.textContent.includes(a.t3)); return i1>=0&&i2>i1&&i3>i2&&i4>i3 }`,
			map[string]string{"log": apane + " .log", "st": streamSel, "s": agySel, "p1": "agy prose one", "fold": "2 tool calls · bash", "p2": "agy prose two", "t3": "bash"})
		var proseOneCount int
		atab.Eval(t, `[...document.querySelectorAll(`+page.JS(apane+" .log .msg.agent")+`)].filter(e => e.textContent.includes("agy prose one")).length`, &proseOneCount)
		if proseOneCount != 1 {
			t.Fatalf("committed agy prose one rendered %d times, want 1", proseOneCount)
		}
		atab.Wait(t, underCall, map[string]string{"log": apane + " .log", "call": "echo a3", "res": "ok"})
		// An agy subagent step is its own panel with its type, running while open.
		agySub := apane + ` .log .subagent[data-pid$="step-15"]`
		atab.Wait(t, `(s) => { const e=document.querySelector(s), h=e?.querySelector(":scope > .subhead"); return !!h && !e.closest(".toolfold") && h.textContent.includes("researcher") && !h.querySelector(".subrun").hidden }`, agySub)

		relA3()
		op1.WaitState(t, agyName, "idle")
		atab.Wait(t, `(a) => { if(document.querySelectorAll(a.st).length!==0) return false; const els=[...document.querySelectorAll(a.s)], i1=els.findIndex(e=>e.matches(".msg.agent")&&e.textContent.includes(a.p1)), i2=els.findIndex((e,i)=>i>i1&&e.matches(".foldrow")&&e.textContent.includes(a.fold)), i3=els.findIndex((e,i)=>i>i2&&e.matches(".msg.agent")&&e.textContent.includes(a.p2)), i4=els.findIndex((e,i)=>i>i3&&!e.matches(".msg.agent")&&e.textContent.includes(a.t3)), i5=els.findIndex((e,i)=>i>i4&&e.matches(".msg.agent")&&e.textContent.includes(a.fin)); return i1>=0&&i2>i1&&i3>i2&&i4>i3&&i5>i4 }`,
			map[string]string{"st": streamSel, "s": agySel, "p1": "agy prose one", "fold": "2 tool calls · bash", "p2": "agy prose two", "t3": "bash", "fin": "echo: agy final"})
		atab.Wait(t, `(s) => { const e=document.querySelector(s); return !!e && e.querySelector(":scope > .subhead .subrun").hidden && e.querySelector(":scope > .callresult").textContent.includes("sub done") }`, agySub)
		var finCount int
		atab.Eval(t, `[...document.querySelectorAll(`+page.JS(apane+" .log .msg.agent")+`)].filter(e => e.textContent.includes("echo: agy final")).length`, &finCount)
		if finCount != 1 {
			t.Fatalf("final agy prose rendered %d times, want 1", finCount)
		}
		if n := atab.Count(t, streamSel); n != 0 {
			t.Fatalf("streaming agy node still present after turn end: %d", n)
		}

		// evidence: reusing step_index across conversations (c1 subagent, c2 run_command at 51) and legacy shared step-52 must not mislabel or duplicate on live re-render.
		aj5 := writeAgyJ("agy5",
			`{"event":"init","conversation_id":"c1"}`,
			`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":51,"state":"ACTIVE","step_type":"subagent"}}`,
			`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":51,"state":"DONE","step_type":"subagent","tool_info":{"output":"c1 done"}}}`,
			`{"event":"init","conversation_id":"c2"}`,
			`{"event":"step_update","step_update":{"conversation_id":"c2","step_index":51,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"echo reuse"}}}}`,
			`{"event":"step_update","step_update":{"conversation_id":"c2","step_index":51,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"echo reuse"},"output":"reused ok"}}}`,
			`{"event":"init"}`,
			`{"event":"step_update","step_update":{"step_index":52,"state":"ACTIVE","step_type":"subagent"}}`,
			`{"event":"step_update","step_update":{"step_index":52,"state":"DONE","step_type":"subagent","tool_info":{"output":"leg1"}}}`,
			`{"event":"init"}`,
			`{"event":"step_update","step_update":{"step_index":52,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"echo legacy"}}}}`,
			`{"event":"step_update","step_update":{"step_index":52,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"echo legacy"},"output":"leg2"}}}`,
			`{"event":"init","conversation_id":"c3:step-7"}`,
			`{"event":"step_update","step_update":{"conversation_id":"c3:step-7","step_index":53,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"echo delim"},"output":"delim ok"}}}`,
		)
		aj6 := writeAgyJ("agy6",
			`{"event":"step_update","step_update":{"step_index":54,"state":"ACTIVE","step_type":"agent_response","text_delta":"after reuse"}}`,
			`{"event":"step_update","step_update":{"step_index":54,"state":"DONE","step_type":"agent_response"}}`,
		)
		af4, relA4 := mkFifo("agy-f4")
		op1.MustOp(t, "send", agyName, fmt.Sprintf("reuse done\nstandin journal %s\nstandin hold %s\nstandin journal %s", aj5, af4, aj6))
		atab.Wait(t, underCall, map[string]string{"log": apane + " .log", "call": "run_command: echo reuse", "res": "reused ok"})
		relA4()
		op1.WaitState(t, agyName, "idle")
		atab.Wait(t, `(a) => [...document.querySelectorAll(a.s)].some(e => e.textContent.includes(a.want))`,
			map[string]string{"s": apane + " .log .msg.agent", "want": "after reuse"})
		var tr struct {
			Entries []struct {
				N        int    `json:"n"`
				ID       string `json:"id"`
				Tool     string `json:"tool"`
				Subagent string `json:"subagent"`
			} `json:"entries"`
			Subagents map[string]struct {
				Type string `json:"type"`
			} `json:"subagents"`
		}
		op1.PipeRPC(t, "transcript", map[string]any{"name": agyName, "fold_subagents": true}, &tr)
		var sawC1, sawC2 bool
		callN := map[string]int{}
		for _, e := range tr.Entries {
			if e.ID == "c1:step-51" && e.Subagent == "invoke_subagent" {
				sawC1 = true
			}
			if e.ID == "c2:step-51" && e.Tool == "run_command" && e.Subagent == "" {
				sawC2 = true
			}
			if e.Tool == "run_command" {
				callN[e.ID] = e.N
			}
		}
		if !sawC1 || !sawC2 || tr.Subagents["c1:step-51"].Type != "invoke_subagent" || tr.Subagents["c2:step-51"].Type != "" {
			t.Fatalf("folded transcript c1/c2 step-51 = (sawC1=%v sawC2=%v subagents=%+v)", sawC1, sawC2, tr.Subagents)
		}
		for _, want := range []struct{ id, in, out string }{
			{"c2:step-51", "echo reuse", "reused ok"},
			{"step-52", "echo legacy", "leg2"},
			{"c3:step-7:step-53", "echo delim", "delim ok"},
		} {
			var cd struct {
				Entries []struct {
					Input   string `json:"input"`
					Output  string `json:"output"`
					Pending bool   `json:"pending"`
				} `json:"entries"`
			}
			op1.PipeRPC(t, "transcript", map[string]any{"name": agyName, "call": callN[want.id]}, &cd)
			if len(cd.Entries) != 1 || cd.Entries[0].Input != want.in || cd.Entries[0].Output != want.out || cd.Entries[0].Pending {
				t.Fatalf("call detail %s (n=%d) = %+v, want %q / %q pending=false", want.id, callN[want.id], cd.Entries, want.in, want.out)
			}
		}
		var reuseCounts struct{ Call, Sub, C1Sub, LegSub int }
		atab.Eval(t, `(() => {
			const log = document.querySelector(`+page.JS(apane+" .log")+`);
			return {
				Call: [...log.querySelectorAll(".callline")].filter(e => e.textContent.includes("run_command: echo reuse")).length,
				Sub: [...log.querySelectorAll(".subagent")].filter(e => e.textContent.includes("echo reuse")).length,
				C1Sub: log.querySelectorAll('.subagent[data-pid="c1:step-51"]').length,
				LegSub: log.querySelectorAll('.subagent[data-pid="step-52"]').length,
			};
		})()`, &reuseCounts)
		if reuseCounts.Call != 1 || reuseCounts.Sub != 0 || reuseCounts.C1Sub != 1 || reuseCounts.LegSub != 2 {
			t.Fatalf("reused step_index render counts = %+v, want Call=1 Sub=0 C1Sub=1 LegSub=2", reuseCounts)
		}
		atab.Close()
		testSubagentPanels(t, v, op1, mkFifo)
	})
}

func testSubagentPanels(t *testing.T, v *page.View, op1 *fx.Node, mkFifo func(string) (string, func())) {
	t.Helper()
	sub := op1.Session(t)
	op1.WaitState(t, sub, "idle")
	dir := t.TempDir()
	ev := func(p, typ, blk string) string {
		if p != "" {
			p = fmt.Sprintf(`"parent_tool_use_id":%q,`, p)
		}
		return fmt.Sprintf(`{"type":%q,%s"message":{"role":%q,"content":[%s]}}`, typ, p, typ, blk)
	}
	writeJ := func(label string, lines ...string) string {
		p := filepath.Join(dir, label)
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	longProse := "explore head\n" + strings.Repeat("x", 4500) + "\nexplore tail marker"
	j1Lines := []string{
		ev("", "assistant", `{"type":"tool_use","id":"tu-exp","name":"Agent","input":{"subagent_type":"Explore","description":"Sweep transcript code"}}`),
		ev("", "assistant", `{"type":"tool_use","id":"tu-rev","name":"Agent","input":{"subagent_type":"code-reviewer","description":"Check wire"}}`),
		ev("tu-exp", "assistant", `{"type":"tool_use","id":"tu-e1","name":"Read","input":{"file_path":"/tmp/sub-a"}}`),
		ev("tu-exp", "user", `{"type":"tool_result","tool_use_id":"tu-e1","content":"read-a-out"}`),
		ev("tu-exp", "assistant", `{"type":"tool_use","id":"tu-e2","name":"Grep","input":{"pattern":"subpat"}}`),
		ev("tu-exp", "user", `{"type":"tool_result","tool_use_id":"tu-e2","content":"grep-hit"}`),
		ev("tu-exp", "assistant", `{"type":"tool_use","id":"tu-nest","name":"Agent","input":{"subagent_type":"Plan","description":"Nested plan"}}`),
		ev("tu-nest", "assistant", `{"type":"text","text":"nested child prose"}`),
		ev("tu-exp", "user", `{"type":"tool_result","tool_use_id":"tu-nest","content":"nest done"}`),
		ev("tu-exp", "assistant", fmt.Sprintf(`{"type":"text","text":%q}`, longProse)),
	}
	for i := 1; i <= 201; i++ {
		j1Lines = append(j1Lines, ev("tu-rev", "assistant", fmt.Sprintf(`{"type":"text","text":"rev child %d"}`, i)))
	}
	j1Lines = append(j1Lines, ev("tu-rev", "assistant", `{"type":"tool_use","id":"tu-r1","name":"Bash","input":{"command":"echo rev-live"}}`), ev("tu-rev", "user", `{"type":"tool_result","tool_use_id":"tu-r1","content":"rev-out"}`))
	j1 := writeJ("sub1", j1Lines...)
	j2 := writeJ("sub2", ev("", "assistant", `{"type":"tool_use","id":"tu-live","name":"Agent","input":{"subagent_type":"Plan","description":"Live agent"}}`), ev("tu-exp", "assistant", `{"type":"tool_use","id":"tu-e3","name":"Bash","input":{"command":"echo exp-live"}}`), ev("tu-exp", "user", `{"type":"tool_result","tool_use_id":"tu-e3","content":"exp-live-out"}`), ev("tu-exp", "assistant", `{"type":"text","text":"explore live update"}`))
	j3 := writeJ("sub3", ev("", "user", `{"type":"tool_result","tool_use_id":"tu-live","content":"live agent out"}`), ev("", "user", `{"type":"tool_result","tool_use_id":"tu-exp","content":"exp done"}`))
	sf1, rel1 := mkFifo("sub-f1")
	sf2, rel2 := mkFifo("sub-f2")
	sf3, rel3 := mkFifo("sub-f3")
	op1.MustOp(t, "send", sub, fmt.Sprintf("standin journal %s\nstandin hold %s\nstandin journal %s\nstandin hold %s\nstandin journal %s\nstandin hold %s", j1, sf1, j2, sf2, j3, sf3))
	op1.WaitState(t, sub, "busy")

	stab, spane := v.OpenPane(t, op1, sub)
	exp, rev := spane+` .log .subagent[data-pid="tu-exp"]`, spane+` .log .subagent[data-pid="tu-rev"]`
	stab.Wait(t, `(a) => {
		const chk = (s, type, desc, cnt) => {
			const e = document.querySelector(s), h = e?.querySelector(":scope > .subhead"), b = e?.querySelector(":scope > .subbody"), r = h?.querySelector(".subrun");
			return !!e && !e.closest(".toolfold") && h?.getAttribute("aria-expanded")==="false" && h.textContent.includes(type) && h.textContent.includes(desc) && !h.textContent.includes("Agent:") && h.textContent.includes(cnt) && !!r && !r.hidden && b?.children.length===0;
		};
		return chk(a.exp, "Explore", "Sweep transcript code", "3 calls") && chk(a.rev, "code-reviewer", "Check wire", "1 call");
	}`, map[string]string{"exp": exp, "rev": rev})
	stab.Tap(t, spane+" .mark")
	stab.WaitText(t, spane+" .mark-detail", "echo rev-live")
	stab.Tap(t, spane+" .mark")

	// Expand Explore: .msg.submsg without data-role, nested .toolfold + call detail, recursive Agent, Show all.
	stab.Tap(t, exp+" > .subhead")
	stab.Wait(t, `(s) => {
		const e = document.querySelector(s), m = e?.querySelector(".subbody .msg.submsg"), f = e?.querySelector(".subbody .toolfold > .foldrow"), n = e?.querySelector('.subbody .subagent[data-pid="tu-nest"] > .subhead'), more = e?.querySelector(".subbody .submore");
		return e?.querySelector(":scope > .subhead")?.getAttribute("aria-expanded")==="true" && !!m && !m.hasAttribute("data-role") && f?.textContent.includes("2 tool calls · Read, Grep") && n?.textContent.includes("Plan") && !!more && !e.querySelector(".subbody").textContent.includes("explore tail marker");
	}`, exp)
	var marked bool
	stab.Eval(t, `(() => { document.querySelector(`+page.JS(exp)+`)._mark = "sub"; return true })()`, &marked)
	stab.Tap(t, exp+" .subbody .toolfold > .foldrow")
	stab.Wait(t, `(s) => document.querySelectorAll(s).length === 2`, exp+" .subbody .toolfold .callline")
	stab.Tap(t, exp+" .subbody .toolfold .callwrap:nth-of-type(1) .callline")
	stab.Wait(t, `(s) => { const p = document.querySelectorAll(s); return p.length === 2 && p[0].textContent.includes("/tmp/sub-a") && p[1].textContent === "read-a-out" }`, exp+" .subbody .toolfold .callwrap:nth-of-type(1) .callpre")
	stab.Tap(t, exp+` .subbody .subagent[data-pid="tu-nest"] > .subhead`)
	stab.WaitText(t, exp+` .subbody .subagent[data-pid="tu-nest"] .subbody`, "nested child prose")
	stab.Tap(t, exp+" .subbody .submore")
	stab.WaitText(t, exp+" .subbody", "explore tail marker")

	// Phase 2: live tool mutation + prose while both still running; .mark-detail updates to newest tool.
	rel1()
	stab.Wait(t, `(a) => {
		const e = document.querySelector(a.exp), r = document.querySelector(a.rev);
		return e?.querySelector(".subbody")?.textContent.includes("explore live update") && e.querySelector(":scope > .subhead")?.textContent.includes("4 calls") && !e.querySelector(":scope > .subhead .subrun")?.hidden && !r?.querySelector(":scope > .subhead .subrun")?.hidden;
	}`, map[string]string{"exp": exp, "rev": rev})
	stab.Tap(t, spane+" .mark")
	stab.WaitText(t, spane+" .mark-detail", "echo exp-live")
	stab.Tap(t, spane+" .mark")

	// Phase 3: completion-only refresh (no new prose) triggers final child RPC, clears Explore running while code-reviewer stays running; node stays connected.
	stab.Eval(t, `(() => { window._subDone = 0; const o = WebSocket.prototype.send; window._wsOrig = o; WebSocket.prototype.send = function(d) { if (typeof d === "string" && d.includes('"transcript"') && d.includes('"parent"') && d.includes('"tu-exp"')) window._subDone++; return o.call(this, d); }; return true })()`, &marked)
	rel2()
	stab.Wait(t, `(a) => window._subDone >= 1 && !!document.querySelector(a.exp+" > .subhead .subrun")?.hidden && !document.querySelector(a.rev+" > .subhead .subrun")?.hidden && !!document.querySelector(a.live+" > .callresult")?.textContent.includes("live agent out")`, map[string]string{"exp": exp, "rev": rev, "live": spane + ` .log .subagent[data-pid="tu-live"]`})
	var intact bool
	stab.Eval(t, `(() => { WebSocket.prototype.send = window._wsOrig; const e = document.querySelector(`+page.JS(exp)+`); return !!e && e._mark === "sub" && e.isConnected })()`, &intact)
	if !intact {
		t.Fatal("subagent panel DOM node was replaced on live update/completion")
	}

	// Phase 4: replay parity after op stop + op resume on a fresh tab, plus child Show earlier (>200 children).
	stab.Close()
	rel3()
	op1.WaitState(t, sub, "idle")
	for _, cmd := range [][]string{{"stop", sub, "exited"}, {"resume", sub, "idle"}} {
		op1.MustOp(t, cmd[0], cmd[1])
		op1.WaitState(t, sub, cmd[2])
	}
	rtab, rpane := v.OpenPane(t, op1, sub)
	rexp, rrev := rpane+` .log .subagent[data-pid="tu-exp"]`, rpane+` .log .subagent[data-pid="tu-rev"]`
	rtab.Wait(t, `(s) => {
		const e = document.querySelector(s), h = e?.querySelector(":scope > .subhead"), b = e?.querySelector(":scope > .subbody");
		return h?.getAttribute("aria-expanded")==="false" && h.textContent.includes("Explore") && h.textContent.includes("Sweep transcript code") && h.textContent.includes("4 calls") && !!h.querySelector(".subrun")?.hidden && b?.children.length===0;
	}`, rexp)
	rtab.Tap(t, rexp+" > .subhead")
	rtab.Wait(t, `(s) => !!document.querySelector(s+" .subbody")?.textContent.includes("explore head") && !!document.querySelector(s+" .subbody .toolfold > .foldrow")?.textContent.includes("2 tool calls · Read, Grep") && !!document.querySelector(s+" .subbody .submore")`, rexp)
	rtab.Tap(t, rexp+" .subbody .submore")
	rtab.WaitText(t, rexp+" .subbody", "explore live update")
	rtab.Tap(t, rrev+" > .subhead")
	rtab.WaitSel(t, rrev+" .subbody .earlier")
	rtab.Tap(t, rrev+" .subbody .earlier")
	rtab.Wait(t, `(s) => !!document.querySelector(s+" .subbody")?.textContent.includes("rev child 1") && !document.querySelector(s+" .subbody .earlier")`, rrev)

	stale := writeJ("sub4", `{"type":"stream_event","parent_tool_use_id":null,"event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"stale partial"}}}`)
	op1.MustOp(t, "send", sub, "standin journal "+stale+"\nstandin crash")
	op1.WaitState(t, sub, "dead")
	op1.MustOp(t, "resume", sub)
	op1.WaitState(t, sub, "idle")
	nf, relN := mkFifo("sub-f4")
	op1.MustOp(t, "send", sub, "after resume\nstandin hold "+nf)
	rtab.Wait(t, `(s) => { const l=document.querySelector(s); return !!l && l.textContent.includes("working") && [...l.querySelectorAll(".msg.op")].some(m => m.textContent.includes("after resume")) && !l.textContent.includes("stale partial") }`, rpane+" .log")
	relN()
	op1.WaitState(t, sub, "idle")
}

// TestShowEarlier: a transcript longer than the page's first load shows a Show earlier control and only the newest entries; a tap loads the
// rest, the control goes, and the replies shown are the replies op peek gives for the whole transcript.
func TestShowEarlier(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		op1.MustOp(t, "send", name, "standin lines 230")
		replies := func() int {
			n := 0
			for _, l := range op1.PeekLines(t, name, "-n", "1000") {
				if !strings.HasPrefix(l, "> ") {
					n++
				}
			}
			return n
		}
		fx.Eventually(t, 30*time.Second, func() bool { return replies() >= 230 })
		op1.WaitState(t, name, "idle")
		total := replies()

		tab, pane := v.OpenPane(t, op1, name)
		more := pane + " .log .earlier"
		agent := pane + " .log .msg.agent"
		tab.WaitSel(t, more)
		tab.Wait(t, `(s) => document.querySelectorAll(s).length > 0`, agent)
		first := tab.Count(t, agent)
		if first >= total {
			t.Fatalf("the first load shows %d of %d replies", first, total)
		}
		tab.Tap(t, more)
		fx.Eventually(t, 30*time.Second, func() bool { return tab.Count(t, agent) == total })
		tab.Wait(t, "(s) => !document.querySelector(s)", more)
	})
}

// TestPatchInPlace: a turn added through the CLI while the pane is open appears in the open log, and the entries already drawn are the
// same DOM nodes: a marker set on the log and on an existing entry before the turn is still there after it.
func TestPatchInPlace(t *testing.T) {
	page.Views(t, func(t *testing.T, v *page.View) {
		op1 := fx.Load(t).Node(0)
		name := op1.Session(t)
		op1.WaitState(t, name, "idle")
		op1.MustOp(t, "send", name, "patch-first")
		fx.Eventually(t, 30*time.Second, func() bool { return peekCount(t, op1, name, "patch-first") == 1 })
		op1.WaitState(t, name, "idle")

		tab, pane := v.OpenPane(t, op1, name)
		first := pane + " .log .msg.op"
		tab.WaitText(t, first, "patch-first")
		var ok bool
		tab.Eval(t, `(() => { const l=document.querySelector(`+page.JS(pane+" .log")+`), m=document.querySelector(`+page.JS(first)+`);
			l._mark="log"; m._mark="entry"; return true })()`, &ok)

		op1.MustOp(t, "send", name, "patch-second")
		tab.Wait(t, `(a) => [...document.querySelectorAll(a.s)].some(m => m.textContent.includes(a.t))`,
			map[string]string{"s": pane + " .log .msg.op", "t": "patch-second"})
		tab.Eval(t, `(() => { const l=document.querySelector(`+page.JS(pane+" .log")+`), m=document.querySelector(`+page.JS(first)+`);
			return !!l && !!m && l._mark==="log" && m._mark==="entry" && m.isConnected })()`, &ok)
		if !ok {
			t.Fatal("the log or its first entry was redrawn when a turn arrived")
		}
		if got := peekCount(t, op1, name, "patch-second"); got != 1 {
			t.Fatalf("peek holds the second line %d times, want once", got)
		}
	})
}
