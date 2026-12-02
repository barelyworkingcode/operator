package adapter

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"barelyworkingcode/operator/internal/atomicfile"
)

// Truster marks a folder trusted in the harness's own config, so the harness shows no trust prompt.
type Truster interface{ TrustDir(dir string) error }

// TrustDir sets projects[dir].hasTrustDialogAccepted, and the same key for dir's symlink-resolved
// path, in the user's .claude.json and keeps every other key. It also sets hasCompletedOnboarding
// true when the file has no such key, so a fresh config skips the theme picker and security notes;
// it holds no credential. It writes once, and nothing when every key is already set.
func (claude) TrustDir(dir string) error {
	path, err := claudeConfigPath()
	if err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	doc := map[string]json.RawMessage{}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if fi, serr := os.Stat(path); serr == nil {
			mode = fi.Mode().Perm()
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		if doc == nil {
			doc = map[string]json.RawMessage{}
		}
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("read %s: %w", path, err)
	}
	projects := map[string]json.RawMessage{}
	if raw, ok := doc["projects"]; ok {
		if err := json.Unmarshal(raw, &projects); err != nil {
			return fmt.Errorf("read projects of %s: %w", path, err)
		}
	}
	if projects == nil {
		projects = map[string]json.RawMessage{}
	}
	changed := false
	for _, key := range trustKeys(dir) {
		project := map[string]json.RawMessage{}
		if raw, ok := projects[key]; ok {
			if err := json.Unmarshal(raw, &project); err != nil {
				return fmt.Errorf("read project %s of %s: %w", key, path, err)
			}
		}
		if project == nil {
			project = map[string]json.RawMessage{}
		}
		if string(project["hasTrustDialogAccepted"]) == "true" {
			continue
		}
		project["hasTrustDialogAccepted"] = json.RawMessage("true")
		if projects[key], err = json.Marshal(project); err != nil {
			return err
		}
		changed = true
	}
	// A fresh config has no onboarding key, so Claude's terminal view opens on the theme picker.
	// A key the user set, either way, is theirs.
	if _, ok := doc["hasCompletedOnboarding"]; !ok {
		doc["hasCompletedOnboarding"] = json.RawMessage("true")
		changed = true
	}
	if !changed {
		return nil
	}
	if doc["projects"], err = json.Marshal(projects); err != nil {
		return err
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(out, '\n'), mode)
}

// trustKeys is dir, plus its resolved path when that differs; the harness keys trust by real path.
func trustKeys(dir string) []string {
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		return []string{dir, real}
	}
	return []string{dir}
}

func claudeConfigPath() (string, error) {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, ".claude.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find the home folder: %w", err)
	}
	return filepath.Join(home, ".claude.json"), nil
}
