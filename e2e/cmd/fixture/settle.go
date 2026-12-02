package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// settle returns the mesh to the fixture's own nodes: a CLI test that leaves a fourth node running, its registry entry or a
// session on op1-op3 would be counted by the Status pane of every page test that follows. It prints what it removed.
func settle(args []string) error {
	path := os.Getenv("OPTEST_FIXTURE")
	if len(args) > 0 {
		path = args[0]
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var d doc
	if err := json.Unmarshal(b, &d); err != nil {
		return err
	}
	keep := map[string]bool{}
	names := map[string]bool{}
	for _, n := range d.Nodes {
		keep[n.Home] = true
		names["op-"+n.Name] = true
	}

	// Every process of a node a test left running (the node and its sessions) carries that node's HOME.
	killed := 0
	homes := map[string]bool{}
	ents, _ := os.ReadDir("/proc")
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		env, err := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		if err != nil {
			continue
		}
		for _, kv := range strings.Split(string(env), "\x00") {
			h, ok := strings.CutPrefix(kv, "HOME=")
			if !ok || !strings.HasPrefix(h, root+"/") || keep[h] {
				continue
			}
			if syscall.Kill(pid, syscall.SIGKILL) == nil {
				killed++
				homes[h] = true
			}
			break
		}
	}
	for h := range homes {
		os.RemoveAll(h)
	}

	stale := 0
	reg, _ := filepath.Glob(filepath.Join(filepath.Dir(path), "net", "op-*.json"))
	for _, f := range reg {
		if !names[strings.TrimSuffix(filepath.Base(f), ".json")] && os.Remove(f) == nil {
			stale++
		}
	}

	// Sessions the CLI tests left on op1-op3 (the chief stays).
	ended := 0
	for _, n := range d.Nodes {
		cb, err := os.ReadFile(n.Credential)
		if err != nil {
			continue
		}
		cred := strings.TrimSpace(string(cb))
		out, err := opAt(n.Home, cred, "ps", "local", "--json")
		if err != nil {
			return err
		}
		var ps struct {
			Sessions []struct{ Name, Role string }
		}
		if json.Unmarshal([]byte(out), &ps) != nil {
			return fmt.Errorf("settle: ps on %s is not json", n.Name)
		}
		for _, s := range ps.Sessions {
			if s.Role == "chief" {
				continue
			}
			if _, err := opAt(n.Home, cred, "kill", s.Name); err == nil {
				ended++
			}
		}
	}
	fmt.Printf("fixture: settled: %d processes of left nodes killed, %d stale registry entries and %d left sessions removed\n", killed, stale, ended)
	return nil
}
