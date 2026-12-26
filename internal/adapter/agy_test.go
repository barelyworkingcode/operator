package adapter

import (
	"slices"
	"testing"
)

func TestAgyParseAndEntries(t *testing.T) {
	t.Run("init_resets_state", func(t *testing.T) {
		a, a2 := newAgy(), newAgy()
		for _, l := range [][]byte{
			[]byte(`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"old"}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","usage":{"input_tokens":10,"output_tokens":5,"cache_read_tokens":2}}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":"ls"}}}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"agent_response","text_delta":"partial"}}`),
		} {
			a.Parse(l)
			a.Entries(l)
			a2.Parse(l)
		}
		if got := a.PendingText(); got != "partial" {
			t.Fatalf("PendingText before init = %q, want partial", got)
		}
		initLine := []byte(`{"event":"init","conversation_id":"c1"}`)
		a.Parse(initLine)
		a.Entries(initLine)
		a2.Parse(initLine)
		if got := a.PendingText(); got != "" {
			t.Fatalf("PendingText after init = %q, want empty", got)
		}
		if rec := a2.Parse([]byte(`{"event":"result","result":{"status":"SUCCESS","response":""}}`)); rec.Reply != "" || rec.Usage != (Usage{}) || rec.Context.Used != 0 {
			t.Fatalf("Parse bare result after init = %+v, want empty reply/usage/context", rec)
		}
		delta := []byte(`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"fresh"}}`)
		done := []byte(`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response","usage":{"input_tokens":1,"output_tokens":2}}}`)
		tool := []byte(`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":"pwd"}}}}`)
		a.Parse(delta)
		if rec := a.Parse(done); !slices.Equal(rec.Lines, []string{"fresh"}) {
			t.Fatalf("Parse after init lines = %v, want [fresh]", rec.Lines)
		}
		if rec := a.Parse(tool); len(rec.ToolStarts) != 1 || rec.ToolStarts[0].ID != "c1:step-2" {
			t.Fatalf("Parse reopened tool = %+v, want c1:step-2", rec.ToolStarts)
		}
		if rec := a.Parse([]byte(`{"event":"result","result":{"status":"SUCCESS","response":""}}`)); rec.Usage.InputTokens != 1 || rec.Usage.OutputTokens != 2 || rec.Reply != "fresh" {
			t.Fatalf("Parse resumed result = %+v, want usage (1,2) and reply fresh", rec)
		}
		a.Entries(delta)
		if es := a.Entries(done); len(es) != 1 || es[0].Text != "fresh" {
			t.Fatalf("Entries after init = %+v, want [fresh]", es)
		}
		if es := a.Entries(tool); len(es) != 1 || es[0].Kind != "tool" || es[0].ID != "c1:step-2" {
			t.Fatalf("Entries reopened tool = %+v, want tool c1:step-2", es)
		}
	})
	t.Run("model_window", func(t *testing.T) {
		for model, want := range map[string]int{"gemini-3.1-pro-high": 1048576, "agy-test-model": 0} {
			if got := newAgy().ModelWindow(model); got != want {
				t.Fatalf("ModelWindow(%q) = %d, want %d", model, got, want)
			}
		}
	})
	t.Run("subagent_step", func(t *testing.T) {
		a := newAgy()
		active := []byte(`{"event":"step_update","step_update":{"step_index":15,"state":"ACTIVE","step_type":"subagent","tool_info":{"name":"invoke_subagent","parameters":{"Subagents":[{"TypeName":"researcher","Prompt":"read x"}]}}}}`)
		done := []byte(`{"event":"step_update","step_update":{"step_index":15,"state":"DONE","step_type":"subagent","tool_info":{"name":"invoke_subagent","output":"sub done"}}}`)
		if rec := a.Parse(active); len(rec.ToolStarts) != 1 || rec.ToolStarts[0].ID != "step-15" || rec.ToolStarts[0].Line != "invoke_subagent: read x" {
			t.Fatalf("Parse subagent ACTIVE = %+v, want ToolStarts step-15 invoke_subagent: read x", rec.ToolStarts)
		}
		if rec := a.Parse(done); !slices.Equal(rec.ToolEnds, []string{"step-15"}) {
			t.Fatalf("Parse subagent DONE ToolEnds = %v, want [step-15]", rec.ToolEnds)
		}
		if es := a.Entries(active); len(es) != 1 || es[0].Kind != "tool" || es[0].ID != "step-15" || es[0].Subagent != "researcher" {
			t.Fatalf("Entries subagent = %+v, want tool step-15 subagent researcher", es)
		}
		if es := a.Entries([]byte(`{"event":"step_update","step_update":{"step_index":16,"state":"ACTIVE","step_type":"subagent"}}`)); len(es) != 1 || es[0].Subagent != "invoke_subagent" {
			t.Fatalf("Entries subagent without TypeName = %+v, want subagent invoke_subagent", es)
		}
		info := []byte(`{"event":"step_update","step_update":{"step_index":17,"state":"ACTIVE","step_type":"subagent","tool_name":"invoke_subagent","subagent_info":{"subagents":[{"type_name":"image-generator","role":"Icon Concept A Generator","initial_prompt":"Draw icon A\nflat style","conversation_id":"sub-1"}]}}}`)
		if rec := a.Parse(info); len(rec.ToolStarts) != 1 || rec.ToolStarts[0].Line != "invoke_subagent: Icon Concept A Generator" {
			t.Fatalf("Parse subagent_info = %+v, want line invoke_subagent: Icon Concept A Generator", rec.ToolStarts)
		}
		if es := a.Entries(info); len(es) != 1 || es[0].Text != "invoke_subagent: Icon Concept A Generator" || es[0].Subagent != "image-generator" {
			t.Fatalf("Entries subagent_info = %+v, want role text and subagent image-generator", es)
		}
		tr := a.NewSubagentTrack()
		tr.Add(active)
		if r := tr.Running(true, false); !r["step-15"] {
			t.Fatalf("Running after ACTIVE = %v, want step-15", r)
		}
		tr.Add(done)
		if r := tr.Running(true, false); r != nil {
			t.Fatalf("Running after DONE = %v, want none", r)
		}
		// evidence: step_index restarts across conversations; IDs must stay distinct so a later run_command does not inherit an earlier subagent summary.
		a.Entries([]byte(`{"event":"init","conversation_id":"c1"}`))
		if es := a.Entries([]byte(`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":51,"state":"ACTIVE","step_type":"subagent"}}`)); len(es) != 1 || es[0].ID != "c1:step-51" || es[0].Subagent != "invoke_subagent" {
			t.Fatalf("Entries c1 subagent = %+v, want c1:step-51 invoke_subagent", es)
		}
		tr.Add([]byte(`{"event":"init","conversation_id":"c1"}`))
		tr.Add([]byte(`{"event":"step_update","step_update":{"conversation_id":"c1","step_index":51,"state":"ACTIVE","step_type":"subagent"}}`))
		if r := tr.Running(true, false); !r["c1:step-51"] {
			t.Fatalf("Running c1 subagent = %v, want c1:step-51", r)
		}
		a.Entries([]byte(`{"event":"init","conversation_id":"c2"}`))
		if es := a.Entries([]byte(`{"event":"step_update","step_update":{"conversation_id":"c2","step_index":51,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"echo ok"}}}}`)); len(es) != 1 || es[0].ID != "c2:step-51" || es[0].Tool != "run_command" || es[0].Subagent != "" {
			t.Fatalf("Entries c2 run_command = %+v, want c2:step-51 run_command without subagent", es)
		}
		// An init without conversation_id clears the prior scope back to legacy step-<N>; a late conversation_id on DONE closes the opened ID.
		bareInit := []byte(`{"event":"init"}`)
		bareSub := []byte(`{"event":"step_update","step_update":{"step_index":52,"state":"ACTIVE","step_type":"subagent"}}`)
		lateDone := []byte(`{"event":"step_update","step_update":{"conversation_id":"c4","step_index":52,"state":"DONE","step_type":"subagent"}}`)
		a.Parse([]byte(`{"event":"init","conversation_id":"c2"}`))
		a.Parse(bareInit)
		if rec := a.Parse(bareSub); len(rec.ToolStarts) != 1 || rec.ToolStarts[0].ID != "step-52" {
			t.Fatalf("Parse bare init subagent = %+v, want step-52", rec.ToolStarts)
		}
		if rec := a.Parse(lateDone); !slices.Equal(rec.ToolEnds, []string{"step-52"}) {
			t.Fatalf("Parse late conversation_id DONE ToolEnds = %v, want [step-52]", rec.ToolEnds)
		}
		a.Entries(bareInit)
		if es := a.Entries(bareSub); len(es) != 1 || es[0].ID != "step-52" {
			t.Fatalf("Entries bare init subagent = %+v, want step-52", es)
		}
		tr.Add(bareInit)
		tr.Add(bareSub)
		if r := tr.Running(true, false); !r["step-52"] {
			t.Fatalf("Running bare init subagent = %v, want step-52", r)
		}
		tr.Add(lateDone)
		if r := tr.Running(true, false); r != nil {
			t.Fatalf("Running after late conversation_id DONE = %v, want none", r)
		}
	})
	t.Run("pascal_case_params", func(t *testing.T) {
		for _, c := range []struct{ name, params, want string }{
			{"run_command", `{"CommandLine":"go test ./...\nexit","Cwd":"/w"}`, "run_command: go test ./..."},
			{"read_file", `{"Path":"/w/main.go","StartLine":1}`, "read_file: /w/main.go"},
			{"edit_file", `{"TargetFile":"/w/a.go","Target":"x","Replacement":"y"}`, "edit_file: /w/a.go"},
			{"write_file", `{"TargetFile":"/w/b.txt","CodeContent":"hi"}`, "write_file: /w/b.txt"},
			{"invoke_subagent", `{"Subagents":[{"TypeName":"researcher","Role":"Codebase Researcher","Prompt":"read x"}]}`, "invoke_subagent: Codebase Researcher"},
		} {
			line := []byte(`{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"tool","tool_info":{"name":"` + c.name + `","parameters":` + c.params + `}}}`)
			if es := newAgy().Entries(line); len(es) != 1 || es[0].Text != c.want {
				t.Fatalf("Entries %s = %+v, want text %q", c.name, es, c.want)
			}
		}
	})
	t.Run("conversation_and_acceptance", func(t *testing.T) {
		a := newAgy()
		a.Parse([]byte(`{"event":"init","init":{}}`))
		if rec := a.Parse([]byte(`{"event":"step_update","step_update":{"conversation_id":"c9","step_index":0,"state":"DONE","step_type":"user_input"}}`)); rec.Conversation != "c9" || rec.Assistant || !rec.TurnActive {
			t.Fatalf("Parse user_input = %+v, want conversation c9, TurnActive, not Assistant", rec)
		}
		if rec := a.Parse([]byte(`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"thinking"}}`)); !rec.Assistant || !rec.TurnActive {
			t.Fatalf("Parse thinking step = %+v, want Assistant and TurnActive", rec)
		}
		if rec := a.Parse([]byte(`{"event":"result","result":{"conversation_id":"c9","status":"SUCCESS","response":"ok"}}`)); rec.Conversation != "c9" {
			t.Fatalf("Parse result conversation = %q, want c9", rec.Conversation)
		}
	})
	t.Run("multistep_result_response", func(t *testing.T) {
		a := newAgy()
		for _, l := range [][]byte{
			[]byte(`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"Checking..."}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response"}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":"ls"}}}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":"ls"},"output":"ok"}}}`),
		} {
			a.Parse(l)
			a.Entries(l)
		}
		res := []byte(`{"event":"result","result":{"status":"SUCCESS","response":"All done."}}`)
		if rec := a.Parse(res); !slices.Equal(rec.Lines, []string{"All done."}) {
			t.Fatalf("Parse multi-step result.response = %v, want [All done.]", rec.Lines)
		}
		if es := a.Entries(res); len(es) != 1 || es[0].Kind != "assistant" || es[0].Text != "All done." {
			t.Fatalf("Entries multi-step result.response = %+v, want [assistant All done.]", es)
		}
		same1 := []byte(`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"Same\n"}}`)
		sameDone := []byte(`{"event":"step_update","step_update":{"step_index":1,"state":"DONE","step_type":"agent_response"}}`)
		sameRes := []byte(`{"event":"result","result":{"status":"SUCCESS","response":"Same"}}`)
		a.Parse(same1)
		a.Parse(sameDone)
		if rec := a.Parse(sameRes); len(rec.Lines) != 0 {
			t.Fatalf("Parse duplicate result.response = %v, want empty", rec.Lines)
		}
		a.Entries(same1)
		a.Entries(sameDone)
		if es := a.Entries(sameRes); len(es) != 0 {
			t.Fatalf("Entries duplicate result.response = %+v, want empty", es)
		}
		// evidence: a system_message woke a second agent_response step, and result.response repeated the first step's text.
		for _, l := range [][]byte{
			[]byte(`{"event":"step_update","step_update":{"step_index":54,"state":"DONE","step_type":"agent_response","text_delta":"First reply"}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":55,"state":"DONE","step_type":"system_message"}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":56,"state":"DONE","step_type":"agent_response","text_delta":"Second reply\n"}}`),
		} {
			a.Parse(l)
			a.Entries(l)
		}
		earlierRes := []byte(`{"event":"result","result":{"status":"SUCCESS","response":"First reply"}}`)
		if rec, es := a.Parse(earlierRes), a.Entries(earlierRes); len(rec.Lines) != 0 || len(es) != 0 {
			t.Fatalf("result.response repeating an earlier step: Parse lines %v, Entries %+v, want none", rec.Lines, es)
		}
	})
	t.Run("parse_flushes_prose_before_tool", func(t *testing.T) {
		a := newAgy()
		a.Parse([]byte(`{"event":"step_update","step_update":{"step_index":1,"state":"ACTIVE","step_type":"agent_response","text_delta":"Let me check"}}`))
		rec := a.Parse([]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":"echo hi"}}}}`))
		if rec.Kind != KindText || !rec.Assistant || !slices.Equal(rec.Lines, []string{"Let me check", "bash: echo hi"}) || !slices.Equal(rec.ToolLines, []int{1}) || len(rec.ToolStarts) != 1 || rec.ToolStarts[0].ID != "step-2" || rec.ToolStarts[0].Line != "bash: echo hi" {
			t.Fatalf("Parse tool open after prose = %+v", rec)
		}
		if end := a.Parse([]byte(`{"event":"result","result":{"status":"SUCCESS","response":""}}`)); end.Reply != "Let me check" {
			t.Fatalf("Parse result fallback reply = %q, want Let me check", end.Reply)
		}
	})
	t.Run("tool_terminal_error_states", func(t *testing.T) {
		for _, st := range []string{"ERROR", "FAILED", "CANCELLED"} {
			a := newAgy()
			a.Parse([]byte(`{"event":"step_update","step_update":{"step_index":4,"state":"ACTIVE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":"false"}}}}`))
			if rec := a.Parse([]byte(`{"event":"step_update","step_update":{"step_index":4,"state":"` + st + `","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","output":"err"}}}`)); !slices.Equal(rec.ToolEnds, []string{"step-4"}) {
				t.Fatalf("Parse %s close ToolEnds = %v, want [step-4]", st, rec.ToolEnds)
			}
			solo := []byte(`{"event":"step_update","step_update":{"step_index":5,"state":"` + st + `","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":"false"}}}}`)
			if rec := a.Parse(solo); len(rec.ToolStarts) != 1 || !slices.Equal(rec.ToolEnds, []string{"step-5"}) {
				t.Fatalf("Parse standalone %s = %+v, want start+end step-5", st, rec)
			}
			if es := a.Entries(solo); len(es) != 1 || es[0].Kind != "tool" || es[0].ID != "step-5" {
				t.Fatalf("Entries standalone %s = %+v, want tool step-5", st, es)
			}
		}
	})
}

func TestAgyCall(t *testing.T) {
	a := newAgy()
	t.Run("terminal_error_states", func(t *testing.T) {
		for _, st := range []string{"ERROR", "FAILED", "CANCELLED"} {
			lines := [][]byte{
				[]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":"run"}}}}`),
				[]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"` + st + `","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","output":"boom"}}}`),
			}
			if d, ok := a.Call(lines, "step-2"); !ok || d.Pending || !d.Failed || d.Input != "run" || d.Output != "boom" {
				t.Fatalf("Call %s = (%+v, %v), want Pending=false Failed=true Input=run Output=boom", st, d, ok)
			}
		}
	})
	t.Run("subagent_step", func(t *testing.T) {
		lines := [][]byte{
			[]byte(`{"event":"step_update","step_update":{"step_index":15,"state":"ACTIVE","step_type":"subagent","tool_info":{"name":"invoke_subagent","parameters":{"Subagents":[{"TypeName":"researcher"}]}}}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":15,"state":"DONE","step_type":"subagent","tool_info":{"name":"invoke_subagent","output":"sub done"}}}`),
		}
		if d, ok := a.Call(lines, "step-15"); !ok || d.Pending || d.Failed || d.Output != "sub done" {
			t.Fatalf("Call subagent = (%+v, %v), want Output=sub done", d, ok)
		}
		info := `"subagent_info":{"subagents":[{"type_name":"image-generator","role":"Icon Concept A Generator","initial_prompt":"Draw icon A\nflat style","conversation_id":"sub-1"}]}`
		lines = [][]byte{
			[]byte(`{"event":"step_update","step_update":{"step_index":17,"state":"ACTIVE","step_type":"subagent","tool_name":"invoke_subagent",` + info + `}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":17,"state":"DONE","step_type":"subagent","tool_name":"invoke_subagent",` + info + `}}`),
		}
		if d, ok := a.Call(lines, "step-17"); !ok || d.Pending || d.Failed || d.Input != "Draw icon A\nflat style" || d.Output != "conversation sub-1" {
			t.Fatalf("Call subagent_info = (%+v, %v), want Input=prompt Output=conversation sub-1", d, ok)
		}
	})
	t.Run("run_command_input", func(t *testing.T) {
		lines := [][]byte{
			[]byte(`{"event":"step_update","step_update":{"step_index":3,"state":"ACTIVE","step_type":"tool","tool_info":{"name":"run_command","parameters":{"CommandLine":"go test ./...\nexit","Cwd":"/w"}}}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":3,"state":"DONE","step_type":"tool","tool_info":{"name":"run_command","output":"ok"}}}`),
		}
		for _, id := range []string{"step-3", "c2:step-3", "c3:step-7:step-3"} {
			if d, ok := a.Call(lines, id); !ok || d.Pending || d.Input != "go test ./...\nexit" || d.Output != "ok" {
				t.Fatalf("Call run_command %s = (%+v, %v), want Pending=false Input=CommandLine Output=ok", id, d, ok)
			}
		}
	})
	t.Run("scoped_to_turn_and_init", func(t *testing.T) {
		completed := [][]byte{
			[]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":"cmd1"}}}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","output":"turn1"}}}`),
			[]byte(`{"event":"result","result":{"status":"SUCCESS"}}`),
			[]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","output":"turn2"}}}`),
		}
		if d, ok := a.Call(completed, "step-2"); !ok || d.Pending || d.Output != "turn1" {
			t.Fatalf("Call across completed = (%+v, %v), want Output=turn1", d, ok)
		}
		for _, sep := range []string{`{"event":"result","result":{"status":"SUCCESS"}}`, `{"event":"init","conversation_id":"c1"}`} {
			bounded := [][]byte{
				[]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","parameters":{"command":"cmd1"}}}}`),
				[]byte(sep),
				[]byte(`{"event":"step_update","step_update":{"step_index":2,"state":"DONE","step_type":"tool","tool_name":"bash","tool_info":{"name":"bash","output":"turn2"}}}`),
			}
			if d, ok := a.Call(bounded, "step-2"); !ok || !d.Pending || d.Output != "" || d.Input != "cmd1" {
				t.Fatalf("Call across %s = (%+v, %v), want Pending=true Output='' Input=cmd1", sep, d, ok)
			}
		}
	})
}
