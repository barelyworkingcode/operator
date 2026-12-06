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
		if rec := a.Parse(tool); len(rec.ToolStarts) != 1 || rec.ToolStarts[0].ID != "step-2" {
			t.Fatalf("Parse reopened tool = %+v, want step-2", rec.ToolStarts)
		}
		if rec := a.Parse([]byte(`{"event":"result","result":{"status":"SUCCESS","response":""}}`)); rec.Usage.InputTokens != 1 || rec.Usage.OutputTokens != 2 || rec.Reply != "fresh" {
			t.Fatalf("Parse resumed result = %+v, want usage (1,2) and reply fresh", rec)
		}
		a.Entries(delta)
		if es := a.Entries(done); len(es) != 1 || es[0].Text != "fresh" {
			t.Fatalf("Entries after init = %+v, want [fresh]", es)
		}
		if es := a.Entries(tool); len(es) != 1 || es[0].Kind != "tool" || es[0].ID != "step-2" {
			t.Fatalf("Entries reopened tool = %+v, want tool step-2", es)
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
