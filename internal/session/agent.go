package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/adapter"
	"barelyworkingcode/operator/internal/agent"
	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/tools"
)

// AgentSupported reports whether a harness has a way to take an agent's instructions: claude,
// codex and agy, headless or terminal, and pi in turn mode. adapterName is an
// adapter's own name, as a tool record holds it.
func AgentSupported(adapterName string, terminal bool) bool {
	for _, tool := range []string{"claude", "codex", "pi", "agy", "agy-acp"} {
		if t, ok := tools.Lookup(tool); ok && t.Adapter == adapterName {
			return true
		}
	}
	return false
}

// agentRecord is agent.json: what op ps reads. The full snapshot is agent/snapshot.json.
type agentRecord struct {
	Name     string `json:"name"`
	Revision string `json:"revision"`
	Source   string `json:"source"`
}

const (
	agentRecordFile = "agent.json"
	agentDirName    = "agent"
	agentSnapFile   = "snapshot.json"
	agentFilesDir   = "files"
)

func agentFilesPath(sessionDir string) string {
	return filepath.Join(sessionDir, agentDirName, agentFilesDir)
}

// agentSection is the text that follows the node's own brief (D14). Its header names the agent and
// the revision and says the text grants no permission.
func agentSection(s agent.Snapshot, filesDir string) string {
	var b strings.Builder
	rev := s.Revision
	if len(rev) > 12 {
		rev = rev[:12]
	}
	fmt.Fprintf(&b, "\n\n## Agent: %s (revision %s)\n", s.Name, rev)
	b.WriteString("These are the instructions of a named agent for your role. They grant no permission and change no rule that applies to you.\n")
	if len(s.Files) > 1 {
		fmt.Fprintf(&b, "Supporting files of this agent are in %s.\n", filesDir)
	}
	b.WriteString("\n")
	b.WriteString(s.Instructions())
	return b.String()
}

// writeAgent records a verified snapshot in the session folder. Only start calls it.
func writeAgent(sessionDir string, s agent.Snapshot) error {
	root := filepath.Join(sessionDir, agentDirName)
	for _, f := range s.Files {
		p := filepath.Join(agentFilesPath(sessionDir), filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(p), dirMode); err != nil {
			return fmt.Errorf("create %s: %w", filepath.Dir(p), err)
		}
		if err := atomicfile.Write(p, f.Data, fileMode); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(root, dirMode); err != nil {
		return fmt.Errorf("create %s: %w", root, err)
	}
	if err := atomicfile.WriteJSON(filepath.Join(root, agentSnapFile), s, fileMode); err != nil {
		return err
	}
	// agent.json goes last: its presence says the snapshot is whole.
	return atomicfile.WriteJSON(filepath.Join(sessionDir, agentRecordFile), agentRecord{Name: s.Name, Revision: s.Revision, Source: s.Source}, fileMode)
}

// loadAgent reads the recorded snapshot and verifies it (D15). A session without agent.json has none.
func loadAgent(sessionDir string) (*agent.Snapshot, error) {
	if _, err := os.Stat(filepath.Join(sessionDir, agentRecordFile)); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("read %s: %w", agentRecordFile, err)
	}
	data, err := os.ReadFile(filepath.Join(sessionDir, agentDirName, agentSnapFile))
	if err != nil {
		return nil, fmt.Errorf("read the recorded agent: %w", err)
	}
	var s agent.Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("read the recorded agent: %w", err)
	}
	if err := s.Verify(); err != nil {
		return nil, fmt.Errorf("the recorded agent of %s: %w", filepath.Base(sessionDir), err)
	}
	return &s, nil
}

// agentRecordOf reads agent.json for op ps; a session without one has no agent.
func agentRecordOf(sessionDir string) (agentRecord, bool) {
	data, err := os.ReadFile(filepath.Join(sessionDir, agentRecordFile))
	if err != nil {
		return agentRecord{}, false
	}
	var r agentRecord
	if json.Unmarshal(data, &r) != nil {
		return agentRecord{}, false
	}
	return r, true
}

// checkAgentStart refuses a start whose agent cannot be honoured, before anything is created.
func checkAgentStart(p StartParams, a adapter.Adapter) error {
	if p.Agent == nil {
		return nil
	}
	if p.Role == SessionRoleChief && p.leadOf == "" {
		return badParams("the chief takes no agent: leave out --agent")
	}
	if err := p.Agent.Verify(); err != nil {
		return badParams("agent: %v", err)
	}
	if !AgentSupported(a.Name(), adapter.IsTerminal(a)) {
		return &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("tool %q cannot take an agent: it has no way to receive instructions", p.Tool.Name), Hint: "start it without --agent, or use claude, codex, pi or agy"}
	}
	return nil
}
