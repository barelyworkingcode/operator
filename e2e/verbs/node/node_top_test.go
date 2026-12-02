// Package node holds the verb tests of internal/cli/node and internal/node.
package node

// verb: node top
// owns: internal/cli/node/node_top.go, internal/node/stats.go, internal/workers/workers.go

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

func TestNodeTopOK(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	r := f.Node(0).Op(t, "node", "top", "--json")
	if r.Exit != 0 {
		t.Fatalf("exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var d struct {
		Peers   []struct{ Name string }
		Workers string
	}
	r.JSON(t, &d)
	if d.Workers != "host" {
		t.Fatalf("workers %q, want host in %s", d.Workers, r.Stdout)
	}
	have := map[string]bool{}
	for _, p := range d.Peers {
		have[p.Name] = true
	}
	for _, i := range []int{1, 2} {
		if name := f.Node(i).Name; !have[name] {
			t.Fatalf("peer %s missing in %s", name, r.Stdout)
		}
	}
}

// evidence: chief node OOM-killed at 7.5 GB anon RSS from full out.jsonl reads on turn end and transcript polls.
func TestNodeTopMemLargeJournalOK(t *testing.T) {
	t.Parallel()
	n := fx.Load(t).StartNode(t, "op4", fx.NoJoin())
	n.StartChief(t)
	must := func(what string, args ...string) fx.Result {
		t.Helper()
		r := n.Op(t, args...)
		if r.Exit != 0 {
			t.Fatalf("%s: exit %d: %s%s", what, r.Exit, r.Stdout, r.Stderr)
		}
		return r
	}
	readMem := func() (uint64, uint64, uint64) {
		t.Helper()
		var d struct {
			Mem struct {
				HeapBytes       uint64 `json:"heap_bytes"`
				SysBytes        uint64 `json:"sys_bytes"`
				AllocBytesTotal uint64 `json:"alloc_bytes_total"`
			} `json:"mem"`
		}
		must("node top", "node", "top", "--json").JSON(t, &d)
		return d.Mem.HeapBytes, d.Mem.SysBytes, d.Mem.AllocBytesTotal
	}
	toolPair := func(id, cmd, out string) string {
		return fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":%q}}]}}`+"\n"+
			`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":%q}]}}`+"\n", id, cmd, id, out)
	}

	dir := t.TempDir()
	padPath := filepath.Join(dir, "pad.jsonl")
	padLine := `{"type":"op_pad","pad":"` + strings.Repeat("x", 65536) + `"}` + "\n"
	if err := os.WriteFile(padPath, []byte(toolPair("tu-pad", "echo pad", "pad")+strings.Repeat(padLine, 1600)), 0o644); err != nil {
		t.Fatal(err)
	}
	must("send pad", "send", "chief", "standin journal "+padPath)
	must("wait pad", "wait", "chief", "--timeout", "60s")
	heap, sys, allocA := readMem()
	if heap == 0 || sys == 0 || allocA == 0 {
		t.Fatalf("node top mem has zero field: heap=%d sys=%d alloc=%d", heap, sys, allocA)
	}

	turn2Path := filepath.Join(dir, "turn2.jsonl")
	if err := os.WriteFile(turn2Path, []byte(toolPair("tu-g", "echo g", "done")), 0o644); err != nil {
		t.Fatal(err)
	}
	must("send turn 2", "send", "chief", "standin journal "+turn2Path)
	var waitDoc struct{ Reply string }
	must("wait turn 2", "wait", "chief", "--json", "--timeout", "60s").JSON(t, &waitDoc)
	if strings.TrimSpace(waitDoc.Reply) == "" {
		t.Fatalf("wait turn 2 reply empty")
	}
	const maxDelta uint64 = 32 << 20
	_, _, allocB := readMem()
	t.Logf("alloc delta turn end (B-A): %d bytes (%.2f MiB)", allocB-allocA, float64(allocB-allocA)/(1<<20))
	if allocB < allocA || allocB-allocA >= maxDelta {
		t.Fatalf("turn-end alloc delta %d bytes (B=%d, A=%d), want < %d", allocB-allocA, allocB, allocA, maxDelta)
	}

	toolCount := 0
	for dec := json.NewDecoder(strings.NewReader(must("topic log", "topic", "log", "general", "--json").Stdout)); dec.More(); {
		var row struct{ Kind string }
		if err := dec.Decode(&row); err != nil {
			t.Fatalf("topic log json: %v", err)
		}
		if row.Kind == "tool" {
			toolCount++
		}
	}
	if toolCount != 2 {
		t.Fatalf("topic log general has %d tool lines, want 2", toolCount)
	}

	type trEntry struct {
		N          int
		ID, Output string
	}
	pipeTranscript := func(paramsJSON string) []trEntry {
		t.Helper()
		reqs := `{"id":"1","type":"request","method":"hello","params":{"proto":9,"min_proto":9,"op_version":"","commit":""}}` + "\n" +
			`{"id":"2","type":"request","method":"transcript","params":` + paramsJSON + "}\n"
		r := n.OpStdin(t, reqs, "node", "pipe")
		if r.Exit != 0 {
			t.Fatalf("node pipe transcript: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
		}
		for dec := json.NewDecoder(strings.NewReader(r.Stdout)); dec.More(); {
			var f struct {
				ID, Type string
				Result   struct{ Entries []trEntry }
			}
			if dec.Decode(&f) == nil && f.ID == "2" && f.Type == "response" {
				return f.Result.Entries
			}
		}
		t.Fatalf("node pipe transcript failed: %s", r.Stdout)
		return nil
	}
	entries := pipeTranscript(`{"name":"chief","limit":200,"raw":true,"fold_subagents":true}`)
	toolN := 0
	for _, e := range entries {
		if e.ID == "tu-g" {
			toolN = e.N
			break
		}
	}
	if toolN == 0 {
		t.Fatalf("transcript poll missing entry with id tu-g: %+v", entries)
	}
	callEntries := pipeTranscript(fmt.Sprintf(`{"name":"chief","call":%d}`, toolN))
	if len(callEntries) != 1 || strings.TrimSpace(callEntries[0].Output) == "" {
		t.Fatalf("transcript call %d output empty: %+v", toolN, callEntries)
	}
	_, _, allocC := readMem()
	t.Logf("alloc delta transcript poll+call (C-B): %d bytes (%.2f MiB)", allocC-allocB, float64(allocC-allocB)/(1<<20))
	if allocC < allocB || allocC-allocB >= maxDelta {
		t.Fatalf("transcript alloc delta %d bytes (C=%d, B=%d), want < %d", allocC-allocB, allocC, allocB, maxDelta)
	}
}
