package node

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"barelyworkingcode/operator/internal/proc"
)

const readyPoll = 100 * time.Millisecond

// startScript is one line per statement: Windows PowerShell on stdin drops a block that spans lines.
// It creates the process through WMI. A process a logon session starts belongs to that
// session's job and ends with it; one the WMI service starts does not. %s is the base64 JSON
// of startParams, so no value reaches a command line and no quoting rule applies.
const startScript = `$ErrorActionPreference = 'Stop'
try { $p = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('%s')) | ConvertFrom-Json; $si = New-CimInstance -ClassName Win32_ProcessStartup -ClientOnly -Property @{ ShowWindow = [uint16]0; EnvironmentVariables = [string[]]@($p.env) }; $r = Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{ CommandLine = [string]$p.command_line; CurrentDirectory = [string]$p.directory; ProcessStartupInformation = $si }; Write-Output ('{"return_value": ' + [int]$r.ReturnValue + ', "pid": ' + [int]$r.ProcessId + '}') } catch { [Console]::Error.WriteLine($_.Exception.Message); exit 1 }
`

type startParams struct {
	CommandLine string   `json:"command_line"`
	Directory   string   `json:"directory"`
	Env         []string `json:"env"`
}

type startResult struct {
	ReturnValue int `json:"return_value"`
	PID         int `json:"pid"`
}

// wmiCreate starts the process and returns its pid. WMI gives the new process exactly the
// environment it is passed, so the caller passes only the minimum and sends the rest over the ready socket.
func wmiCreate(ctx context.Context, p startParams) (int, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return 0, fmt.Errorf("encode the WMI start parameters: %w", err)
	}
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	ps := filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", "-")
	cmd.Stdin = strings.NewReader(fmt.Sprintf(startScript, base64.StdEncoding.EncodeToString(raw)))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("start through WMI: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var res startResult
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err := json.Unmarshal([]byte(strings.TrimSpace(lines[len(lines)-1])), &res); err != nil {
		return 0, fmt.Errorf("read the WMI answer %q: %w", strings.TrimSpace(string(out)), err)
	}
	if res.ReturnValue != 0 {
		return 0, &StartError{
			Message: fmt.Sprintf("Win32_Process.Create returned %d%s", res.ReturnValue, wmiCodeName(res.ReturnValue)),
			Hint:    "check that " + p.Directory + " and the op binary exist and the account may start processes",
		}
	}
	if res.PID <= 0 {
		return 0, fmt.Errorf("start through WMI: the answer %q has no pid: %s", strings.TrimSpace(string(out)), strings.TrimSpace(stderr.String()))
	}
	return res.PID, nil
}

func wmiCodeName(code int) string {
	switch code {
	case 2:
		return " (access denied)"
	case 3:
		return " (insufficient privilege)"
	case 8:
		return " (unknown failure)"
	case 9:
		return " (path not found)"
	case 21:
		return " (invalid parameter)"
	}
	return ""
}

// scriptEnv is all the start script carries: script block logging writes the script to the event
// log, so the rest of the environment goes over the ready socket. The node needs SystemRoot for
// Winsock and USERPROFILE for its state folder before it reads the socket.
func scriptEnv(sock string) []string {
	env := []string{ReadySockEnv + "=" + sock, ReadyEnvEnv + "=1"}
	for _, name := range []string{"SystemRoot", "USERPROFILE"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// sentEnv is the starter's environment for the ready socket. Entries that start with "=" are
// per-drive working directories, not variables.
func sentEnv() []string {
	env := []string{}
	for _, e := range os.Environ() {
		u := strings.ToUpper(e)
		if strings.HasPrefix(e, "=") || strings.HasPrefix(u, ReadySockEnv+"=") || strings.HasPrefix(u, ReadyEnvEnv+"=") {
			continue
		}
		env = append(env, e)
	}
	return env
}

// startDetached returns the new node's pid once it has started, also when it then fails to get ready.
func startDetached(ctx context.Context, stateDir, self string) (readyLine, int, error) {
	errLogPath := filepath.Join(dirPath(stateDir), errLogFile)
	// Shorter than op.sock, so it fits wherever op.sock does. Starters hold start.lock, so one at a time binds it.
	sock := filepath.Join(dirPath(stateDir), "r.sock")
	_ = os.Remove(sock)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		return readyLine{}, 0, fmt.Errorf("open the ready socket %s: %w", sock, err)
	}
	defer os.Remove(sock)
	defer ln.Close()

	type result struct {
		line readyLine
		err  error
	}
	done := make(chan result, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- result{err: err}
			return
		}
		defer c.Close()
		// The node reads this line before it listens and sends its ready line after.
		envLine, err := json.Marshal(struct {
			Env []string `json:"env"`
		}{sentEnv()})
		if err == nil {
			_, err = c.Write(append(envLine, '\n'))
		}
		if err != nil {
			done <- result{err: fmt.Errorf("send the environment to the node: %w", err)}
			return
		}
		raw, err := bufio.NewReader(c).ReadBytes('\n')
		var line readyLine
		if err == nil {
			err = json.Unmarshal(raw, &line)
		}
		done <- result{line, err}
	}()

	pid, err := wmiCreate(ctx, startParams{
		CommandLine: syscall.EscapeArg(self) + " node up --foreground",
		Directory:   stateDir,
		Env:         scriptEnv(sock),
	})
	var se *StartError
	if errors.As(err, &se) {
		return readyLine{}, 0, err
	}
	if err != nil {
		return readyLine{}, 0, fmt.Errorf("start %s node up --foreground: %w", self, err)
	}

	exited := make(chan struct{})
	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		t := time.NewTicker(readyPoll)
		defer t.Stop()
		for !proc.Gone(pid) {
			select {
			case <-t.C:
			case <-stopWatch:
				return
			}
		}
		close(exited)
	}()

	endedBeforeReady := &StartError{
		Message: "the node ended before it was ready",
		Hint:    "read " + errLogPath,
	}
	select {
	case res := <-done:
		if res.err != nil {
			return readyLine{}, 0, endedBeforeReady
		}
		return res.line, pid, nil
	case <-exited:
		// The node may have written its line just before it ended.
		select {
		case res := <-done:
			if res.err == nil {
				return res.line, pid, nil
			}
		case <-time.After(readyPoll):
		}
		return readyLine{}, 0, endedBeforeReady
	case <-ctx.Done():
		return readyLine{}, pid, ctx.Err()
	}
}
