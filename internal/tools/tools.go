package tools

type Tool struct {
	Name    string
	Adapter string
	// AdapterOnly is an adapter that is no tool of its own: a record names it with --adapter, and the
	// tool's name is the owner's.
	AdapterOnly bool
}

var known = []Tool{
	{Name: "claude", Adapter: "claude-stream-json"},
	{Name: "codex", Adapter: "codex-app-server"},
	{Name: "pi", Adapter: "pi-rpc"},
	{Name: "agy", Adapter: "agy-stream-json"},
	{Name: "agy-acp", Adapter: "agy-acp", AdapterOnly: true},
	{Name: "terminal", Adapter: "terminal", AdapterOnly: true},
}

// Known is the tools op finds on a host by their own names; an adapter-only entry is not one.
func Known() []Tool {
	var out []Tool
	for _, t := range known {
		if !t.AdapterOnly {
			out = append(out, t)
		}
	}
	return out
}

func Lookup(name string) (Tool, bool) {
	for _, t := range known {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

func Names() []string {
	var names []string
	for _, t := range Known() {
		names = append(names, t.Name)
	}
	return names
}

// Adapters are the values of --adapter.
func Adapters() []string {
	names := make([]string, len(known))
	for i, t := range known {
		names[i] = t.Name
	}
	return names
}

// DefaultArgs are the launch args a host or worker gives a known tool when its owner set none.
func DefaultArgs(tool string) []string {
	if tool == "claude" {
		return []string{"--effort", "medium"}
	}
	return nil
}
