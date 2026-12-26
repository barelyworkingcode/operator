package execdriver_test

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/container"
	"barelyworkingcode/operator/internal/container/execdriver"
	"barelyworkingcode/operator/internal/driver"
)

func TestExecDriverContract(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "drivers", "fake")
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	script := []byte(`#!/bin/sh
set -eu
if [ "$1" = pipe ]; then
    [ "$#" = 3 ] && [ "$2" = worker ] && [ "$3" = --attach ] || exit 1
    dd bs=1 count=5 status=none
    printf 'connecting to worker\nworker unavailable\n\n' >&2
    exit 7
fi
body=$(cat)
echo "$body" | jq -e '.api_version == 1' >/dev/null
case "$1" in
    info) echo '{"api_version":1,"isolation":"vm","arch":"arm64","build":true}';;
    build)
        echo "$body" | jq -e '.ref == "op-env-demo:0123456789ab" and .hash == "0123456789ab" and .os == "linux" and .arch == "arm64" and .op_bin == "/bin/op" and .spec.name == "demo" and .spec.base.linux == "debian:trixie-slim" and .spec.tools.go == "1.27.4" and .spec.setup.linux[0] == "apt-get update"' >/dev/null
        echo '{"image":"op-env-demo:0123456789ab"}';;
    up)
        if echo "$body" | jq -e '.resume == true' >/dev/null; then
            echo "$body" | jq -e '. == {api_version:1,name:"worker",resume:true}' >/dev/null
            : >"$0.resume"
        else
            echo "$body" | jq -e '.name == "worker" and .image == "driver:fake"' >/dev/null
        fi
        echo '{"name":"worker","state":"running"}';;
    stop|destroy|status) echo "$body" | jq -e '.name == "worker"' >/dev/null
        case "$1" in
            stop) echo '{"name":"worker","state":"stopped"}';;
            destroy) echo '{"name":"worker","destroyed":true}';;
            status) echo '{"name":"worker","state":"stopped","image":"base","cpus":2}';;
        esac;;
    list) echo "$body" | jq -e '.label == "managed"' >/dev/null
        echo '[{"name":"worker","state":"stopped","image":"base","labels":{"managed":"1"}}]';;
    *) exit 1;;
esac
: >"$0.$1"
`)
	ctx := t.Context()
	rt := execdriver.New("fake", dir)
	check := func(verb string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", verb, err)
		}
	}
	check("write driver", os.WriteFile(path, script, 0o700))
	if arch, err := rt.Arch(ctx); err != nil || arch != "arm64" {
		t.Fatalf("info arch = %q, %v, want arm64", arch, err)
	}
	eb, ok := rt.(container.EnvBuilder)
	if !ok || !eb.SupportsBuild() {
		t.Fatalf("EnvBuilder: ok=%v supportsBuild=%v, want true", ok, ok && eb.SupportsBuild())
	}
	builtImg, err := eb.BuildEnv(ctx, container.EnvBuildSpec{
		Name:       "demo",
		Ref:        "op-env-demo:0123456789ab",
		Hash:       "0123456789ab",
		OS:         "linux",
		Arch:       "arm64",
		OpBin:      "/bin/op",
		BaseLinux:  "debian:trixie-slim",
		Tools:      map[string]string{"go": "1.27.4"},
		SetupLinux: []string{"apt-get update"},
	})
	check("build", err)
	if builtImg != "op-env-demo:0123456789ab" {
		t.Fatalf("BuildEnv image = %q, want op-env-demo:0123456789ab", builtImg)
	}
	check("up", rt.Create(ctx, container.CreateSpec{Name: "worker", Image: "base"}))
	ch, err := rt.Open(ctx, "worker", container.OpenSpec{Args: []string{"op", "node", "pipe", "--attach"}})
	check("open pipe", err)
	defer ch.Close()
	_, err = io.WriteString(ch, "ping\x00")
	check("write pipe", err)
	if data, err := io.ReadAll(ch); err != nil || string(data) != "ping\x00" {
		t.Fatalf("pipe echoed %q: %v", data, err)
	}
	if code, stderr, err := ch.Exit(); err != nil || code != 7 || stderr != "worker unavailable" {
		t.Fatalf("pipe exit: code %d, stderr %q, error %v", code, stderr, err)
	}
	check("stop", rt.Stop(ctx, "worker"))
	if got, err := rt.Inspect(ctx, "worker"); err != nil || got.CPUs != 2 {
		t.Fatalf("status: %+v, %v", got, err)
	}
	if got, err := rt.(container.Inventory).Containers(ctx, "managed"); err != nil || len(got) != 1 || got[0].Name != "worker" {
		t.Fatalf("list: %+v, %v", got, err)
	}
	check("resume", rt.Start(ctx, "worker"))
	check("destroy", rt.Destroy(ctx, "worker"))
	for _, verb := range []string{"build", "up", "stop", "resume", "destroy"} {
		_, err := os.Stat(path + "." + verb)
		check(verb+" reached the driver", err)
	}

	check("join follower", os.WriteFile(filepath.Join(dir, "mesh.json"), []byte(`{"name":"testbox","tags":["tag:op"]}`), 0o600))
	if _, err := execdriver.New("fake", dir).Arch(ctx); !errors.Is(err, container.ErrUnavailable) {
		t.Fatalf("pinned runtime without a bundle: got %v, want unavailable", err)
	}
	sha := fmt.Sprintf("%x", sha256.Sum256(script))
	drivers := []chiefpin.Driver{{Name: "fake", SHA256: sha, Body: script}}
	check("materialize driver", driver.Materialize(dir, drivers))
	chiefpin.Set(&chiefpin.Bundle{Chief: "testbox", Rev: "rev", Drivers: drivers})
	t.Cleanup(func() { chiefpin.Set(nil) })
	_, err = execdriver.New("fake", dir).Arch(ctx)
	check("pinned driver", err)
	cache := filepath.Join(dir, "cache", "drivers", "fake-"+sha[:16])
	check("tamper with cache", os.WriteFile(cache, append(script, '\n'), 0o700))
	if _, err := execdriver.New("fake", dir).Arch(ctx); err == nil {
		t.Fatal("pinned runtime accepted a modified cached driver")
	}
}
