package main

import (
	"reflect"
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
		kvm    bool
		mem    int64
		wantK  int
		reason bool
	}{
		{"enough memory", "loop", false, 6 * gib, 2, false},
		{"tailscale", "tailscale", false, 6 * gib, 2, false},
		{"kvm", "loop", true, 6 * gib, 1, true},
		{"low memory", "loop", false, 3 * gib, 1, true},
	} {
		k, reason := pageLanes(2, 3, c.netw, c.kvm, c.mem)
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
		kvm, wire       bool
		mem             int64
		cliK, pageK     int
		parallel        bool
	}{
		{"two lanes parallel", 2, 51, 3, false, false, 6 * gib, 2, 2, true},
		{"three lanes capped at 2+2", 3, 51, 3, false, false, 16 * gib, 2, 2, true},
		{"cli only", 3, 51, 0, false, false, 6 * gib, 3, 0, false},
		{"page only", 2, 0, 3, false, false, 6 * gib, 0, 2, false},
		{"low memory runs sequentially", 2, 50, 3, false, false, 4 * gib, 2, 2, false},
		{"one lane", 1, 51, 3, false, false, 16 * gib, 1, 1, false},
		{"kvm", 2, 51, 3, true, false, 16 * gib, 1, 1, false},
		{"wire", 2, 51, 3, false, true, 16 * gib, 1, 1, false},
	} {
		cliK, pageK, par, reason := planInPlaceLanes(c.lanes, c.ncli, c.np, "loop", c.kvm, c.wire, c.mem)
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
