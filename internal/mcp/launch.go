package mcp

import (
	"fmt"
	"strings"
)

const (
	LaunchDelivered = "delivered"
	LaunchKept      = "kept"
	LaunchNone      = "none"
	LaunchSkipped   = "skipped"
)

type LaunchInfo struct {
	State   string   `json:"state"`
	Servers []string `json:"servers,omitempty"`
	Note    string   `json:"note,omitempty"`
}

func (m LaunchInfo) Line() string {
	switch m.State {
	case LaunchDelivered, LaunchKept:
		return fmt.Sprintf("MCP access %s: %s\n", m.State, strings.Join(m.Servers, ", "))
	case LaunchSkipped:
		return "launched without MCP access: " + m.Note + "\n"
	}
	return ""
}
