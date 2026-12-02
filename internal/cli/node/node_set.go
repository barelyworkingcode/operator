package node

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/host"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/node"
	"barelyworkingcode/operator/internal/workers"
)

func nodeSetVerb(deps base.Deps) base.Verb {
	bind := host.NodeSet(deps)
	flags := append(slices.Clone(host.NodeSetFlags), base.Flag{Name: "--host", Value: "node", Summary: "target a peer node on the tailnet (with max-workers or work-dir)"})
	return base.Verb{
		Name: "set", Summary: "set a node's minimum isolation and engines (on the chief), its worker limit, or bind secrets to a node host",
		Usage: "op node set <name|local> --isolation <host|container|vm> [--offers container=<engine>,vm=<engine>|none] [--nested <on|off>] [--json] | op node set max-workers <1..64|off> [--host <node>] [--json] | op node set work-dir <path> [--host <node>] [--json] | op node set mem-log <on|off> [--json] | op node set <name> [--secret <secret>[=env:<VAR>]]... [--no-secret <secret>]... [--tailnet-name <name>] [--json]",
		Args:  []base.Arg{{Name: "name-or-setting", Summary: "max-workers, work-dir, mem-log, or a node host's name (local too, with --isolation, --offers or --nested)", Required: true}, {Name: "value", Summary: "the worker limit or the work dir"}},
		Flags: flags,
		Handler: func(c base.Call) (base.Result, error) {
			switch c.Args[0] {
			case "mem-log":
				return setMemLog(deps, c)
			case "work-dir":
				return setWorkDir(deps, c)
			case "max-workers":
				return setMaxWorkers(deps, c)
			default:
				if _, ok := c.Flags["--host"]; ok {
					return base.Result{}, base.Usage("run: op help node set", "--host applies to op node set max-workers and work-dir")
				}
				if len(c.Args) > 1 {
					return base.Result{}, base.Usage("run: op help node set", "op node set: unexpected argument")
				}
				return bind(c)
			}
		},
	}
}

func setMaxWorkers(deps base.Deps, c base.Call) (base.Result, error) {
	if len(c.Args) != 2 {
		return base.Result{}, base.Usage("run: op help node set", "max-workers takes one value from 1 to %d or off", node.MaxWorkersCeiling)
	}
	for _, f := range []string{"--secret", "--no-secret", "--tailnet-name"} {
		if _, ok := c.Flags[f]; ok {
			return base.Result{}, base.Usage("run: op help node set", "%s does not apply to op node set max-workers", f)
		}
	}
	var n int
	if c.Args[1] != "off" {
		var err error
		n, err = strconv.Atoi(c.Args[1])
		if err != nil || n < 1 || n > node.MaxWorkersCeiling {
			return base.Result{}, base.Usage("run: op help node set", "max-workers must be an integer from 1 to %d or off", node.MaxWorkersCeiling)
		}
	}
	target := c.Flags["--host"]
	if target == hosts.Local {
		target = ""
	}
	var res node.MaxWorkersSetResult
	if err := callTarget(deps, c, target, "node.set", node.MaxWorkersSetting{MaxWorkers: n}, &res); err != nil {
		return base.Result{}, err
	}
	return base.Result{Text: fmt.Sprintf("max-workers: %s (was %s)\n", maxWorkersText(res.MaxWorkers), maxWorkersText(res.Previous)), Data: res}, nil
}

func setWorkDir(deps base.Deps, c base.Call) (base.Result, error) {
	if len(c.Args) != 2 {
		return base.Result{}, base.Usage("run: op help node set", "work-dir takes one path: absolute, ~ or ~/folder")
	}
	for _, f := range []string{"--secret", "--no-secret", "--tailnet-name"} {
		if _, ok := c.Flags[f]; ok {
			return base.Result{}, base.Usage("run: op help node set", "%s does not apply to op node set work-dir", f)
		}
	}
	target := c.Flags["--host"]
	if target == hosts.Local {
		target = ""
	}
	var res node.WorkDirSetResult
	if err := callTarget(deps, c, target, "node.set", node.WorkDirSetting{WorkDir: c.Args[1]}, &res); err != nil {
		return base.Result{}, err
	}
	return base.Result{Text: fmt.Sprintf("work-dir: %s (was %s)\n", res.WorkDir, res.Previous), Data: res}, nil
}

