package usage

// verb: usage
// owns: internal/adapter/agy_limits.go, internal/adapter/ratelimit.go, internal/cli/usage/, internal/usage/

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

const agyUsagePayload = `{"conversation_id":"","status":"SUCCESS","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0},"command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":0.9994043707847595,"reset_time":"2026-11-30T20:36:18Z"},{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.9976176023483276,"reset_time":"2026-11-24T01:36:18Z"}]},{"name":"Claude and GPT models","buckets":[{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"},{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]}]}}}`

// evidence: agy 1.5.15 -p /usage --output-format json reports Gemini and 3p quota buckets and prompts Authentication required on stderr when signed out.
func TestAgyUsage(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	stubPath := func(t *testing.T, body string) string {
		t.Helper()
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "agy"), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		return bin + string(os.PathListSeparator) + os.Getenv("PATH")
	}

	t.Run("reported", func(t *testing.T) {
		pathEnv := stubPath(t, "if [ \"$1\" = -p ] && [ \"$2\" = /usage ] && [ \"$3\" = --output-format ] && [ \"$4\" = json ]; then\n  printf '%s\\n' '"+agyUsagePayload+"'\n  exit 0\nfi\nexit 2\n")
		node := f.StartNode(t, "usage-agy", fx.Env("OP_USAGE_POLL", "on"), fx.Env("PATH", pathEnv))
		r := node.Op(t, "usage", "--json")
		if r.Exit != 0 {
			t.Fatalf("usage --json: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		var doc struct {
			Tools []struct {
				Tool    string `json:"tool"`
				Label   string `json:"label"`
				TakenAt int64  `json:"taken_at"`
				Stale   *bool  `json:"stale"`
				Windows []struct {
					Name     string  `json:"name"`
					Label    string  `json:"label"`
					Used     float64 `json:"used"`
					ResetsAt *int64  `json:"resets_at"`
				} `json:"windows"`
			} `json:"tools"`
		}
		r.JSON(t, &doc)
		want := []struct {
			name, label string
			used        float64
			resetsAt    int64
		}{
			{"gemini-weekly", "Gemini weekly", 0.06, 1796070978},
			{"gemini-5h", "Gemini 5 hr", 0.24, 1795484178},
			{"3p-weekly", "3p weekly", 0, 0},
			{"3p-5h", "3p 5 hr", 0, 0},
		}
		found := false
		for _, tool := range doc.Tools {
			if tool.Tool != "agy" {
				continue
			}
			found = true
			if tool.Label != "Antigravity" || tool.Stale != nil {
				t.Fatalf("agy label=%q stale=%v, want Antigravity / omitted: %s", tool.Label, tool.Stale, r.Stdout)
			}
			if d := time.Since(time.Unix(tool.TakenAt, 0)); tool.TakenAt == 0 || d > time.Minute || d < -time.Minute {
				t.Fatalf("agy taken_at %d unset or not recent: %s", tool.TakenAt, r.Stdout)
			}
			if len(tool.Windows) != len(want) {
				t.Fatalf("agy windows %d, want %d: %s", len(tool.Windows), len(want), r.Stdout)
			}
			for i, w := range want {
				got := tool.Windows[i]
				if got.Name != w.name || got.Label != w.label || got.Used != w.used {
					t.Fatalf("window[%d] = %+v, want %+v: %s", i, got, w, r.Stdout)
				}
				if w.resetsAt > 0 && (got.ResetsAt == nil || *got.ResetsAt != w.resetsAt) {
					t.Fatalf("window[%d] resets_at = %v, want %d: %s", i, got.ResetsAt, w.resetsAt, r.Stdout)
				}
				if w.resetsAt == 0 && got.ResetsAt != nil {
					t.Fatalf("window[%d] resets_at = %d, want omitted: %s", i, *got.ResetsAt, r.Stdout)
				}
			}
		}
		if !found {
			t.Fatalf("agy missing from tools: %s", r.Stdout)
		}
		txt := node.Op(t, "usage")
		if txt.Exit != 0 {
			t.Fatalf("usage: exit %d: %s%s", txt.Exit, txt.Stdout, txt.Stderr)
		}
		wantLines := "agy  gemini-weekly  0% used  resets 2026-11-30T20:36:18Z\nagy  gemini-5h  0% used  resets 2026-11-24T01:36:18Z\nagy  3p-weekly  0% used\nagy  3p-5h  0% used"
		var gotLines []string
		for _, ln := range strings.Split(strings.TrimSpace(txt.Stdout), "\n") {
			if strings.HasPrefix(ln, "agy ") {
				gotLines = append(gotLines, ln)
			}
		}
		if strings.Join(gotLines, "\n") != wantLines {
			t.Fatalf("agy text lines:\n%s\nwant:\n%s", strings.Join(gotLines, "\n"), wantLines)
		}
	})

	t.Run("not-logged-in", func(t *testing.T) {
		pathEnv := stubPath(t, "printf 'Authentication required. Please visit the URL to log in:\\n' >&2\nexec sleep 60\n")
		node := f.StartNode(t, "usage-agy-out", fx.Env("OP_USAGE_POLL", "on"), fx.Env("PATH", pathEnv))
		start := time.Now()
		r := node.Op(t, "usage", "--json")
		if elapsed := time.Since(start); r.Exit != 0 || elapsed >= 5*time.Second {
			t.Fatalf("usage --json: exit %d in %s (want exit 0, <5s): %s%s", r.Exit, elapsed, r.Stdout, r.Stderr)
		}
		var doc struct {
			Tools []struct {
				Tool string `json:"tool"`
			} `json:"tools"`
		}
		r.JSON(t, &doc)
		seen := map[string]bool{}
		for _, tool := range doc.Tools {
			seen[tool.Tool] = true
		}
		if !seen["claude"] || !seen["codex"] || seen["agy"] {
			t.Fatalf("tools %v when agy is not logged in, want claude and codex only: %s", doc.Tools, r.Stdout)
		}
		if txt := node.Op(t, "usage"); txt.Exit != 0 || strings.Contains(txt.Stdout, "agy") {
			t.Fatalf("usage text: exit %d, want agy omitted: %s%s", txt.Exit, txt.Stdout, txt.Stderr)
		}
	})

	t.Run("pause-when-unwatched", func(t *testing.T) {
		count := filepath.Join(t.TempDir(), "count")
		pathEnv := stubPath(t, `[ "$2" = /usage ] || exit 2; echo >> `+count+`; printf '{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Models","buckets":[{"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":0.%02d,"reset_time":"2026-11-24T01:36:18Z"}]}]}}}\n' $((100 - $(wc -l < `+count+`)))`+"\n")
		node := f.StartNode(t, "usage-agy-pause", fx.Env("OP_USAGE_POLL", "on"), fx.Env("OP_USAGE_INTERVAL", "100ms"), fx.Env("PATH", pathEnv))
		calls := func() int { b, _ := os.ReadFile(count); return strings.Count(string(b), "\n") }
		agyUsed := func(b []byte) float64 {
			var d struct {
				Tools []struct {
					Tool    string
					Windows []struct{ Used float64 }
				}
			}
			json.Unmarshal(b, &d)
			for _, x := range d.Tools {
				if x.Tool == "agy" && len(x.Windows) == 1 {
					return x.Windows[0].Used
				}
			}
			return -1
		}
		jobRun := func() int { // agy calls in one run; a failed run counts as calls
			n, r := calls(), node.Op(t, "node", "jobs", "run", "usage")
			return calls() - n + 100*r.Exit
		}
		fresh := func() {
			n := calls()
			r := node.Op(t, "usage", "--json")
			if u := agyUsed([]byte(r.Stdout)); r.Exit != 0 || u <= float64(n) {
				t.Fatalf("usage --json: exit %d, agy used %v after %d calls, want a fresh reading: %s%s", r.Exit, u, n, r.Stdout, r.Stderr)
			}
		}
		if d := jobRun(); d != 0 {
			t.Fatalf("jobs run usage before any query: %d agy calls, want 0", d)
		}
		fresh()
		fx.Eventually(t, 10*time.Second, func() bool { return jobRun() == 0 })

		cred, _ := os.ReadFile(node.Credential)
		pipe := exec.Command(fx.Bin("op"), "node", "pipe")
		pipe.Env = append(os.Environ(), "HOME="+node.Home, "OP_CREDENTIAL="+strings.TrimSpace(string(cred)))
		in, _ := pipe.StdinPipe()
		out, _ := pipe.StdoutPipe()
		if err := pipe.Start(); err != nil {
			t.Fatal(err)
		}
		defer time.AfterFunc(30*time.Second, func() { pipe.Process.Kill() }).Stop()
		in.Write([]byte(`{"id":"1","type":"request","method":"hello","params":{"proto":9,"min_proto":9,"op_version":"","commit":""}}` + "\n" + `{"id":"2","type":"request","method":"usage","params":{"follow":true}}` + "\n"))
		var seen []float64
		for sc := bufio.NewScanner(out); len(seen) < 2 && sc.Scan(); {
			var fr struct {
				ID, Type string
				Event    json.RawMessage
			}
			if json.Unmarshal(sc.Bytes(), &fr) == nil && fr.ID == "2" && fr.Type == "event" && (seen == nil || agyUsed(fr.Event) != seen[0]) {
				seen = append(seen, agyUsed(fr.Event))
			}
		}
		if len(seen) < 2 || seen[0] < 0 {
			t.Fatalf("follow events: agy used %v, want a reading then a changed one", seen)
		}
		in.Close()
		pipe.Wait()
		fx.Eventually(t, 10*time.Second, func() bool { return jobRun() == 0 })
		quiet := time.Now() // every vendor round had finished: a job run waits for the one in progress
		fx.Eventually(t, time.Second, func() bool { return time.Since(quiet) >= 100*time.Millisecond })
		fresh()
	})
}
