package capabilities

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

func loadRegistry(path string) (map[string]registryEntry, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]registryEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
		return nil, fmt.Errorf("MCP registry must be a JSON object")
	}
	out := make(map[string]registryEntry, len(entries))
	for name, data := range entries {
		if !nameRE.MatchString(name) {
			return nil, fmt.Errorf("unsafe MCP name %q", name)
		}
		var original map[string]any
		if err := json.Unmarshal(data, &original); err != nil || original == nil {
			return nil, fmt.Errorf("MCP %q must be an object", name)
		}
		for key := range original {
			switch key {
			case "url", "command", "args", "env_vars", "bearer_token_env_var", "startup_timeout_sec", "tool_timeout_sec":
			default:
				return nil, fmt.Errorf("MCP %q has unsupported field %q", name, key)
			}
		}
		var entry registryEntry
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&entry); err != nil {
			return nil, fmt.Errorf("MCP %q: %w", name, err)
		}
		if (entry.URL == "") == (entry.Command == "") {
			return nil, fmt.Errorf("MCP %q needs exactly one URL or command", name)
		}
		if entry.URL != "" && strings.TrimSpace(entry.URL) == "" || entry.Command != "" && strings.TrimSpace(entry.Command) == "" {
			return nil, fmt.Errorf("MCP %q has an empty URL or command", name)
		}
		if entry.URL != "" && (len(entry.Args) > 0 || len(entry.EnvVars) > 0 || entry.StartupTimeoutSec > 0) {
			return nil, fmt.Errorf("MCP %q stdio fields require command", name)
		}
		if entry.Command != "" && entry.BearerTokenEnvVar != "" {
			return nil, fmt.Errorf("MCP %q bearer variable requires URL", name)
		}
		if (original["startup_timeout_sec"] != nil && entry.StartupTimeoutSec <= 0) || (original["tool_timeout_sec"] != nil && entry.ToolTimeoutSec <= 0) {
			return nil, fmt.Errorf("MCP %q timeout must be positive", name)
		}
		seenEnv := map[string]bool{}
		for _, s := range entry.EnvVars {
			if !nameRE.MatchString(s) || seenEnv[s] {
				return nil, fmt.Errorf("MCP %q has invalid environment name", name)
			}
			seenEnv[s] = true
		}
		if entry.BearerTokenEnvVar != "" && !nameRE.MatchString(entry.BearerTokenEnvVar) {
			return nil, fmt.Errorf("MCP %q has invalid bearer variable", name)
		}
		out[name] = entry
	}
	return out, nil
}

func native(entry registryEntry, engine string, enabled bool) (map[string]any, error) {
	out := map[string]any{}
	if entry.URL != "" {
		out["url"] = entry.URL
	} else {
		out["command"] = entry.Command
	}
	if len(entry.Args) > 0 {
		out["args"] = entry.Args
	}
	if engine == "codex" {
		if len(entry.EnvVars) > 0 {
			out["env_vars"] = entry.EnvVars
		}
		if entry.BearerTokenEnvVar != "" {
			out["bearer_token_env_var"] = entry.BearerTokenEnvVar
		}
		if entry.StartupTimeoutSec > 0 {
			out["startup_timeout_sec"] = entry.StartupTimeoutSec
		}
		if entry.ToolTimeoutSec > 0 {
			out["tool_timeout_sec"] = entry.ToolTimeoutSec
		}
	} else {
		if entry.StartupTimeoutSec > 0 || entry.ToolTimeoutSec > 0 {
			return nil, fmt.Errorf("MCP timeout unsupported by %s", engine)
		}
		if len(entry.EnvVars) > 0 {
			env := map[string]any{}
			for _, name := range entry.EnvVars {
				env[name] = "${" + name + "}"
			}
			out["env"] = env
		}
		if entry.BearerTokenEnvVar != "" {
			out["headers"] = map[string]any{"Authorization": "Bearer ${" + entry.BearerTokenEnvVar + "}"}
		}
	}
	if engine != "agy" {
		out["enabled"] = enabled
	}
	return out, nil
}
