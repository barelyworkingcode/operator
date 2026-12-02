// feature: B05
// cli: usage

package pane

import (
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

const codexLimits = `{"rateLimits":{"primary":{"usedPercent":12,"windowDurationMins":300,"resetsAt":4102444800},"secondary":{"usedPercent":40,"windowDurationMins":1440,"resetsAt":4102444800}}}`

// TestUsagePane: a node with the poll on and the stand-in on PATH as codex reads two codex windows. op usage names each with its
// label, and the Usage part under the Nodes list draws one tool per reading, named by its label, the codex windows with their
// labels and percentages, and claude (no reading) with none.
func TestUsagePane(t *testing.T) {
	bin := t.TempDir()
	f := fx.Load(t)
	if err := os.Symlink(f.Standin, filepath.Join(bin, "codex")); err != nil {
		t.Fatal(err)
	}
	env := []fx.NodeOpt{
		fx.Env("OP_USAGE_POLL", "on"),
		fx.Env("PATH", bin+":"+os.Getenv("PATH")),
		fx.Env("STANDIN_CODEX_LIMITS", codexLimits),
	}
	node := f.StartNode(t, "usage-pane", env...)
	if r := node.Op(t, "node", "down"); r.Exit != 0 {
		t.Fatalf("node down: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	upEnv := []string{"OP_USAGE_POLL=on", "PATH=" + bin + ":" + os.Getenv("PATH"), "STANDIN_CODEX_LIMITS=" + codexLimits}
	if r := node.OpEnv(t, upEnv, "node", "up", "--page"); r.Exit != 0 {
		t.Fatalf("node up --page: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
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
	node.Op(t, "usage", "--json").JSON(t, &d)
	want := map[string]float64{"five_hour": 12, "1440_min": 40}
	wantLabel := map[string]string{"five_hour": "5 hr", "1440_min": "1 day"}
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
				tab.WaitText(t, sec+" .unone", "No usage reading from this tool.")
				continue
			}
			for _, w := range tool.Windows {
				row := sec + ` .uwin[data-window="` + w.Label + `"]`
				tab.WaitSel(t, row)
				tab.WaitText(t, row+" .ul", w.Label)
				tab.WaitText(t, row+" .up", map[string]string{"5 hr": "12%", "1 day": "40%"}[w.Label])
			}
		}
	})
}
