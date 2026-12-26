// feature: Page: Pulse
// cli: service add, project set, project show, topic new, send, note

package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
	"barelyworkingcode/operator/services/summary"
)

// fakePi answers a report on stdin with one line that holds the number of runs so far, kept in the folder run.sh got as --config.
const fakePi = `#!/bin/sh
grep -q "DONE review" || exit 3
echo run >> "$PI_CODING_AGENT_DIR/runs"
echo "The review is done, run $(grep -c run "$PI_CODING_AGENT_DIR/runs")."
`

// sumLines is whether the pane shows exactly these summary lines, in order, each holding its text.
const sumLines = `([pane, ...want]) => { const got = [...document.querySelectorAll(pane + " .sumline[data-n]")].filter((x) => x.offsetParent).map((x) => x.innerText); return got.length === want.length && want.every((w, i) => got[i].includes(w)); }`

// shown is whether the pane has a visible element of the selector that holds the text.
const shown = `([pane, sel, text, on]) => { const p = document.querySelector(pane); return !!p && [...p.querySelectorAll(sel)].some((x) => x.offsetParent && x.textContent.includes(text)) === on; }`

// TestPulseSummary: a topic opened from Pulse shows its worker's report as one line from summary/1, which opens the full text; "Merged."
// follows the lead's note; Regenerate makes the line again; with no service, or summaries off for the project, the full thread and a note show.
func TestPulseSummary(t *testing.T) {
	// summary/1 is node-wide, so the views run one after the other.
	for _, v := range page.AllViews() {
		t.Run(v.Name, func(t *testing.T) {
			op1 := fx.Load(t).Node(0)
			proj, dir := fx.Name(t, "sum"), t.TempDir()
			op1.MustOp(t, "project", "create", proj, "--scope", "local", "--dir", t.TempDir(), "--tool", "claude")
			t.Cleanup(func() { op1.Op(t, "project", "rm", proj) })
			id := op1.NewTopic(t, fx.Name(t, "sum-topic"), "--project", proj)
			var topic struct{ Lead string }
			op1.MustOpJSON(t, &topic, "topic", "show", id, "--json")
			w := op1.Session(t)
			op1.MustOp(t, "send", w, "--topic", id, "review it")
			op1.WaitState(t, w, "idle")
			report := "DONE review acme#7 abc123 no-blocking"
			op1.MustAsWorker(t, w, "send", "chief", report)

			tab := v.Open(t)
			pane := `.chat:has(form.compose[data-sid="` + page.LocalHost(t, op1) + "/" + topic.Lead + `"])`
			bar, line, row := pane+" .sumbar", pane+" .sumline[data-n]", `.feedfold[data-kind="inbound"]`
			out := "#crumbs .back"
			if v.IsTablet() {
				out = "#outBtn:not([disabled])"
			}
			open := func() {
				t.Helper()
				tab.Tap(t, `#modes [data-mode="pulse"]`)
				tab.Tap(t, `.pulse-card[data-post="`+id+`"] .pcmain`)
			}
			reopen := func() { t.Helper(); tab.Tap(t, out); open() }

			// no summary/1 on the node
			open()
			tab.WaitText(t, bar, "Summaries are not set up on this node.")
			tab.Wait(t, shown, []any{pane, row, report, true})
			tab.Tap(t, bar+` [data-act="sum-dismiss"]`)
			tab.Wait(t, shown, []any{pane, ".sumbar", "Summaries are not set up", false})

			// a service, but summaries off for the project
			op1.MustOp(t, "project", "set", proj, "--no-summary")
			if r := op1.MustOp(t, "project", "show", proj); !strings.Contains(r.Stdout, "summary: off") {
				t.Fatalf("project show: %s, want summary: off", r.Stdout)
			}
			run, pi := filepath.Join(dir, "run.sh"), filepath.Join(dir, "pi")
			for path, data := range map[string]string{run: string(summary.Script), pi: fakePi} {
				if err := os.WriteFile(path, []byte(data), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			op1.MustOp(t, "service", "add", "summary/1", "--in", "text/plain", "--out", "text/plain", "--cmd", run,
				"--arg", "--pi", "--arg", pi, "--arg", "--config", "--arg", dir, "--arg", "--model", "--arg", "acme/small")
			t.Cleanup(func() { op1.Op(t, "service", "rm", "summary/1") })
			reopen()
			tab.WaitText(t, bar, "Summaries are off for this project.")
			tab.Wait(t, shown, []any{pane, row, report, true})

			// on again: run 1 is the first text the service got; a tap opens the report, a second tap closes it
			op1.MustOp(t, "project", "set", proj, "--summary")
			reopen()
			tab.Wait(t, sumLines, []string{pane, "The review is done, run 1."})
			tab.WaitSel(t, line+" .avatar")
			tab.Tap(t, line)
			tab.Wait(t, shown, []any{pane, ".sumfull", report, true})
			tab.Tap(t, line)
			tab.Wait(t, shown, []any{pane, ".sumfull", report, false})

			// the lead's note is a fixed line; Regenerate runs the service again and keeps it
			op1.MustAsWorker(t, topic.Lead, "note", "merged")
			reopen()
			tab.Wait(t, sumLines, []string{pane, "The review is done, run 1.", "Merged."})
			tab.Tap(t, bar+` [data-act="sum-redo"]:not([disabled])`)
			tab.Wait(t, sumLines, []string{pane, "The review is done, run 2.", "Merged."})

			// the lead's message to the worker gets a line under the lead's name, after the report it answers
			op1.MustAsWorker(t, topic.Lead, "send", w, "accept DONE review")
			reopen()
			tab.Wait(t, sumLines, []string{pane, "The review is done, run 2.", "Merged.", "The review is done, run 3."})
			tab.WaitSel(t, line+` .avatar[aria-label="Chief"]`)

			// a killed worker with no agent goes by its session name
			op1.MustOp(t, "kill", w)
			tab.Wait(t, `(id) => !S[id]`, page.LocalHost(t, op1)+"/"+w)
			tab.WaitSel(t, line+` .avatar[aria-label="`+w+`"]`)
			tab.Tap(t, bar+` [data-act="sum-view"]:has-text("Full thread")`)
			tab.Wait(t, sumLines, []string{pane})
			tab.Wait(t, shown, []any{pane, row, report, true})
		})
	}
}
