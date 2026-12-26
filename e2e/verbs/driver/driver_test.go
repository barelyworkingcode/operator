package driver

// verb: start
// owns: internal/cli/host/host_node.go, internal/cli/hostenv/runtime.go, internal/cli/start/container.go, internal/fleet/bundle.go, internal/fleet/service.go

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
)

// evidence: docs/CLI.md describes warm driver-backed workers, slot pressure and refresh.
func TestDriverLifecycleAndPinning(t *testing.T) {
	t.Parallel()
	f := fx.Load(t)
	chief, peer := f.StartNode(t, "driver-chief", fx.NoJoin()), f.StartNode(t, "driver-host", fx.NoJoin())
	net := filepath.Join(t.TempDir(), "net")
	chief.MustOp(t, "node", "join", "--loop", net, "--name", chief.Name, "--tag", "tag:op-chief")
	peer.MustOp(t, "node", "join", "--loop", net, "--name", peer.Name, "--tag", "tag:op")
	chief.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(chief.Home, "chief"))
	chief.MustOp(t, "start", "chief")
	chief.MustOp(t, "container", "add", "node", peer.Name)
	driverDir := filepath.Join(chief.Home, ".op", "drivers")
	if err := os.MkdirAll(driverDir, 0o700); err != nil {
		t.Fatal(err)
	}
	vmDir := filepath.Join(fx.Root(), fx.Name(t, "vm"))
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	script := fmt.Sprintf("#!/bin/sh\nset -eu\nroot=%q\nop=%q\nstandin=%q\narch=%q\n", vmDir, fx.Bin("op"), f.Standin, runtime.GOARCH) + fakeVM
	driverPath := filepath.Join(driverDir, "fake")
	write(driverPath, script)
	if r := chief.Op(t, "node", "set", peer.Name, "--isolation", "vm", "--offers", "vm=driver:missing", "--json"); r.Exit != 2 {
		t.Fatalf("missing driver: exit %d, want 2: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	var offer struct{ Offers map[string]string }
	chief.MustOpJSON(t, &offer, "node", "set", peer.Name, "--isolation", "vm", "--offers", "vm=driver:fake", "--json")
	if offer.Offers["vm"] != "driver:fake" {
		t.Fatalf("node set: got offers %v", offer.Offers)
	}
	sync := func(body string) {
		t.Helper()
		chief.MustOp(t, "node", "sync", peer.Name)
		hash := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
		got, err := os.ReadFile(filepath.Join(peer.Home, ".op", "cache", "drivers", "fake-"+hash[:16]))
		if err != nil || string(got) != body {
			t.Fatalf("peer did not receive driver version %s: %v", hash[:16], err)
		}
	}
	sync(script)
	for _, project := range []string{"p1", "p2"} {
		repo, _ := fx.GitRepo(t, true)
		chief.MustOp(t, "project", "create", project, "--scope", "local", "--node", peer.Name, "--dir", repo, "--tool", "claude")
	}
	script += "\n# Edited driver\n"
	write(driverPath, script)
	sync(script)
	peer.MustOp(t, "node", "set", "max-workers", "1")
	t.Cleanup(func() {
		cmd := exec.Command(driverPath, "cleanup")
		if err := cmd.Run(); err != nil {
			t.Errorf("cleanup fake VMs: %v", err)
		}
	})
	startArgs := func(project, session string, flags ...string) []string {
		return append([]string{"start", "local", "claude", "--project", project, "--name", session, "--json"}, flags...)
	}
	start := func(project, session string, flags ...string) string {
		t.Helper()
		var started struct{ Host, Name string }
		peer.MustOpJSON(t, &started, startArgs(project, session, flags...)...)
		if started.Host == "" || started.Host == "local" || started.Name != session {
			t.Fatalf("worker did not start in a VM: %+v", started)
		}
		return started.Host
	}
	stop := func(host, session string) { peer.MustOp(t, "stop", host+"/"+session) }
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	p1 := start("p1", "first")
	stop(p1, "first")
	disk := filepath.Join(vmDir, p1, "disk")
	write(disk, "warm")
	if host := start("p1", "second"); host != p1 {
		t.Fatalf("second p1 worker ran in %s, want pinned VM %s", host, p1)
	}
	stop(p1, "second")
	stop(start("p2", "third"), "third")
	var idle struct{ State string }
	peer.MustOpJSON(t, &idle, "container", "show", p1, "--json")
	if idle.State != "stopped" {
		t.Fatalf("p1 VM after starting p2: got %q, want stopped", idle.State)
	}
	if host := start("p1", "resumed"); host != p1 || read(filepath.Join(vmDir, p1, "boot-mode")) != "resume\n" {
		t.Fatalf("stopped p1 VM %s was not resumed (start returned %s)", p1, host)
	}
	if r := peer.Op(t, startArgs("p2", "blocked")...); r.Exit != 5 || !strings.Contains(r.Stdout+r.Stderr, p1+"/resumed") {
		t.Fatalf("start at the limit with p1 busy: want exit 5 naming %s/resumed, got %d: %s%s", p1, r.Exit, r.Stdout, r.Stderr)
	}
	if r := peer.Op(t, startArgs("p1", "refresh-live", "--refresh")...); r.Exit != 1 {
		t.Fatalf("refresh with live session: exit %d, want 1: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	if got := read(disk); got != "warm" {
		t.Fatalf("resume or refused refresh changed p1 disk: %q", got)
	}
	oldDigest := read(filepath.Join(vmDir, p1, "host-key-sha256"))
	stop(p1, "resumed")
	fresh := start("p1", "refreshed", "--refresh")
	stop(fresh, "refreshed")
	if _, err := os.Stat(disk); !os.IsNotExist(err) {
		t.Fatalf("refresh kept the old VM disk at %s: %v", p1, err)
	}
	if fresh == p1 {
		// The fresh row can reuse the old name. Its public bootstrap digest identifies the new row.
		if read(filepath.Join(vmDir, fresh, "host-key-sha256")) == oldDigest {
			t.Fatal("refresh reused the old host row")
		}
	} else if r := peer.Op(t, "container", "show", p1, "--json"); r.Exit != 3 {
		t.Fatalf("old host after refresh: exit %d, want 3: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
	orphan := filepath.Join(vmDir, "orphan")
	if err := os.Mkdir(orphan, 0o700); err != nil {
		t.Fatal(err)
	}
	body := strings.ReplaceAll(read(filepath.Join(vmDir, fresh, "status")), fresh, "orphan")
	orphanState := filepath.Join(orphan, "status")
	write(orphanState, strings.ReplaceAll(body, `"running"`, `"exited", "finished_at":"2000-01-01T00:00:00Z"`))
	var sweep struct{ Containers []struct{ Name string } }
	peer.MustOpJSON(t, &sweep, "node", "sweep", "--older-than", "0s", "--json")
	if !slices.ContainsFunc(sweep.Containers, func(item struct{ Name string }) bool { return item.Name == "orphan" }) {
		t.Fatalf("node sweep missed the driver orphan: %v", sweep.Containers)
	}
	if _, err := os.Stat(orphanState); !os.IsNotExist(err) {
		t.Fatalf("node sweep left orphan backing state: %v", err)
	}

	script = strings.Replace(script, `"isolation":"vm",`, `"isolation":"vm","build":true,`, 1)
	write(driverPath, script)
	sync(script)
	chief.MustOp(t, "project", "set", "p2", "--cpus", "5", "--memory", "5g", "--env-tool", "jq=latest")
	chief.MustOp(t, "node", "sync", peer.Name)
	var shown struct {
		EnvHash string `json:"env_hash"`
	}
	chief.MustOpJSON(t, &shown, "project", "show", "p2", "--json")
	if shown.EnvHash == "" {
		t.Fatalf("project show p2: env_hash empty")
	}
	envHost := start("p2", "env1", "--refresh")
	tmpl, res := read(filepath.Join(vmDir, envHost, "template")), read(filepath.Join(vmDir, envHost, "resources"))
	if !strings.HasPrefix(tmpl, "op-env-p2:") || res != `{"cpus":5,"memory":"5g"}`+"\n" {
		t.Fatalf("driver up after build: template=%q resources=%q, want op-env-p2:<hash> and cpus 5 memory 5g", tmpl, res)
	}
	wantRef := strings.TrimSpace(tmpl)
	if n := strings.Count(read(filepath.Join(vmDir, "builds")), wantRef+"\n"); n != 1 {
		t.Fatalf("build count for %s: got %d, want 1", wantRef, n)
	}
	stop(envHost, "env1")
	// A project with no env of its own builds the default env on a build-capable driver and runs from it.
	defHost := start("p1", "def1", "--refresh")
	defRef := strings.TrimSpace(read(filepath.Join(vmDir, defHost, "template")))
	if !strings.HasPrefix(defRef, "op-env-p1:") || !strings.Contains(read(filepath.Join(vmDir, "builds")), defRef+"\n") {
		t.Fatalf("env-less p1 after build: up template %q, builds %q, want a built op-env-p1 ref", defRef, read(filepath.Join(vmDir, "builds")))
	}
	stop(defHost, "def1")
}

const fakeVM = `
export PATH="$PATH:/usr/sbin:/sbin"
stop() {
    if [ -f "$1/pid" ]; then
        kill "$(cat "$1/pid")" 2>/dev/null || :
        cat "$1/done" >/dev/null
        rm "$1/pid" "$1/out" "$1/ready" "$1/done"
    fi
}
state() {
    jq --arg state "$1" '.state = $state' "$vm/status" | tee "$vm/next"
    mv "$vm/next" "$vm/status"
}
case "$1" in
    cleanup) for vm in "$root"/*; do stop "$vm"; done; exit;;
    pipe)
        vm="$root/$2"; shift 2
        export HOME="$vm"
        in="$vm/pipe-in.$$"
        trap 'rm -f "$in"' EXIT
        mkfifo "$in"
        "$op" node pipe "$@" <"$in" &
        guest=$!
        exec 3>"$in"
        # The guest shares the host filesystem, so keep its git work off /work and /mirror.
        while IFS= read -r line; do
            case $(printf '%s' "$line" | jq -r '.method // ""') in
                worker.clone) printf '%s' "$line" | jq -c '{id,type:"response",result:{}}';;
                worker.status) printf '%s' "$line" | jq -c '{id,type:"response",result:{files:0,checked:true}}';;
                start) printf '%s' "$line" | jq -c --arg d "$vm/work" 'if .params.dir == "/work" then .params.dir = $d else . end' >&3;;
                *) printf '%s\n' "$line" >&3;;
            esac
        done
        exec 3>&-
        wait "$guest";;
esac
body=$(cat)
name=$(echo "$body" | jq -r '.name // ""')
vm="$root/$name"
case "$1" in
    info) echo '{"api_version":1,"isolation":"vm","arch":"'"$arch"'"}';;
    build)
        ref=$(echo "$body" | jq -er '.ref')
        echo "$ref" >>"$root/builds"
        jq -n --arg image "$ref" '{image:$image}';;
    up)
        mkdir -p "$vm/work" "$vm/bin"
        ln -sf "$standin" "$vm/bin/claude"
        # The node finds tools through a login shell, which resets PATH.
        echo 'export PATH="$HOME/bin:$PATH"' >"$vm/.profile"
        export HOME="$vm" OP_CONTAINER=1 SHELL=/bin/sh
        if [ ! -f "$vm/pid" ]; then
            if echo "$body" | jq -e '.resume == true' >/dev/null; then
                echo resume >"$vm/boot-mode"
            else
                echo create >"$vm/boot-mode"
                echo "$body" | jq -er '.host_key_sha256' >"$vm/host-key-sha256"
                echo "$body" | jq -r '.template' >"$vm/template"
                echo "$body" | jq -c '{cpus,memory}' >"$vm/resources"
                echo "$body" | jq -er '.mounts[] | select(.target == "/mirror").source' >"$vm/source"
            fi
            export OP_HOST_KEY_SHA256=$(cat "$vm/host-key-sha256")
            mkfifo "$vm/out" "$vm/ready" "$vm/done"
            { IFS= read -r line || :; echo "$line" >"$vm/ready"; cat; echo done >"$vm/done"; } <"$vm/out" >"$vm/boot" 2>&1 &
            PATH="$vm/bin:$PATH" "$op" node up --foreground >"$vm/out" 2>"$vm/err" &
            echo "$!" >"$vm/pid"
            IFS= read -r line <"$vm/ready"
            case "$line" in
                'node running, pid '*) ;;
                *) cat "$vm/err" >&2; exit 1;;
            esac
        fi
        if [ ! -f "$vm/status" ]; then
            echo "$body" | jq '{name,image,labels,state:"running"}' >"$vm/status"
        fi
        state running;;
    stop) stop "$vm"; state stopped;;
    destroy) stop "$vm"; rm -rf "$vm"; jq -n --arg name "$name" '{name:$name,destroyed:true}';;
    status) [ -f "$vm/status" ] || exit 4; cat "$vm/status";;
    list) find "$root" -mindepth 2 -maxdepth 2 -name status -exec cat {} + 2>/dev/null | jq -s .;;
    *) exit 1;;
esac
`
