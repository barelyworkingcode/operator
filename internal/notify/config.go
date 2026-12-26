package notify

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/atomicfile"
)

const (
	configFile   = "notify.json"
	defaultQuiet = 5 * time.Minute
)

type Config struct {
	Kind        string `json:"kind,omitempty"`
	Quiet       string `json:"quiet,omitempty"`
	PushoverURL string `json:"pushover_url,omitempty"`
	// Classes lists the classes that may push; unset lets every class through.
	Classes []string `json:"classes,omitempty"`
	// Device names the Pushover devices a push goes to, comma separated; unset sends to all.
	Device string `json:"device,omitempty"`
	// NodeDown controls node-down notifications; unset or true sends them, false turns them off.
	NodeDown *bool `json:"node_down,omitempty"`
	// APNs turns on with ApnsKeyID; the key itself is the secret apns-key. ApnsURL replaces both Apple endpoints.
	ApnsKeyID  string `json:"apns_key_id,omitempty"`
	ApnsTeamID string `json:"apns_team_id,omitempty"`
	ApnsURL    string `json:"apns_url,omitempty"`
}

const maxDeviceName = 25

var configKeys = []string{"kind", "quiet", "pushover_url", "classes", "device", "node_down", "apns_key_id", "apns_team_id", "apns_url"}

func ConfigPath(stateDir string) string { return filepath.Join(stateDir, configFile) }

func Default() Config { return Config{Kind: KindPushover, Quiet: defaultQuiet.String()} }

func (c Config) QuietPeriod() time.Duration {
	if c.Quiet == "" {
		return defaultQuiet
	}
	d, _ := time.ParseDuration(c.Quiet)
	return d
}

// LoadConfig reports false when notify.json does not exist. An error names the key at fault.
func LoadConfig(stateDir string) (Config, bool, error) {
	var c Config
	path := ConfigPath(stateDir)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, false, nil
	}
	if err != nil {
		return c, false, fmt.Errorf("read %s: %w", path, err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(b, &keys); err != nil {
		return c, false, fmt.Errorf("decode %s: %w", path, err)
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range names {
		if !slices.Contains(configKeys, k) {
			return c, false, fmt.Errorf("%s: unknown key %q; the keys are kind, quiet, pushover_url, classes, device, node_down, apns_key_id, apns_team_id and apns_url", path, k)
		}
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, false, fmt.Errorf("%s: a key has the wrong type: %w", path, err)
	}
	if c.Kind == "" {
		c.Kind = KindPushover
	}
	if c.Kind != KindPushover && c.Kind != KindLog {
		return c, false, fmt.Errorf("%s: kind %q is not pushover or log", path, c.Kind)
	}
	if c.Quiet != "" {
		d, err := time.ParseDuration(c.Quiet)
		if err != nil || d < 0 {
			return c, false, fmt.Errorf("%s: quiet %q is not a duration such as 5m or 0s", path, c.Quiet)
		}
	}
	if c.PushoverURL != "" {
		if err := ValidPushoverURL(c.PushoverURL); err != nil {
			return c, false, fmt.Errorf("%s: %w", path, err)
		}
	}
	for _, cl := range c.Classes {
		if !ValidClass(cl) {
			return c, false, fmt.Errorf("%s: classes entry %q is not one of %s", path, cl, strings.Join(Classes, ", "))
		}
	}
	if c.Device != "" {
		if err := validDevice(c.Device); err != nil {
			return c, false, fmt.Errorf("%s: %w", path, err)
		}
	}
	if err := c.validAPNs(); err != nil {
		return c, false, fmt.Errorf("%s: %w", path, err)
	}
	return c, true, nil
}

// validDevice accepts a comma list of Pushover device names: letters, digits, _ and -, 25 at most each.
func validDevice(list string) error {
	for _, d := range strings.Split(list, ",") {
		ok := d != "" && len(d) <= maxDeviceName
		for _, r := range d {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
				ok = false
			}
		}
		if !ok {
			return fmt.Errorf("device %q is not a comma list of names of letters, digits, _ and -, each up to %d characters", list, maxDeviceName)
		}
	}
	return nil
}

func SaveConfig(stateDir string, c Config) error {
	return atomicfile.WriteJSON(ConfigPath(stateDir), c, 0o600)
}
