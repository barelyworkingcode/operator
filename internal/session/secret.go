package session

import (
	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/secret"
)

const (
	DeliverFD  = "fd"
	DeliverEnv = "env"

	// MaxSecretBytes bounds one secret value.
	MaxSecretBytes = 64 << 10
)

// Secret is a value on its way to a harness. The node keeps it in memory only.
type Secret struct {
	Name    string `json:"name"`
	Deliver string `json:"deliver"`
	Env     string `json:"env,omitempty"`
	Value   string `json:"value"`
}

// String and GoString keep the value out of any %v, %+v or %#v.
func (s Secret) String() string   { return "secret " + s.Name }
func (s Secret) GoString() string { return s.String() }

// checkSecrets answers bad_params naming the secret, never its value.
func checkSecrets(secrets []Secret) error {
	names, envs, fds := map[string]bool{}, map[string]bool{}, 0
	for _, s := range secrets {
		if err := secret.ValidName(s.Name); err != nil {
			return badParams("%v", err)
		}
		if names[s.Name] {
			return badParams("secret %s is given twice", s.Name)
		}
		names[s.Name] = true
		switch s.Deliver {
		case DeliverFD:
			if s.Env != "" {
				return badParams("secret %s: env is set only when deliver is env", s.Name)
			}
			if fds++; fds > 1 {
				return badParams("secret %s: at most one secret is delivered on a descriptor", s.Name)
			}
		case DeliverEnv:
			if err := secret.ValidEnvName(s.Env); err != nil {
				return badParams("secret %s: %v", s.Name, err)
			}
			if envs[s.Env] {
				return badParams("secret %s: variable %s is set by another secret", s.Name, s.Env)
			}
			envs[s.Env] = true
		default:
			return badParams("secret %s: deliver is fd or env", s.Name)
		}
		if s.Value == "" || len(s.Value) > MaxSecretBytes || strings.ContainsRune(s.Value, 0) {
			return badParams("secret %s: the value is empty, over %d bytes, or holds a NUL", s.Name, MaxSecretBytes)
		}
	}
	return nil
}

// logSecrets writes one line per handover. It names the secret and where it went, never the value.
func (m *Manager) logSecrets(session string, secrets []Secret, trace string) {
	for _, s := range secrets {
		where := "on fd 3"
		if s.Deliver == DeliverEnv {
			where = "in " + s.Env
		}
		m.log(session, "session.secret", "info", fmt.Sprintf("gave %s to %s %s", s.Name, session, where), trace, nil)
	}
}
