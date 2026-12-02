// Package testllm reads OP_TEST_LLM, the one switch that points lab and test sessions at a local model.
package testllm

import (
	"fmt"
	"strconv"
	"strings"
)

// Env is the variable that holds the switch.
const Env = "OP_TEST_LLM"

// PoolTokens is the shared token pool the engine serves.
const PoolTokens = 262144

const (
	defaultSessions = 4
	defaultCtx      = 60000
)

// Config is the endpoint and model a lab run uses in place of a tool's own.
type Config struct {
	OpenAI, Anthropic, Model, Effort string
	Sessions, Ctx                    int
}

// Parse reads "openai=<url>,anthropic=<url>,model=<name>[,effort=<level>][,sessions=<n>][,ctx=<n>]".
// An empty string is no switch: nil, nil.
func Parse(s string) (*Config, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	c := &Config{Effort: "off", Sessions: defaultSessions, Ctx: defaultCtx}
	for _, part := range strings.Split(s, ",") {
		key, val, ok := strings.Cut(part, "=")
		if !ok || val == "" {
			return nil, fmt.Errorf("%s: %q is not key=value", Env, part)
		}
		switch key {
		case "openai":
			c.OpenAI = val
		case "anthropic":
			c.Anthropic = val
		case "model":
			c.Model = val
		case "effort":
			switch val {
			case "off", "low", "medium", "high":
				c.Effort = val
			default:
				return nil, fmt.Errorf("%s: effort %q is not off, low, medium or high", Env, val)
			}
		case "sessions", "ctx":
			n, err := strconv.Atoi(val)
			if err != nil || n < 1 {
				return nil, fmt.Errorf("%s: %s %q is not a positive number", Env, key, val)
			}
			if key == "sessions" {
				c.Sessions = n
			} else {
				c.Ctx = n
			}
		default:
			return nil, fmt.Errorf("%s: unknown key %q", Env, key)
		}
	}
	for _, req := range []struct{ name, val string }{{"openai", c.OpenAI}, {"anthropic", c.Anthropic}, {"model", c.Model}} {
		if req.val == "" {
			return nil, fmt.Errorf("%s: the key %s is missing", Env, req.name)
		}
	}
	return c, nil
}

// Check refuses the live node and a session count the engine's pool cannot hold.
func (c *Config) Check(live bool) error {
	if live {
		return fmt.Errorf("%s is set and this is the live node", Env)
	}
	if n := c.Sessions * c.Ctx; n > PoolTokens {
		return fmt.Errorf("%s: sessions x ctx is %d, the pool holds %d", Env, n, PoolTokens)
	}
	return nil
}

// Guard is the check a verb that touches the live node runs: value is OP_TEST_LLM as the verb sees it.
func Guard(value string, live bool, stateDir string) error {
	if strings.TrimSpace(value) == "" || !live {
		return nil
	}
	return fmt.Errorf("%s is set and this is the live node (state folder %s)", Env, stateDir)
}

// FromEnv is the switch in a KEY=value environment, nil when unset or malformed (the node refused a
// malformed one at start).
func FromEnv(env []string) *Config {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, Env+"="); ok {
			c, err := Parse(v)
			if err != nil {
				return nil
			}
			return c
		}
	}
	return nil
}
