package chiefdir

import (
	"strings"

	"barelyworkingcode/operator/internal/hosts"
)

const (
	ToolClaude = "claude"
	ToolCodex  = "codex"
	ToolPi     = "pi"
	ToolAgy    = "agy"
)

// Tools lists the tools a chief can run on.
var Tools = []string{ToolClaude, ToolCodex, ToolPi, ToolAgy}

// ValidTool reports whether t is one of the chief tools.
func ValidTool(t string) bool {
	for _, k := range Tools {
		if t == k {
			return true
		}
	}
	return false
}

// ReadTool is the tool and configuration recorded in chief.json.
// When chief.json is absent or names no tool, it returns claude with no configuration.
func ReadTool(stateDir string) (tool, config string, err error) {
	r, ok, err := readRecord(stateDir)
	if err != nil {
		return "", "", err
	}
	if !ok || r.Tool == "" {
		return ToolClaude, "", nil
	}
	return r.Tool, r.Config, nil
}

// resolveTool picks the tool and configuration to record. A tool or configuration not asked for is
// the recorded one; a different tool drops the recorded configuration, which belongs to the old tool.
func resolveTool(stateDir string, o Options) (tool, config string, err error) {
	if o.Tool != "" && !ValidTool(o.Tool) {
		return "", "", usage("pass one of "+strings.Join(Tools, ", "), "unknown chief tool %q", o.Tool)
	}
	if o.Config != nil && *o.Config != "" {
		if err := hosts.ValidName(*o.Config); err != nil {
			return "", "", usage("a configuration name uses a-z, 0-9 and -", "invalid configuration name %q: %v", *o.Config, err)
		}
	}
	recTool, recConfig, err := ReadTool(stateDir)
	if err != nil {
		if o.Dir == "" {
			return "", "", usage("fix ~/.op/chief.json", "%v", err)
		}
		recTool, recConfig = ToolClaude, ""
	}
	tool, config = recTool, recConfig
	if o.Tool != "" {
		if o.Tool != recTool {
			config = ""
		}
		tool = o.Tool
	}
	if o.Config != nil {
		config = *o.Config
	}
	return tool, config, nil
}
