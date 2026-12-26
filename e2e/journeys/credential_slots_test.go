package journeys

// journey: credential slots delivered from the chief
// owns: internal/adapter/, internal/credslot/, internal/session/slots.go, internal/session/runner.go, internal/session/tools.go, internal/cli/node/node.go

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

func TestJourneyCredentialSlots(t *testing.T) {
	f := fx.Load(t)
	opc := f.StartNode(t, "opc", fx.NoJoin())
	opn := f.StartNode(t, "opn", fx.NoJoin(), fx.NoTool(), fx.ContainerNode(t))
	net := filepath.Join(fx.Root(), "net-"+fx.Name(t, "cs"))
	opc.MustOp(t, "node", "join", "--loop", net, "--name", opc.Name, "--tag", "tag:op-chief")
	opn.MustOp(t, "node", "join", "--loop", net, "--name", opn.Name, "--tag", "tag:op-worker")
	tool, sess := fx.Name(t, "cstool"), fx.Name(t, "csw")
	value := "optest-fake-" + fx.Name(t, "v")
	src := filepath.Join(t.TempDir(), "login.json")
	if err := os.WriteFile(src, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sum := sha256.Sum256([]byte(value))
	digest := hex.EncodeToString(sum[:])
	for _, a := range [][]string{{"node", "add", opn.Name}, {"node", "set", opn.Name, "--isolation", "container", "--offers", "container=driver:docker"}} {
		opc.MustOp(t, a...)
	}
	authFile := filepath.Join(opn.Home, ".codex", "auth.json")
	t.Cleanup(func() { opn.Op(t, "kill", sess) })

	t.Run("1 the chief holds the login and the node takes the slot", func(t *testing.T) {
		opc.MustOp(t, "chief", "set", "--tool", "claude", "--dir", filepath.Join(opc.Home, "chief"))
		opc.MustOp(t, "start", "chief")
		opc.MustOp(t, "tool", "add", "local", tool, "--adapter", "codex", "--path", f.Standin)
		opc.MustOp(t, "secret", "add", "codex-auth", "--path", src)
		opn.MustOp(t, "tool", "add", "local", tool, "--adapter", "codex", "--path", f.Standin)
		opn.MustOp(t, "start", "local", tool, "--dir", dir, "--name", sess, "--", `standin sh echo $(sha256sum "$HOME/.codex/auth.json") $(`+fx.Bin("op")+` whoami --json)`)
		opn.MustOp(t, "wait", sess, "--timeout", "30s")
		p := opn.Op(t, "peek", sess, "-n", "20")
		if p.Exit != 0 || !strings.Contains(p.Stdout, digest) {
			t.Fatalf("auth.json in the session does not match the chief's copy (digest compare): peek exit %d", p.Exit)
		}
		// On a container node the session's own token names it.
		if !strings.Contains(p.Stdout, `"session":"`+sess+`"`) || !regexp.MustCompile(`"guid":"[^"]+"`).MatchString(p.Stdout) {
			t.Fatalf("whoami in %s on the container node does not name it with a guid: %s", sess, p.Stdout)
		}
	})
	t.Run("2 after stop the file is gone and no secret is on disk", func(t *testing.T) {
		opn.MustOp(t, "stop", sess)
		if _, err := os.Stat(authFile); !os.IsNotExist(err) {
			t.Fatalf("auth.json still exists after stop: %v", err)
		}
		fx.AssertNoSecretLeak(t, filepath.Join(opn.Home, ".op"), value)
	})
	t.Run("3 a refresh on the node reaches the chief and the next node", func(t *testing.T) {
		opm := f.StartNode(t, "opm", fx.NoJoin(), fx.NoTool(), fx.ContainerNode(t))
		opm.MustOp(t, "node", "join", "--loop", net, "--name", opm.Name)
		fresh := "optest-fake-" + fx.Name(t, "v2")
		newSrc := filepath.Join(t.TempDir(), "fresh.json")
		if err := os.WriteFile(newSrc, []byte(fresh), 0o600); err != nil {
			t.Fatal(err)
		}
		freshSum := sha256.Sum256([]byte(fresh))
		freshDigest := hex.EncodeToString(freshSum[:])
		s2, s3 := fx.Name(t, "csw2"), fx.Name(t, "csw3")
		t.Cleanup(func() { opn.Op(t, "kill", s2); opm.Op(t, "kill", s3) })
		opn.MustOp(t, "start", "local", tool, "--dir", dir, "--name", s2, "--", `standin sh cp '`+newSrc+`' "$HOME/.codex/auth.json"`)
		opn.MustOp(t, "wait", s2, "--timeout", "30s")
		fx.Eventually(t, 60*time.Second, func() bool {
			b, err := os.ReadFile(src)
			if err != nil {
				return false
			}
			got := sha256.Sum256(b)
			return hex.EncodeToString(got[:]) == freshDigest
		})
		fx.Eventually(t, 30*time.Second, func() bool {
			r := opm.Op(t, "node", "top", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"synced"`)
		})
		fx.Eventually(t, 15*time.Second, func() bool {
			r := opm.Op(t, "tool", "ls", "local", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"`+tool+`"`)
		})
		opm.MustOp(t, "start", "local", tool, "--dir", dir, "--name", s3, "--", `standin sh sha256sum "$HOME/.codex/auth.json"`)
		opm.MustOp(t, "wait", s3, "--timeout", "30s")
		if p := opm.Op(t, "peek", s3, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, freshDigest) {
			t.Fatalf("auth.json on the second node does not match the refreshed login (digest compare): peek exit %d", p.Exit)
		}
	})
	agyTool := fx.Name(t, "csag")
	agyValue := "optest-fake-" + fx.Name(t, "v4")
	agySrc := filepath.Join(t.TempDir(), "agy-token")
	if err := os.WriteFile(agySrc, []byte(agyValue), 0o600); err != nil {
		t.Fatal(err)
	}
	digestOf := func(b []byte) string {
		h := sha256.Sum256(b)
		return hex.EncodeToString(h[:])
	}
	agyDigest := digestOf([]byte(agyValue))
	const agyRel = ".gemini/antigravity-cli/antigravity-oauth-token"
	agyCmd := `standin sh sha256sum "$HOME/` + agyRel + `"`
	t.Run("4 an agy tool gets its slot file and loses it at stop", func(t *testing.T) {
		agySess := fx.Name(t, "csagw")
		agyFile := filepath.Join(opn.Home, agyRel)
		t.Cleanup(func() { opn.Op(t, "kill", agySess) })
		opc.MustOp(t, "tool", "add", "local", agyTool, "--adapter", "agy", "--path", f.Standin)
		opc.MustOp(t, "secret", "add", "agy-oauth", "--path", agySrc)
		opn.MustOp(t, "tool", "add", "local", agyTool, "--adapter", "agy", "--path", f.Standin)
		opn.MustOp(t, "start", "local", agyTool, "--dir", dir, "--name", agySess, "--", agyCmd)
		opn.MustOp(t, "wait", agySess, "--timeout", "30s")
		if p := opn.Op(t, "peek", agySess, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, agyDigest) {
			t.Fatalf("agy token in the session does not match the chief's copy (digest compare): peek exit %d", p.Exit)
		}
		opn.MustOp(t, "stop", agySess)
		if _, err := os.Stat(agyFile); !os.IsNotExist(err) {
			t.Fatalf("agy token still exists after stop: %v", err)
		}
	})

	oph := f.StartNode(t, "oph", fx.NoJoin(), fx.NoTool())
	oph.MustOp(t, "node", "join", "--loop", net, "--name", oph.Name, "--tag", "tag:op")
	opc.MustOp(t, "node", "add", oph.Name)
	opc.MustOp(t, "node", "set", oph.Name, "--isolation", "host", "--offers", "container=driver:docker")
	hostFile := filepath.Join(oph.Home, agyRel)
	hostStart := func(t *testing.T, name, cmd string) {
		t.Helper()
		t.Cleanup(func() { oph.Op(t, "kill", name) })
		oph.MustOp(t, "start", "local", agyTool, "--dir", dir, "--name", name, "--", cmd)
	}
	t.Run("5 a host node replaces a hand-placed agy token and removes it at stop", func(t *testing.T) {
		fx.Eventually(t, 30*time.Second, func() bool {
			r := oph.Op(t, "node", "top", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"synced"`)
		})
		fx.Eventually(t, 15*time.Second, func() bool {
			r := oph.Op(t, "tool", "ls", "local", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"`+agyTool+`"`)
		})
		if err := os.MkdirAll(filepath.Dir(hostFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(hostFile, []byte("hand-login"), 0o600); err != nil {
			t.Fatal(err)
		}
		s := fx.Name(t, "csh")
		hostStart(t, s, agyCmd)
		oph.MustOp(t, "wait", s, "--timeout", "30s")
		if p := oph.Op(t, "peek", s, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, agyDigest) {
			t.Fatalf("agy token in the host session does not match the chief's copy (digest compare): peek exit %d", p.Exit)
		}
		oph.MustOp(t, "stop", s)
		if _, err := os.Stat(hostFile); !os.IsNotExist(err) {
			t.Fatalf("agy token still exists on the host after stop: %v", err)
		}
	})
	t.Run("6 two host sessions share the token until the last ends", func(t *testing.T) {
		h1, h2 := fx.Name(t, "csh1"), fx.Name(t, "csh2")
		hostStart(t, h1, agyCmd)
		hostStart(t, h2, agyCmd)
		oph.MustOp(t, "wait", h1, "--timeout", "30s")
		oph.MustOp(t, "wait", h2, "--timeout", "30s")
		oph.MustOp(t, "stop", h1)
		if _, err := os.Stat(hostFile); err != nil {
			t.Fatalf("agy token gone while a second host session still runs: %v", err)
		}
		oph.MustOp(t, "stop", h2)
		if _, err := os.Stat(hostFile); !os.IsNotExist(err) {
			t.Fatalf("agy token still exists after the last host session stopped: %v", err)
		}
	})
	t.Run("7 a refresh on a host session reaches the chief before removal", func(t *testing.T) {
		fresh := "optest-fake-" + fx.Name(t, "v7")
		freshSrc := filepath.Join(t.TempDir(), "fresh-agy")
		if err := os.WriteFile(freshSrc, []byte(fresh), 0o600); err != nil {
			t.Fatal(err)
		}
		freshDigest := digestOf([]byte(fresh))
		s := fx.Name(t, "csh3")
		hostStart(t, s, `standin sh cp '`+freshSrc+`' "$HOME/`+agyRel+`"`)
		oph.MustOp(t, "wait", s, "--timeout", "30s")
		oph.MustOp(t, "stop", s)
		fx.Eventually(t, 30*time.Second, func() bool {
			b, err := os.ReadFile(agySrc)
			return err == nil && digestOf(b) == freshDigest
		})
		if _, err := os.Stat(hostFile); !os.IsNotExist(err) {
			t.Fatalf("agy token still exists on the host after stop: %v", err)
		}
	})
	t.Run("8 the chief's own login survives an agy session there", func(t *testing.T) {
		own := "optest-own-" + fx.Name(t, "v8")
		chiefFile := filepath.Join(opc.Home, agyRel)
		if err := os.MkdirAll(filepath.Dir(chiefFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(chiefFile, []byte(own), 0o600); err != nil {
			t.Fatal(err)
		}
		s := fx.Name(t, "csc")
		t.Cleanup(func() { opc.Op(t, "kill", s) })
		opc.MustOp(t, "start", "local", agyTool, "--dir", dir, "--name", s, "--", "standin sh true")
		opc.MustOp(t, "wait", s, "--timeout", "30s")
		opc.MustOp(t, "stop", s)
		b, err := os.ReadFile(chiefFile)
		if err != nil || digestOf(b) != digestOf([]byte(own)) {
			t.Fatalf("the chief's own agy token changed or is gone (digest compare): %v", err)
		}
	})
	t.Run("9 a project with a same-name env binding still gets the codex file slot", func(t *testing.T) {
		proj, s := fx.Name(t, "csproj"), fx.Name(t, "csp")
		t.Cleanup(func() { oph.Op(t, "kill", s); opc.Op(t, "project", "rm", proj) })
		opc.MustOp(t, "project", "create", proj, "--scope", "local", "--node", oph.Name, "--dir", dir, "--tool", tool, "--secret", "codex-auth=env:CODEX_AUTH_JSON")
		fx.Eventually(t, 15*time.Second, func() bool {
			r := oph.Op(t, "project", "ls", "--json")
			return r.Exit == 0 && strings.Contains(r.Stdout, `"`+proj+`"`)
		})
		oph.MustOp(t, "project", "launch", proj, "--name", s, "--", `standin sh sha256sum "$HOME/.codex/auth.json"`)
		oph.MustOp(t, "wait", s, "--timeout", "30s")
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if p := oph.Op(t, "peek", s, "-n", "20"); p.Exit != 0 || !strings.Contains(p.Stdout, digestOf(b)) {
			t.Fatalf("auth.json in project session with env binding does not match chief's copy (digest compare): peek exit %d", p.Exit)
		}
		oph.MustOp(t, "stop", s)
		if _, err := os.Stat(filepath.Join(oph.Home, ".codex", "auth.json")); !os.IsNotExist(err) {
			t.Fatalf("auth.json still exists on the host after stop: %v", err)
		}
	})
}
