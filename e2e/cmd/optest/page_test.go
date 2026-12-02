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
		{"tailscale", "tailscale", false, 6 * gib, 1, true},
		{"kvm", "loop", true, 6 * gib, 1, true},
		{"low memory", "loop", false, 3 * gib, 1, true},
	} {
		k, reason := pageLanes(2, 3, c.netw, c.kvm, c.mem)
		if k != c.wantK || (reason != "") != c.reason {
			t.Errorf("%s: k %d reason %q", c.name, k, reason)
		}
	}
}
