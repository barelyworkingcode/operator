package protocol

import "encoding/json"

type ToolQuery struct {
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

type ProbeParams struct {
	Tools []ToolQuery `json:"tools"`
}

type OpFacts struct {
	Path      string `json:"path"`
	OpVersion string `json:"op_version"`
	Commit    string `json:"commit"`
	Proto     int    `json:"proto"`
}

// ToolFacts: a tool whose --version fails is present, with version "" and an error.
// Version is on the wire only for a present tool.
type ToolFacts struct {
	Name    string `json:"name"`
	Present bool   `json:"present"`
	Path    string `json:"path,omitempty"`
	Version string `json:"version"`
	Error   string `json:"error,omitempty"`
}

func (t ToolFacts) MarshalJSON() ([]byte, error) {
	wire := struct {
		Name    string  `json:"name"`
		Present bool    `json:"present"`
		Path    string  `json:"path,omitempty"`
		Version *string `json:"version,omitempty"`
		Error   string  `json:"error,omitempty"`
	}{Name: t.Name, Present: t.Present, Path: t.Path, Error: t.Error}
	if t.Present {
		wire.Version = &t.Version
	}
	return json.Marshal(wire)
}

type ProbeResult struct {
	OS    string      `json:"os"`
	Arch  string      `json:"arch"`
	User  string      `json:"user"`
	Home  string      `json:"home"`
	Shell string      `json:"shell"`
	Op    OpFacts     `json:"op"`
	Tools []ToolFacts `json:"tools"`
}

// NodeTool is a tool a node reports: only present tools are reported.
type NodeTool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Path    string `json:"path,omitempty"`
}

type Slots struct {
	Limit int `json:"limit"`
	Used  int `json:"used"`
	Held  int `json:"held"`
}

// NodeFacts is what a node reports about itself in each config.pull, and what the chief shows for it.
// ReportedAt is set by the chief, RFC3339.
type NodeFacts struct {
	OS         string     `json:"os"`
	Arch       string     `json:"arch"`
	OpVersion  string     `json:"op_version"`
	Engine     string     `json:"engine"`
	Tools      []NodeTool `json:"tools"`
	ReportedAt string     `json:"reported_at,omitempty"`
	// DiskBytes is what this node's own op containers, volumes and images hold; absent when it could not measure.
	DiskBytes *int64 `json:"disk_bytes,omitempty"`
	// DiskFreeBytes and DiskTotalBytes are the available and total bytes on the filesystem holding this node's state dir.
	DiskFreeBytes  *int64 `json:"disk_free_bytes,omitempty"`
	DiskTotalBytes *int64 `json:"disk_total_bytes,omitempty"`
}
