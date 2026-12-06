package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/secret"
)

// ResolveConfigSecrets reads only the selected configuration's bindings from the launching store.
func ResolveConfigSecrets(store interface{ Get(string) (string, error) }, tool string, config hosts.ToolConfig, host string) ([]Secret, error) {
	out := []Secret{}
	for _, b := range config.Secrets {
		if store == nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: "this node has no secret store"}
		}
		value, err := store.Get(b.Secret)
		var pathErr *secret.PathReadError
		if errors.As(err, &pathErr) {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: pathErr.Error(), Hint: pathErr.Hint()}
		}
		if errors.Is(err, secret.ErrNotFound) {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("configuration %s of %s binds %s, which the secret store of %s lacks", config.Name, tool, b.Secret, host), Hint: "op secret add " + b.Secret}
		}
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeFailed, Message: fmt.Sprintf("cannot read secret %s of configuration %s of %s", b.Secret, config.Name, tool)}
		}
		out = append(out, Secret{Name: b.Secret, Deliver: DeliverEnv, Env: b.Env, Value: value})
	}
	return out, checkSecrets(out)
}

func (m *Manager) recordedConfig(tool, config, projectName string) (hosts.ToolConfig, error) {
	rec, err := m.recordedToolFor(tool, config, projectName)
	if err != nil {
		return hosts.ToolConfig{}, err
	}
	return rec.Config(config)
}

func (m *Manager) configSecrets(tool, config string) ([]Secret, error) {
	return m.configSecretsFor(tool, config, "")
}

func (m *Manager) configSecretsFor(tool, config, projectName string) ([]Secret, error) {
	c, err := m.recordedConfig(tool, config, projectName)
	if err != nil {
		return nil, err
	}
	return ResolveConfigSecrets(m.store, tool, c, hosts.Local)
}

func (m *Manager) resolveConfigSecrets(caller protocol.Caller, tool, config, projectName string, delivered []ConfigValue, preResolved *[]Secret) ([]Secret, error) {
	if delivered != nil {
		c, err := m.recordedConfig(tool, config, projectName)
		if err != nil {
			return nil, err
		}
		return BindConfigValues(tool, c, delivered)
	}
	if preResolved != nil {
		return *preResolved, nil
	}
	if config == "" {
		return nil, nil
	}
	secrets, err := m.configSecretsFor(tool, config, projectName)
	if err != nil {
		return nil, configStoreError(err, caller, tool, config)
	}
	return secrets, nil
}

func checkConfigSecrets(secrets *[]Secret) error {
	for _, s := range configSecretValues(secrets) {
		if s.Deliver != DeliverEnv {
			return badParams("configuration secret %s must use an environment variable", s.Name)
		}
	}
	return checkSecrets(configSecretValues(secrets))
}

func mergeConfigSecrets(other, config []Secret) ([]Secret, error) {
	for _, c := range config {
		for _, b := range other {
			if b.Deliver == DeliverEnv && b.Env == c.Env {
				return nil, badParams("configuration secret %s and host or project secret %s are both bound to variable %s", c.Name, b.Name, c.Env)
			}
		}
	}
	return append(append([]Secret(nil), other...), config...), nil
}

func configSecretValues(secrets *[]Secret) []Secret {
	if secrets == nil {
		return nil
	}
	return *secrets
}

// Null means node resolution locally, but even null is forbidden on the tailnet.
func checkConfigSecretPresence(caller protocol.Caller, params json.RawMessage) error {
	var fields struct {
		ConfigSecrets json.RawMessage `json:"config_secrets"`
		ConfigValues  json.RawMessage `json:"config_values"`
		BoundProject  string          `json:"bound_project"`
	}
	if err := json.Unmarshal(params, &fields); err != nil {
		return badParams("invalid configuration secrets params")
	}
	if fields.ConfigValues != nil && (fields.ConfigSecrets != nil || fields.BoundProject != "") {
		return badParams("config_values cannot accompany config_secrets or bound_project")
	}
	if caller.Carrier == protocol.CarrierTailnet && fields.ConfigSecrets != nil {
		return &protocol.Error{Code: protocol.CodeForbidden, Message: "configuration secrets are not served to the tailnet"}
	}
	return nil
}

// ConfigValue carries a configuration's value without choosing its environment variable.
type ConfigValue struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// BindConfigValues pairs delivered values with the node's recorded bindings.
func BindConfigValues(tool string, config hosts.ToolConfig, values []ConfigValue) ([]Secret, error) {
	bound := make(map[string]bool)
	for _, b := range config.Secrets {
		bound[b.Secret] = true
	}
	delivered := make(map[string]string)
	for _, v := range values {
		if secret.ValidName(v.Name) != nil || !bound[v.Name] || delivered[v.Name] != "" || v.Value == "" {
			return nil, badParams("invalid configuration value for secret %s", v.Name)
		}
		delivered[v.Name] = v.Value
	}
	out := []Secret{}
	for _, b := range config.Secrets {
		value, ok := delivered[b.Secret]
		if !ok {
			return nil, &protocol.Error{Code: protocol.CodeNotFound, Message: fmt.Sprintf("configuration %s of %s binds %s, which the start did not deliver", config.Name, tool, b.Secret), Hint: "op secret add " + b.Secret + " on the node that starts the session"}
		}
		out = append(out, Secret{Name: b.Secret, Deliver: DeliverEnv, Env: b.Env, Value: value})
	}
	return out, checkSecrets(out)
}

func configStoreError(err error, caller protocol.Caller, tool, config string) error {
	var pe *protocol.Error
	if caller.Carrier == protocol.CarrierTailnet && errors.As(err, &pe) && pe.Code == protocol.CodeNotFound && strings.HasPrefix(pe.Hint, "op secret add ") {
		pe.Hint = fmt.Sprintf("a host holds no secrets: start the session from the node that stores %s, with op start <host> %s --config %s", strings.TrimPrefix(pe.Hint, "op secret add "), tool, config)
	}
	return err
}
