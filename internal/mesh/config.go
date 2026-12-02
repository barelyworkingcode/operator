package mesh

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"barelyworkingcode/operator/internal/atomicfile"
	"barelyworkingcode/operator/internal/hosts"
)

const (
	configFile = "mesh.json"
	// DevicePrefix starts the device name of every op node on the tailnet.
	DevicePrefix = "op-"
)

// Config is mesh.json. It holds no secret.
type Config struct {
	Name       string `json:"name"`
	ControlURL string `json:"control_url"`
	OwnerLogin string `json:"owner_login"`
	APIURL     string `json:"api_url"`
	// Tags are the tags the node joined with. A restart advertises them again: a tagged node that
	// advertises none is retagged by the control server, which expires its key.
	Tags []string `json:"tags,omitempty"`
	// Net names the channel: "" or "tailscale", or another peernet implementation.
	Net string `json:"net,omitempty"`
	// LoopDir is the shared registry folder of a loop network.
	LoopDir string `json:"loop_dir,omitempty"`
}

func configPath(stateDir string) string { return filepath.Join(stateDir, configFile) }

// TailnetDir is where Tailscale keeps this node's state.
func TailnetDir(stateDir string) string { return filepath.Join(stateDir, "node", "tailnet") }

// LoadConfig reports false when mesh.json does not exist.
func LoadConfig(stateDir string) (Config, bool, error) {
	var c Config
	b, err := os.ReadFile(configPath(stateDir))
	if errors.Is(err, fs.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, fmt.Errorf("read %s: %w", configPath(stateDir), err)
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, false, fmt.Errorf("decode %s: %w", configPath(stateDir), err)
	}
	if err := ValidName(c.Name); err != nil {
		return c, false, fmt.Errorf("%s: %w", configPath(stateDir), err)
	}
	return c, true, nil
}

func SaveConfig(stateDir string, c Config) error {
	return atomicfile.WriteJSON(configPath(stateDir), c, 0o600)
}

// ValidName applies the host-name rule. The name local is taken by this machine.
func ValidName(name string) error {
	if err := hosts.ValidName(name); err != nil {
		return err
	}
	if name == hosts.Local {
		return fmt.Errorf("%q is the name of this machine in op; use another", name)
	}
	return nil
}

// DefaultName is the short host name, lowercased, with each other character made "-".
func DefaultName(hostname string) string {
	short, _, _ := strings.Cut(hostname, ".")
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return '-'
	}, short)
}

// ValidControlURL accepts an empty URL, which means Tailscale's own control server.
func ValidControlURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%q is not an http or https URL", raw)
	}
	return nil
}
