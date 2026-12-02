package session

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/serve"
	"barelyworkingcode/operator/internal/telemetry"
)

type stubWinRunner struct{ Runner }

func (stubWinRunner) StartTerminal(context.Context, *Record, adapter.Adapter, TerminalSpec, []Secret) (Terminal, error) {
	return stubWinTerm{done: make(chan struct{})}, nil
}

type stubWinTerm struct {
	Terminal
	done chan struct{}
}

func (s stubWinTerm) Done() <-chan struct{}   { return s.done }
func (s stubWinTerm) Exited() <-chan struct{} { return s.done }
func (s stubWinTerm) Stopped() bool           { return false }

func TestWindowsShellStartOK(t *testing.T) {
	look := func(m map[string]string) func(string) (string, error) {
		return func(n string) (string, error) {
			if p, ok := m[n]; ok {
				return p, nil
			}
			return "", os.ErrNotExist
		}
	}
	for _, tc := range []struct {
		name, wantPath string
		look, env      map[string]string
		wantArgs       []string
	}{
		{"pwsh", `C:\Program Files\PowerShell\7\pwsh.exe`, map[string]string{"pwsh.exe": `C:\Program Files\PowerShell\7\pwsh.exe`}, nil, []string{"-NoLogo"}},
		{"powershell", `C:\Tools\powershell.exe`, map[string]string{"powershell.exe": `C:\Tools\powershell.exe`}, nil, []string{"-NoLogo"}},
		{"sysroot-ps", `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, nil, nil, []string{"-NoLogo"}},
		{"comspec", `C:\Custom\cmd.exe`, nil, map[string]string{"ComSpec": `C:\Custom\cmd.exe`}, nil},
		{"cmd-path", `C:\Tools\cmd.exe`, map[string]string{"cmd.exe": `C:\Tools\cmd.exe`}, nil, nil},
		{"sysroot-cmd", `D:\Win\System32\cmd.exe`, nil, map[string]string{"SystemRoot": `D:\Win\`}, nil},
	} {
		gotPath, gotArgs := serve.ResolveWindowsShell(look(tc.look), func(k string) string { return tc.env[k] }, func(p string) bool { return p == tc.wantPath })
		if gotPath != tc.wantPath || !slices.Equal(gotArgs, tc.wantArgs) {
			t.Fatalf("%s: got (%q, %v), want (%q, %v)", tc.name, gotPath, gotArgs, tc.wantPath, tc.wantArgs)
		}
	}

	orig := shellCommand
	t.Cleanup(func() { shellCommand = orig })

	stateDir, workDir, binDir := t.TempDir(), t.TempDir(), t.TempDir()
	if err := hosts.SetIsolation(stateDir, hosts.Local, hosts.Isolation{Minimum: "host"}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(stateDir, "sessions")
	pwsh, cmd := filepath.Join(binDir, "pwsh.exe"), filepath.Join(binDir, "cmd.exe")
	m := NewManager(root, stubWinRunner{}, telemetry.NewJSONL(filepath.Join(stateDir, "events.jsonl")))

	for _, tc := range []struct {
		sess     string
		look     map[string]string
		wantArgv []string
	}{
		{"win-pwsh", map[string]string{"pwsh.exe": pwsh}, []string{pwsh, "-NoLogo"}},
		{"win-cmd", map[string]string{"cmd.exe": cmd}, []string{cmd}},
	} {
		shellCommand = func() (string, []string) {
			return serve.ResolveWindowsShell(look(tc.look), func(string) string { return "" }, func(p string) bool { return p == tc.wantArgv[0] })
		}
		raw, _ := json.Marshal(StartParams{Name: tc.sess, Dir: workDir, Tool: ToolSpec{Name: "shell", Adapter: "terminal"}})
		ans, err := m.start(context.Background(), serve.Request{Method: "start", Params: raw, Caller: protocol.Caller{Role: "operator", Human: true}})
		if err != nil {
			t.Fatalf("%s: start: %v", tc.sess, err)
		}
		if res, ok := ans.(TerminalStartResult); !ok || res.State != "running" || res.Reason != "ready" || res.Dir != workDir {
			t.Fatalf("%s: result %#v, want running/ready in %q", tc.sess, ans, workDir)
		}
		data, err := os.ReadFile(filepath.Join(root, tc.sess, "meta.json"))
		var meta Meta
		if err != nil || json.Unmarshal(data, &meta) != nil || !slices.Equal(meta.Argv, tc.wantArgv) {
			t.Fatalf("%s: meta.json argv = %v (err %v), want %v", tc.sess, meta.Argv, err, tc.wantArgv)
		}
	}

	if a, ok := adapter.Lookup("terminal"); !ok || string(a.Message("echo op-win-ok")) != "echo op-win-ok\r" {
		t.Fatalf("terminal Message failed (ok=%v)", ok)
	}
}
