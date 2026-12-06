package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/e2e/fx"
)

var (
	root   = fx.Root()
	standi = fx.Bin("claude")
)

type node struct {
	Name       string `json:"name"`
	Home       string `json:"home"`
	Credential string `json:"credential"`
}

type doc struct {
	Run     string `json:"run"`
	Net     string `json:"net"`
	Nodes   []node `json:"nodes"`
	Chief   string `json:"chief"`
	Standin string `json:"standin"`
	MCP     string `json:"mcp"`
}

// opAt runs op as the node whose HOME is home, with an optional login credential.
func opAt(home, cred string, args ...string) (string, error) {
	return opAtStdin(home, cred, "", args...)
}

func opAtStdin(home, cred, stdin string, args ...string) (string, error) {
	c := exec.Command("op", args...)
	if stdin != "" {
		c.Stdin = strings.NewReader(stdin)
	}
	c.Env = append(os.Environ(), "HOME="+home, "OP_CREDENTIAL="+cred, "OP_SESSION=", "OP_USAGE_POLL=off")
	var out, errb bytes.Buffer
	c.Stdout, c.Stderr = &out, &errb
	err := c.Run()
	if err != nil {
		return out.String(), fmt.Errorf("op %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

func step(name string, t time.Time) { fmt.Printf("fixture: %s %.1fs\n", name, time.Since(t).Seconds()) }

func up(args []string) error {
	fs := flag.NewFlagSet("up", flag.ExitOnError)
	n := fs.Int("nodes", 3, "number of nodes")
	net := fs.String("net", "loop", "loop|tailscale")
	run := fs.String("run", "", "run id")
	page := fs.Bool("page", false, "op1 serves the page")
	fs.Parse(args)
	if *net != "loop" && *net != "tailscale" {
		return fmt.Errorf("--net %s: loop or tailscale", *net)
	}
	total := time.Now()
	peerWait := 10 * time.Second
	if *net == "tailscale" {
		peerWait = 90 * time.Second
	}
	d := doc{Run: *run, Net: *net, Chief: "op1", Standin: standi, MCP: standi + " mcp"}
	netDir := filepath.Join(root, "net")
	if err := os.MkdirAll(netDir, 0o755); err != nil {
		return err
	}
	for i := 1; i <= *n; i++ {
		name := fmt.Sprintf("op%d", i)
		home := filepath.Join(root, name)
		if *net == "tailscale" {
			name = fmt.Sprintf("optest-%s-%d", *run, i)
		}
		d.Nodes = append(d.Nodes, node{name, home, filepath.Join(home, ".optest", "credential")})
	}

	// Nodes come up one after another: a loop registry takes its entries in order.
	for i, nd := range d.Nodes {
		t := time.Now()
		stateDir := filepath.Join(nd.Home, ".op")
		if err := os.MkdirAll(stateDir, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(stateDir, "hosts.json"), []byte(`{"hosts":[{"name":"local","kind":"local","isolation":{"minimum":"host","offers":{"container":"docker"}}}]}`), 0o600); err != nil {
			return err
		}
		upArgs := []string{"node", "up"}
		if *page && i == 0 {
			upArgs = append(upArgs, "--page")
		}
		if _, err := opAt(nd.Home, "", upArgs...); err != nil {
			return err
		}
		if *net == "tailscale" {
			key, err := mintKey(i == 0)
			if err != nil {
				return err
			}
			if _, err := opAtStdin(nd.Home, "", key+"\n", "node", "join", "--key-stdin", "--name", nd.Name); err != nil {
				return err
			}
		} else if _, err := opAt(nd.Home, "", "node", "join", "--loop", netDir, "--name", nd.Name); err != nil {
			return err
		}
		step(nd.Name+" up+join", t)

		if i == 0 {
			t = time.Now()
			if _, err := opAt(nd.Home, "", "tool", "add", "local", "claude", "--adapter", "claude", "--path", standi); err != nil {
				return err
			}
			step(nd.Name+" tool", t)
		}

		t = time.Now()
		if i > 0 {
			// A peer takes its configuration from op1's chief and runs no passkey ceremony: its console needs no login.
			if err := emptyCredential(nd.Credential); err != nil {
				return err
			}
			continue
		}
		c := exec.Command(os.Args[0], "login", "--home", nd.Home, "--key", filepath.Join(nd.Home, ".optest", "passkey.json"))
		c.Stdout, c.Stderr = os.Stdout, os.Stderr
		if err := c.Run(); err != nil {
			return fmt.Errorf("login %s: %w", nd.Name, err)
		}
		step(nd.Name+" login", t)
	}

	t := time.Now()
	op1 := d.Nodes[0]
	cb, err := os.ReadFile(op1.Credential)
	if err != nil {
		return err
	}
	cred := strings.TrimSpace(string(cb))
	chiefDir := filepath.Join(op1.Home, "chief")
	if _, err := opAt(op1.Home, cred, "chief", "set", "--tool", "claude", "--dir", chiefDir); err != nil {
		return err
	}
	if os.Getenv("OP_RUNTIME") != "" {
		start := time.Now()
		name := "optest-" + *run + "-t"
		for _, a := range [][]string{{"template", "create", name}, {"template", "build", name}} {
			if _, err := opAt(op1.Home, cred, a...); err != nil {
				return err
			}
		}
		step("template", start)
	}
	if _, err := opAt(op1.Home, cred, "start", "chief"); err != nil {
		return err
	}
	if err := waitFor(10*time.Second, func() bool {
		out, err := opAt(op1.Home, cred, "ps", "--json")
		return err == nil && psChiefIdle(out)
	}); err != nil {
		return fmt.Errorf("chief not idle: %w", err)
	}
	step("chief", t)

	t = time.Now()
	var last string
	if err := waitFor(peerWait, func() bool {
		out, err := opAt(op1.Home, cred, "node", "ls", "--json")
		last = out
		return err == nil && peersOnline(out, d.Nodes[1:])
	}); err != nil {
		return fmt.Errorf("peers not online: %w; ls: %s", err, last)
	}
	step("peers online", t)
	// A pinned node learns its isolation record from its row on the chief, so the chief records every peer's row: the
	// minimum host and docker for container, which every test node had before the record moved to the chief.
	for _, nd := range d.Nodes[1:] {
		for _, args := range [][]string{{"node", "add", nd.Name}, {"node", "set", nd.Name, "--isolation", "host", "--offers", "container=docker"}} {
			if _, err := opAt(d.Nodes[0].Home, "", args...); err != nil {
				return fmt.Errorf("chief op %s: %w", strings.Join(args, " "), err)
			}
		}
	}

	b, _ := json.Marshal(d)
	if err := os.WriteFile(filepath.Join(root, "fixture.json"), b, 0o644); err != nil {
		return err
	}
	step("total", total)
	return nil
}

func waitFor(d time.Duration, ok func() bool) error {
	end := time.Now().Add(d)
	for {
		if ok() {
			return nil
		}
		if time.Now().After(end) {
			return fmt.Errorf("timeout after %s", d)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func psChiefIdle(out string) bool {
	var v any
	if json.Unmarshal([]byte(out), &v) != nil {
		return false
	}
	return findChief(v)
}

func findChief(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		if x["name"] == "chief" && x["state"] == "idle" {
			return true
		}
		for _, e := range x {
			if findChief(e) {
				return true
			}
		}
	case []any:
		for _, e := range x {
			if findChief(e) {
				return true
			}
		}
	}
	return false
}

func peersOnline(out string, want []node) bool {
	var d struct {
		Hosts []struct {
			Name string `json:"name"`
			Mesh struct {
				State string `json:"state"`
			} `json:"mesh"`
			Facts *struct {
				OpVersion string `json:"op_version"`
			} `json:"facts"`
		} `json:"hosts"`
	}
	if json.Unmarshal([]byte(out), &d) != nil {
		return false
	}
	for _, w := range want {
		ok := false
		for _, h := range d.Hosts {
			if h.Name == w.Name && h.Mesh.State == "online" && h.Facts != nil && h.Facts.OpVersion != "" {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

// emptyCredential writes the credential file of a node that holds no login, so every reader finds "".
func emptyCredential(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, nil, 0o600)
}
