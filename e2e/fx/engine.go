package fx

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// EngineCall is one line of the fake engine's calls.jsonl.
type EngineCall struct {
	Bin  string   `json:"bin"`
	Args []string `json:"args"`
	By   string   `json:"by"`
}

// mutating reports whether a call changes the engine. Reads are left out: how often op polls is not its contract.
func (c EngineCall) mutating() bool {
	if len(c.Args) == 0 {
		return false
	}
	switch c.Args[0] {
	case "build", "create", "run", "start", "stop", "rm", "rmi", "exec":
		return true
	case "volume":
		return len(c.Args) > 1 && (c.Args[1] == "create" || c.Args[1] == "rm")
	case "image", "container":
		return len(c.Args) > 1 && c.Args[1] == "rm"
	}
	return false
}

// EngineCalls returns, in call order, the mutating engine calls an op process made
// (By has prefix "op", or is bash, the shell of a driver script) whose args contain any of names as a substring.
func EngineCalls(t testing.TB, names ...string) []EngineCall {
	t.Helper()
	f, err := os.Open(filepath.Join(Root(), "engine", "calls.jsonl"))
	if err != nil {
		t.Fatalf("engine calls: %v", err)
	}
	defer f.Close()
	var calls []EngineCall
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var c EngineCall
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatalf("engine calls: %v: %s", err, sc.Text())
		}
		if !(strings.HasPrefix(c.By, "op") || c.By == "bash") || !c.mutating() {
			continue
		}
		if slices.ContainsFunc(c.Args, func(a string) bool {
			return slices.ContainsFunc(names, func(n string) bool { return strings.Contains(a, n) })
		}) {
			calls = append(calls, c)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("engine calls: %v", err)
	}
	return calls
}

var (
	goldenTime  = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`)
	goldenHex   = regexp.MustCompile(`[0-9a-f]{12,}`)
	goldenBuild = regexp.MustCompile(`[^ ]*/op-build-[0-9]+`) // op makes a fresh build folder in its temp folder for every build
)

// Golden fails t unless the calls, normalised one per line, equal strings.TrimSpace(want).
// On a mismatch it prints the received text in full, so it can be pasted into the golden file.
func Golden(t testing.TB, want string, calls []EngineCall, repl map[string]string) {
	t.Helper()
	keys := make([]string, 0, len(repl))
	for k := range repl {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int { return len(b) - len(a) })
	lines := make([]string, 0, len(calls))
	for _, c := range calls {
		l := strings.Join(append([]string{c.Bin}, c.Args...), " ")
		for _, k := range keys {
			l = strings.ReplaceAll(l, k, repl[k])
		}
		l = strings.ReplaceAll(l, Root(), "<root>")
		l = goldenBuild.ReplaceAllString(l, "<tmp>/op-build-<n>")
		l = goldenTime.ReplaceAllString(l, "<time>")
		l = goldenHex.ReplaceAllString(l, "<hex>")
		lines = append(lines, strings.TrimRight(l, " "))
	}
	if got := strings.Join(lines, "\n"); got != strings.TrimSpace(want) {
		t.Errorf("engine calls differ from the golden text; received:\n%s\nwant:\n%s", got, strings.TrimSpace(want))
	}
}
