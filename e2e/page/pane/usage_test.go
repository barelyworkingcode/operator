// feature: B05
// cli: usage

package pane

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// TestUsagePane: a node with the poll on, the stand-in on PATH as codex and a claude that answers -p /usage reads two codex
// windows, the longer one reported first, and claude's two. op usage names each with its label, and the Usage part under the
// Nodes list draws one tool per reading, named by its label, the codex windows shortest first with their labels and
// percentages. A 5 hr window shows no pace: claude 5 hr at 80% is an amber bar with no pill. A longer window shows its pace once
// a tenth through and 15% used: codex 1 day at 40% a quarter in runs Out, claude 7 day at 60% with three days left is Tight, and
// codex 7 day at 20% in its first day has no pill yet; a tap on the 1 day row opens its breakdown and a second closes it.
// When the relay's link to the node closes under the usage follow while the page socket stays open, the panel still shows
// the next reading: claude 5 hr at 33% once op usage reads it.
// evidence: the panel stayed an hour behind fresh op usage readings until a reload.
func TestUsagePane(t *testing.T) {
	bin := t.TempDir()
	f := fx.Load(t)
	if err := os.Symlink(f.Standin, filepath.Join(bin, "codex")); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	codexLimits := fmt.Sprintf(`{"rateLimits":{"primary":{"usedPercent":20,"windowDurationMins":10080,"resetsAt":%d},"secondary":{"usedPercent":40,"windowDurationMins":1440,"resetsAt":%d}}}`,
		now.Add(160*time.Hour).Unix(), now.Add(18*time.Hour).Unix())
	session, week := now.Add(150*time.Minute).Truncate(time.Minute), now.Add(72*time.Hour).Truncate(time.Hour)
	usage := "Current session: 80% used · resets " + session.Format("Jan 2, 3:04pm") + " (UTC)\nCurrent week (all models): 60% used · resets " + week.Format("Jan 2, 3pm") + " (UTC)\n"
	pct := filepath.Join(bin, "pct")
	payload, _ := json.Marshal(map[string]any{"type": "result", "is_error": false, "num_turns": 0, "total_cost_usd": 0, "result": usage})
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n[ \"$*\" = '-p /usage --output-format json --no-session-persistence' ] || exit 2\nP=80; [ -f "+pct+" ] && P=$(cat "+pct+")\ncat <<EOF\n"+strings.Replace(string(payload), "80% used", "${P}% used", 1)+"\nEOF\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []fx.NodeOpt{
		fx.Env("OP_USAGE_POLL", "on"),
		fx.Env("PATH", bin+":"+os.Getenv("PATH")),
		fx.Env("STANDIN_CODEX_LIMITS", codexLimits),
	}
	node := f.StartNode(t, "usage-pane", env...)
	node.MustOp(t, "node", "down")
	upEnv := []string{"OP_USAGE_POLL=on", "PATH=" + bin + ":" + os.Getenv("PATH"), "STANDIN_CODEX_LIMITS=" + codexLimits}
	node.MustOpEnv(t, upEnv, "node", "up", "--page")
	var d struct {
		Tools []struct {
			Tool    string `json:"tool"`
			Label   string `json:"label"`
			Windows []struct {
				Name  string  `json:"name"`
				Label string  `json:"label"`
				Used  float64 `json:"used"`
			} `json:"windows"`
		} `json:"tools"`
	}
	node.MustOpJSON(t, &d, "usage", "--json")
	want := map[string]float64{"seven_day": 20, "1440_min": 40}
	wantLabel := map[string]string{"seven_day": "7 day", "1440_min": "1 day"}
	got := 0
	for _, tool := range d.Tools {
		if tool.Tool != "codex" {
			continue
		}
		for _, w := range tool.Windows {
			got++
			if w.Used != want[w.Name] || w.Label != wantLabel[w.Name] {
				t.Fatalf("op usage: codex window %+v, want %v %v", w, want, wantLabel)
			}
		}
	}
	if got != len(want) {
		t.Fatalf("op usage: %d codex windows, want %d: %+v", got, len(want), d.Tools)
	}
	page.Views(t, func(t *testing.T, v *page.View) {
		tab := v.OpenURL(t, node.PageURL(t))
		tab.WaitSel(t, "#ws")
		tab.WaitSel(t, `.usage .utool[data-tool="codex"] .uwin`)
		if n := tab.Count(t, ".usage .utool"); n != len(d.Tools) {
			t.Fatalf("the Usage part shows %d tools, op usage lists %d", n, len(d.Tools))
		}
		for _, tool := range d.Tools {
			sec := `.usage .utool[data-tool="` + tool.Tool + `"]`
			tab.WaitText(t, sec+" .uname", tool.Label)
			if tool.Tool != "codex" {
				continue
			}
			for _, w := range tool.Windows {
				row := sec + ` .uwin[data-window="` + w.Label + `"]`
				tab.WaitSel(t, row)
				tab.WaitText(t, row+" .ul", w.Label)
				tab.WaitText(t, row+" .up", map[string]string{"7 day": "20%", "1 day": "40%"}[w.Label])
			}
			var order []string
			tab.Eval(t, `[...document.querySelectorAll('.usage .utool[data-tool="codex"] .uwin')].map(e=>e.dataset.window)`, &order)
			if strings.Join(order, ",") != "1 day,7 day" {
				t.Fatalf("codex windows drawn %v, want [1 day 7 day]", order)
			}
		}
		codex := `.usage .utool[data-tool="codex"] .uwin`
		claude := `.usage .utool[data-tool="claude"] .uwin`
		for _, row := range []string{claude + `[data-window="5 hr"]:not([data-pace]) .ubar.warn`, codex + `[data-window="7 day"]:not([data-pace]) .ubar.ok`} {
			tab.WaitSel(t, row)
			if n := tab.Count(t, row+` ~ .ur .upace`); n != 0 {
				t.Fatalf("%s shows %d pace pills, want none", row, n)
			}
		}
		tab.WaitText(t, codex+`[data-window="1 day"][data-pace="out"] .upace`, "Out")
		tab.WaitText(t, claude+`[data-window="7 day"][data-pace="tight"] .upace`, "Tight")
		day := codex + `[data-window="1 day"]`
		tab.Tap(t, day)
		tab.WaitText(t, day+` .udrawer`, "Elapsed")
		tab.Tap(t, day)
		tab.WaitGone(t, day+` .udrawer`)
		if !v.IsTablet() { // one view proves the relay link; the reading file is shared
			return
		}
		// a send whose encoded params pass the frame limit fails in the relay's link to the node, and the relay closes that link
		var code string
		tab.Eval(t, `call("local","send",{name:"nobody",text:"<".repeat(300000)}).then(()=>"ok",e=>e.code)`, &code)
		if code == "ok" {
			t.Fatal("the oversized send was answered ok")
		}
		if err := os.WriteFile(pct, []byte("33"), 0o644); err != nil {
			t.Fatal(err)
		}
		fx.Eventually(t, time.Minute, func() bool {
			node.MustOp(t, "node", "jobs", "run", "usage")
			var u struct {
				Tools []struct {
					Tool    string
					Windows []struct {
						Name string
						Used float64
					}
				}
			}
			node.MustOpJSON(t, &u, "usage", "--json")
			for _, tl := range u.Tools {
				for _, w := range tl.Windows {
					if tl.Tool == "claude" && w.Name == "five_hour" && w.Used == 33 {
						return true
					}
				}
			}
			return false
		})
		tab.WaitText(t, claude+`[data-window="5 hr"] .up`, "33%")
	})
}
