package sessions

import (
	"context"
	"errors"
	"fmt"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/hostenv"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/client"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/project"
	"barelyworkingcode/operator/internal/secret"
	"barelyworkingcode/operator/internal/session"
)

// ConfigValues reads the host's binding names before reading this machine's values.
func ConfigValues(ctx context.Context, conn *client.Conn, store interface{ Get(string) (string, error) }, host, tool, config string) (string, []session.ConfigValue, error) {
	var result session.ToolsResult
	if err := conn.Call(ctx, "tools", struct{}{}, &result); err != nil {
		return "", nil, link.NodeCallError(host, err)
	}
	for _, t := range result.Tools {
		if t.Name != tool {
			continue
		}
		if len(t.Configs) == 0 {
			return "", nil, nil
		}
		if config == "" {
			config = t.Default
		}
		for _, c := range t.Configs {
			if c.Name != config {
				continue
			}
			var values []session.ConfigValue
			for _, name := range c.Secrets {
				if store == nil {
					return "", nil, &base.Error{Code: base.CodeFailed, Message: "this machine has no secret store"}
				}
				value, err := store.Get(name)
				var pathErr *secret.PathReadError
				if errors.As(err, &pathErr) {
					return "", nil, &base.Error{Code: base.CodeNotFound, Message: pathErr.Error(), Hint: pathErr.Hint()}
				}
				if errors.Is(err, secret.ErrNotFound) {
					return "", nil, &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("configuration %s of %s on %s binds %s, which this machine's secret store lacks", config, tool, host, name), Hint: "op secret add " + name}
				}
				if err != nil {
					return "", nil, &base.Error{Code: base.CodeFailed, Message: "cannot read secret " + name}
				}
				values = append(values, session.ConfigValue{Name: name, Value: value})
			}
			return config, values, nil
		}
		return "", nil, &base.Error{Code: base.CodeNotFound, Message: fmt.Sprintf("tool %s has no configuration %s on %s", tool, config, host), Hint: "op tool ls " + host}
	}
	return "", nil, nil
}

// HostToolOrBlank returns host's recorded tool, or a blank hosts.Tool{Name: toolName} if not found.
func HostToolOrBlank(deps base.Deps, host, toolName string) (hosts.Tool, error) {
	file, err := hostenv.HostLoad(deps)
	if err != nil {
		return hosts.Tool{}, err
	}
	if rec, ok := file.ToolFor(host, toolName); ok {
		return rec, nil
	}
	return hosts.Tool{Name: toolName}, nil
}

// ResolveToolConfig applies any project-scoped tool overrides and looks up configName on rec.
func ResolveToolConfig(stateDir, host, toolName string, rec hosts.Tool, projectName, configName string) (hosts.ToolConfig, error) {
	if projectName != "" {
		if pf, perr := project.Load(stateDir); perr == nil {
			if proj, ok := pf.Find(projectName); ok {
				rec = proj.ToolWith(rec)
			}
		}
	}
	cfg, err := rec.Config(configName)
	if err != nil {
		return hosts.ToolConfig{}, &base.Error{
			Code:    base.CodeNotFound,
			Message: fmt.Sprintf("tool %s has no configuration %s on %s", toolName, configName, host),
			Hint:    "op tool ls " + host,
		}
	}
	return cfg, nil
}

// ResolveToolConfigSecrets resolves configName on rec (with any project overrides) and its secret values.
func ResolveToolConfigSecrets(deps base.Deps, host, toolName string, rec hosts.Tool, projectName, configName string) (hosts.ToolConfig, []session.Secret, error) {
	cfg, err := ResolveToolConfig(deps.StateDir, host, toolName, rec, projectName, configName)
	if err != nil {
		return hosts.ToolConfig{}, nil, err
	}
	secrets, err := session.ResolveConfigSecrets(deps.Secrets, toolName, cfg, host)
	if err != nil {
		return hosts.ToolConfig{}, nil, link.NodeCallError(host, err)
	}
	return cfg, secrets, nil
}
