package executor

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ProbeBinary only reads local command metadata. Detection never authenticates
// against a provider or makes a paid request.
func ProbeBinary(ctx context.Context, id, name, command string) ProbeResult {
	if command == "" {
		command = id
	}
	result := ProbeResult{ID: id, DisplayName: name, AuthState: "unknown"}
	path, err := exec.LookPath(command)
	if err != nil {
		return result
	}
	result.Installed, result.BinaryPath = true, path
	output, err := exec.CommandContext(ctx, path, "--version").CombinedOutput()
	if err == nil {
		result.Version = strings.TrimSpace(string(output))
	}
	return result
}

func LocalAuth(env, homeEnv, defaultHome string) bool {
	if os.Getenv(env) != "" {
		return true
	}
	home := os.Getenv(homeEnv)
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		home = filepath.Join(userHome, defaultHome)
	}
	stat, err := os.Stat(filepath.Join(home, "auth.json"))
	return err == nil && !stat.IsDir()
}

func JSONString(raw json.RawMessage) string {
	var value string
	_ = json.Unmarshal(raw, &value)
	return value
}

func EventError(event map[string]json.RawMessage) string {
	var detail map[string]json.RawMessage
	_ = json.Unmarshal(event["error"], &detail)
	message := JSONString(detail["message"])
	if message == "" {
		message = JSONString(event["message"])
	}
	if message == "" {
		message = JSONString(event["error"])
	}
	if message == "" {
		message = "agent returned an error"
	}
	return message
}

func QuoteShell(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
