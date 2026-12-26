package main

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestPhases(t *testing.T) {
	jobs := []job{{pkg: "./e2e/smoke"}, {pkg: "./e2e/page/serial/ops"}, {pkg: "./e2e/page/shell"}, {pkg: "barelyworkingcode/operator/e2e/page/pane"}, {pkg: "./e2e/verbs/meta"}}
	cli, par, ser := phases(jobs)
	if !reflect.DeepEqual(cli, []int{0, 4}) || !reflect.DeepEqual(par, []int{2, 3}) || !reflect.DeepEqual(ser, []int{1}) {
		t.Fatalf("cli %v par %v serial %v", cli, par, ser)
	}
	if !isPasskeyPkg("./e2e/page/serial/passkey") || isPasskeyPkg("./e2e/verbs/passkey") {
		t.Fatal("passkey detection")
	}

	// the two parts of a page package run each of its tests once
	t.Chdir("../../..")
	pane := []job{{pkg: "./e2e/page/pane"}}
	parts := splitPage([]phase{{0, []string{"pane.test", "-test.v"}}}, pane)
	if len(parts) != 2 {
		t.Fatalf("parts %v", parts)
	}
	runA := regexp.MustCompile(parts[0].args[len(parts[0].args)-1])
	skipB := regexp.MustCompile(parts[1].args[len(parts[1].args)-1])
	names := lastTests("./e2e/page/pane")
	files, _ := filepath.Glob("e2e/page/pane/*_test.go")
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for _, m := range testFunc.FindAllStringSubmatch(string(b), -1) {
			if !slices.Contains(names, m[1]) && runA.MatchString(m[1]) == !skipB.MatchString(m[1]) {
				t.Errorf("%s runs in both parts or neither", m[1])
			}
		}
	}
}

func TestPagePackageNeverRunsOnTheHost(t *testing.T) {
	t.Setenv("PATH", "")
	code, err := cmdRun([]string{"--pkg", "./e2e/page/frontend"})
	if err == nil || code == 0 || !strings.Contains(err.Error(), "page tests run in the box") {
		t.Fatalf("code %d err %v", code, err)
	}
	if err := checkPage([]job{{pkg: "./e2e/smoke"}}, "no-such-runtime"); err != nil {
		t.Fatalf("a CLI package needs no page check: %v", err)
	}
}

func TestPageLanes(t *testing.T) {
	const gib = int64(1 << 30)
	for _, c := range []struct {
		name   string
		netw   string
		mem    int64
		wantK  int
		reason bool
	}{
		{"enough memory", "loop", 6 * gib, 2, false},
		{"tailscale", "tailscale", 6 * gib, 2, false},
		{"low memory", "loop", 3 * gib, 1, true},
	} {
		k, reason := pageLanes(2, 3, c.netw, c.mem)
		if k != c.wantK || (reason != "") != c.reason {
			t.Errorf("%s: k %d reason %q", c.name, k, reason)
		}
	}
}

func TestPlanInPlaceLanes(t *testing.T) {
	const gib = int64(1 << 30)
	for _, c := range []struct {
		name            string
		lanes, ncli, np int
		wire            bool
		capVal          int64
		mem             int64
		cliK, pageK     int
		parallel        bool
	}{
		{"two lanes parallel", 2, 51, 3, false, -1, 6 * gib, 2, 2, true},
		{"three lanes no cap 8 GiB", 3, 51, 3, false, -1, 8 * gib, 2, 3, true},
		{"three lanes pids cap 1024 16 GiB", 3, 51, 3, false, 1024, 16 * gib, 2, 3, true},
		{"three lanes pids cap 512 16 GiB", 3, 51, 3, false, 512, 16 * gib, 2, 2, true},
		{"three lanes 6 GiB", 3, 51, 3, false, -1, 6 * gib, 2, 2, true},
		{"cli only", 3, 51, 0, false, -1, 8 * gib, 3, 0, false},
		{"page only", 2, 0, 3, false, -1, 6 * gib, 0, 2, false},
		{"low memory runs sequentially", 2, 50, 3, false, -1, 4 * gib, 2, 2, false},
		{"one lane", 1, 51, 3, false, -1, 16 * gib, 1, 1, false},
		{"wire", 2, 51, 3, true, -1, 16 * gib, 1, 1, false},
	} {
		lanes := lanesFit(c.lanes, c.capVal, c.mem)
		cliK, pageK, par, reason := planInPlaceLanes(lanes, c.ncli, c.np, "loop", c.wire, c.mem)
		if cliK != c.cliK || pageK != c.pageK || par != c.parallel {
			t.Errorf("%s: got %d %d %v", c.name, cliK, pageK, par)
		}
		if strings.HasPrefix(c.name, "low memory") && reason == "" {
			t.Errorf("%s: no reason given", c.name)
		}
	}
}

func TestOrderCLI(t *testing.T) {
	pkgs := []string{"./e2e/smoke", "./e2e/verbs/node", "./e2e/journeys", "./e2e/verbs/meta", "./e2e/verbs/host", "./e2e/verbs/goal", "./e2e/verbs/nodeupgrade"}
	var jobs []job
	var cli []phase
	for i, p := range pkgs {
		jobs = append(jobs, job{pkg: p})
		cli = append(cli, phase{ni: i})
	}
	var got []string
	for _, p := range orderCLI(cli, jobs) {
		got = append(got, jobs[p.ni].pkg)
	}
	want := []string{"./e2e/journeys", "./e2e/verbs/host", "./e2e/verbs/nodeupgrade", "./e2e/verbs/node", "./e2e/verbs/goal", "./e2e/smoke", "./e2e/verbs/meta"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}
