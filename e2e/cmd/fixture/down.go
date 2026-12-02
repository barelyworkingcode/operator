package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func down() error {
	if os.Getenv("OPTEST_ROOT") == "" || os.Getenv("OP_TEST_INPLACE") != "1" {
		return errors.New("fixture down requires OPTEST_ROOT and OP_TEST_INPLACE=1")
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	homes := map[string]string{}
	fixture := filepath.Join(root, "fixture.json")
	if b, err := os.ReadFile(fixture); err == nil {
		var d doc
		if json.Unmarshal(b, &d) == nil {
			for _, n := range d.Nodes {
				homes[n.Home] = n.Credential
			}
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		home := filepath.Join(root, entry.Name())
		if _, err := os.Stat(filepath.Join(home, ".op", "node", "node.json")); err == nil && homes[home] == "" {
			homes[home] = filepath.Join(home, ".optest", "credential")
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for home, credential := range homes {
		h, err := filepath.EvalSymlinks(home)
		if err != nil || !strings.HasPrefix(h, root+"/") {
			continue
		}
		nodeDir := filepath.Join(h, ".op", "node")
		if path, err := filepath.EvalSymlinks(nodeDir); err != nil || path != nodeDir {
			continue
		}
		cred := ""
		if path, err := filepath.EvalSymlinks(credential); err == nil && strings.HasPrefix(path, h+"/") {
			if b, err := os.ReadFile(path); err == nil {
				cred = strings.TrimSpace(string(b))
			}
		}
		c := exec.CommandContext(ctx, "op", "node", "down")
		c.Env = append(os.Environ(), "HOME="+h, "OP_SESSION=", "OP_CREDENTIAL="+cred)
		_ = c.Run() // A partially started node may have no login. The process sweep handles it.
	}

	ignore := map[int]bool{1: true, os.Getpid(): true}
	for pid := os.Getppid(); pid > 1 && !ignore[pid]; {
		ignore[pid] = true
		b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
		if err != nil {
			break
		}
		// The command name is parenthesized and may contain spaces or parentheses.
		fields := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
		if len(fields) < 2 {
			break
		}
		pid, _ = strconv.Atoi(fields[1])
	}
	var scanErr error
	err = waitFor(10*time.Second, func() bool {
		var procs []os.DirEntry
		procs, scanErr = os.ReadDir("/proc")
		left := false
		for _, entry := range procs {
			pid, err := strconv.Atoi(entry.Name())
			if err != nil || pid <= 1 || ignore[pid] {
				continue
			}
			proc, err := os.FindProcess(pid)
			if err != nil {
				continue
			}
			if env, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "environ")); err == nil {
				for _, kv := range strings.Split(string(env), "\x00") {
					if strings.HasPrefix(kv, "HOME="+root+"/") {
						left = true
						_ = proc.Kill()
						break
					}
				}
			}
			_ = proc.Release()
		}
		return !left || scanErr != nil
	})
	if err := errors.Join(err, scanErr); err != nil {
		return fmt.Errorf("fixture down %s: %w", root, err)
	}
	return nil
}
