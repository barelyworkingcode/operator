package repair

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
)

// Add appends an item to list. The text is flattened to one line.
func (r *Report) Add(list *[]Item, step, text, command string) {
	*list = append(*list, Item{Step: step, Text: oneLine(text), Command: command})
}

// ExitCode is 0 when the node is up and nothing could not be fixed, else 1. A still-down item
// does not change it.
func (r *Report) ExitCode() int {
	r.Exit = 1
	if r.After.NodeUp && len(r.CouldNotFix) == 0 {
		r.Exit = 0
	}
	return r.Exit
}

// Markdown is the text of the report. Stdout and both files hold these bytes; call it after Write
// so the report line names the file.
func (r *Report) Markdown() string {
	var b strings.Builder
	b.WriteString("# op node repair\n")
	fmt.Fprintf(&b, "report: %s\nat: %s\nstate folder: %s\n\n", r.Report, r.At, r.StateDir)
	b.WriteString("## State\n")
	st := r.State
	fmt.Fprintf(&b, "- node pid file: %s\n", pidFileText(st.PIDFile))
	fmt.Fprintf(&b, "- node processes: %s\n", pidsText(st.NodePIDs))
	fmt.Fprintf(&b, "- installed build: %s\n", buildText(st.Installed, "unknown"))
	fmt.Fprintf(&b, "- running build: %s\n", runningText(st.Running, st.PIDFile.Present))
	fmt.Fprintf(&b, "- running build matches installed: %s\n", matchText(st.BuildMatch))
	fmt.Fprintf(&b, "- upgrade.json: %s\n", st.Rollback.UpgradeRecord)
	fmt.Fprintf(&b, "- stub conversations: %d\n", len(st.Stubs))
	if r.After.NodeUp {
		fmt.Fprintf(&b, "- node after repair: pid %d, %s, matches installed: %s\n", r.After.PID, buildText(r.After.Running, "unknown"), matchText(r.After.BuildMatch))
	} else {
		b.WriteString("- node after repair: not running\n")
	}
	writeList(&b, "Fixed", r.Fixed)
	writeList(&b, "Could not fix", r.CouldNotFix)
	writeList(&b, "Still down", r.StillDown)
	return b.String()
}

func writeList(b *strings.Builder, title string, items []Item) {
	fmt.Fprintf(b, "\n## %s\n", title)
	if len(items) == 0 {
		b.WriteString("- none\n")
		return
	}
	for _, it := range items {
		fmt.Fprintf(b, "- %s: %s", it.Step, it.Text)
		if it.Command != "" {
			fmt.Fprintf(b, "; run: %s", it.Command)
		}
		b.WriteByte('\n')
	}
}

func pidFileText(p PIDFile) string {
	switch {
	case !p.Present:
		return "none"
	case p.PID == 0:
		return "unreadable"
	case !p.Alive:
		return fmt.Sprintf("pid %d, not running (stale)", p.PID)
	case !p.IsNode:
		return fmt.Sprintf("pid %d, alive, not an op node (pid reused, stale)", p.PID)
	}
	return fmt.Sprintf("pid %d, alive, op node", p.PID)
}

func pidsText(pids []int) string {
	if len(pids) == 0 {
		return "none"
	}
	s := make([]string, len(pids))
	for i, p := range pids {
		s[i] = fmt.Sprint(p)
	}
	return strings.Join(s, ", ")
}

func buildText(b Build, unknown string) string {
	if b.Version == "" {
		if b.Error != "" {
			return fmt.Sprintf("%s at %s (%s)", unknown, b.Path, b.Error)
		}
		return unknown
	}
	s := b.Version + " " + b.Commit
	if b.Path != "" {
		s += " at " + b.Path
	}
	return s
}

func runningText(b Build, haveRecord bool) string {
	if b.Version == "" {
		if haveRecord {
			return "unknown (node.json holds no build)"
		}
		return "unknown (no node.json)"
	}
	return buildText(b, "unknown")
}

func matchText(m *bool) string {
	switch {
	case m == nil:
		return "unknown"
	case *m:
		return "yes"
	}
	return "no"
}

// and repair-last.md (replaced), and returns the stamped path. It sets r.Report first, so the
// bytes it writes name their own file.
func (r *Report) Write(stateDir string) (string, error) {
	dir := filepath.Join(stateDir, "log")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create %s: %w", dir, err)
	}
	stamp := time.Now().UTC().Format(stampLayout)
	if t, err := time.Parse(time.RFC3339, r.At); err == nil {
		stamp = t.UTC().Format(stampLayout)
	}
	path := filepath.Join(dir, "repair-"+stamp+".md")
	for n := 2; exists(path); n++ {
		path = filepath.Join(dir, fmt.Sprintf("repair-%s-%d.md", stamp, n))
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	r.Report = abs
	data := []byte(r.Markdown())
	if err := atomicfile.Write(path, data, 0o600); err != nil {
		r.Report = ""
		return "", err
	}
	if err := atomicfile.Write(filepath.Join(dir, "repair-last.md"), data, 0o600); err != nil {
		return abs, err
	}
	return abs, nil
}