func setMemLog(deps base.Deps, c base.Call) (base.Result, error) {
	if len(c.Args) != 2 || (c.Args[1] != "on" && c.Args[1] != "off") {
		return base.Result{}, base.Usage("run: op help node set", "mem-log takes one value: on or off")
	}
	for _, f := range []string{"--host", "--secret", "--no-secret", "--tailnet-name"} {
		if _, ok := c.Flags[f]; ok {
			return base.Result{}, base.Usage("run: op help node set", "%s does not apply to op node set mem-log", f)
		}
	}
	var res node.MemLogSetResult
	if err := callTarget(deps, c, "", "node.set", node.MemLogSetting{MemLog: c.Args[1] == "on"}, &res); err != nil {
		return base.Result{}, err
	}
	return base.Result{Text: fmt.Sprintf("mem-log: %s (was %s)\n", onOff(res.MemLog), onOff(res.Previous)), Data: res}, nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func maxWorkersText(n int) string {
	if n == 0 {
		return "off"
	}
	return strconv.Itoa(n)
}

func readTargetWorkersMode(deps base.Deps, c base.Call, target string) (workers.Mode, error) {
	var st node.StatsResult
	if err := callTarget(deps, c, target, "node.stats", node.StatsParams{}, &st); err != nil {
		return "", err
	}
	if st.Workers == "" {
		return workers.Host, nil
	}
	return workers.Mode(st.Workers), nil
}

// callTarget calls method on this node when target is "", else on the named tailnet peer.
func callTarget(deps base.Deps, c base.Call, target, method string, params, res any) error {
	if target == "" {
		return link.CallLocal(deps, c, method, params, res)
	}
	conn, err := connectPeerHost(deps, c, target)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.Call(context.Background(), method, params, res); err != nil {
		return link.NodeCallError(target, fmt.Errorf("%s: %w", method, err))
	}
	return nil
}

func connectPeerHost(deps base.Deps, c base.Call, name string) (*client.Conn, error) {
	conn, err := link.ConnectPeer(context.Background(), deps, name, c.Trace)
	if err != nil {
		return nil, err
	}
	if conn == nil {
		return nil, base.Failed("run: op node ls", "cannot reach %s on the tailnet: no peer named %s", name, name)
	}
	return conn, nil
}

func nodeShowVerb(deps base.Deps) base.Verb {
	showHost := host.NodeShow(deps)
	return base.Verb{
		Name:    "show",
		Summary: "show this node's isolation record and worker limit, a peer's worker mode, or a node host",
		Usage:   "op node show [<name> | --host <node>] [--json]",
		Args:    []base.Arg{{Name: "name", Summary: "a node host; none shows this node's settings"}},
		Flags:   []base.Flag{{Name: "--host", Value: "node", Summary: "show the worker mode of a peer node on the tailnet"}},
		Handler: func(c base.Call) (base.Result, error) {
			if target, hasHost := c.Flags["--host"]; hasHost {
				if len(c.Args) > 0 {
					return base.Result{}, base.Usage("run: op help node show", "cannot pass both a host name and --host")
				}
				peer := target
				if peer == hosts.Local {
					peer = ""
				}
				mode, err := readTargetWorkersMode(deps, c, peer)
				if err != nil {
					return base.Result{}, err
				}
				doc := struct {
					Node    string `json:"node"`
					Workers string `json:"workers"`
				}{Node: target, Workers: string(mode)}
				return base.Result{Text: fmt.Sprintf("workers: %s\n", mode), Data: doc}, nil
			}
			if len(c.Args) > 0 {
				return showHost(c)
			}
			iso, err := workers.Record(deps.StateDir)
			if err != nil && !errors.Is(err, workers.ErrNoRecord) {
				return base.Result{}, base.Failed("fix hosts.json in the state folder", "%v", err)
			}
			limits, err := node.ReadLimits(deps.StateDir)
			if err != nil {
				return base.Result{}, base.Failed(node.LimitsHint, "%v", err)
			}
			memLog, err := node.ReadMemLog(deps.StateDir)
			if err != nil {
				return base.Result{}, base.Failed("fix or delete ~/.op/node/memlog.json", "%v", err)
			}
			workDir, err := workers.WorkDir(deps.StateDir)
			if err != nil {
				return base.Result{}, base.Failed("fix or delete ~/.op/workers.json", "%v", err)
			}
			text := "isolation: no record (on the chief: op node set <name> --isolation <mode> --offers container=<engine>)"
			if iso != nil {
				text = strings.TrimSuffix(host.IsolationText(*iso), "\n")
			}
			text += "\nmax-workers: " + maxWorkersText(limits.MaxWorkers) + "\nmem-log: " + onOff(memLog) + "\nwork-dir: " + workDir
			chief, pinned, err := chiefpin.Pinned(deps.StateDir)
			if err != nil {
				return base.Result{}, base.Failed("fix hosts.json, projects.json or templates/ in the state folder", "%v", err)
			}
			doc := struct {
				Isolation  *hosts.Isolation `json:"isolation"`
				MaxWorkers int              `json:"max_workers"`
				MemLog     bool             `json:"mem_log"`
				WorkDir    string           `json:"work_dir"`
				Chief      *struct {
					Node string `json:"node"`
				} `json:"chief,omitempty"`
			}{Isolation: iso, MaxWorkers: limits.MaxWorkers, MemLog: memLog, WorkDir: workDir}
			if pinned {
				doc.Chief = &struct {
					Node string `json:"node"`
				}{chief}
				text += "\nchief: " + chief
			}
			return base.Result{Text: text + "\n", Data: doc}, nil
		},
	}
}
