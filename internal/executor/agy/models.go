package agy

import (
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strings"
)

var modelEffortSuffixes = []string{"-xhigh", "-medium", "-high", "-low", "-max"}

// NormalizeModelID strips a trailing reasoning-effort suffix from an agy model
// variant (e.g. "model-alpha-low" -> "model-alpha").
func NormalizeModelID(id string) string {
	id = strings.TrimSpace(id)
	lower := strings.ToLower(id)
	for _, suffix := range modelEffortSuffixes {
		if strings.HasSuffix(lower, suffix) && len(id) > len(suffix) {
			return id[:len(id)-len(suffix)]
		}
	}
	return id
}

// ParseModelList extracts sorted, deduplicated base model IDs from `agy models` output.
func ParseModelList(out []byte) []string {
	seen := map[string]bool{}
	var models []string
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		token := fields[0]
		if strings.HasPrefix(token, "-") || strings.ContainsAny(token, ":()") {
			continue
		}
		base := NormalizeModelID(token)
		if base == "" || seen[base] {
			continue
		}
		seen[base] = true
		models = append(models, base)
	}
	sort.Strings(models)
	return models
}

// ListModels invokes `<command> models` and returns sorted base model IDs.
func (Executor) ListModels(ctx context.Context, command string) ([]string, error) {
	if strings.TrimSpace(command) == "" {
		command = "agy"
	}
	cmd := exec.CommandContext(ctx, command, "models")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("agy models: %w", err)
	}
	models := ParseModelList(out)
	if len(models) == 0 {
		return nil, fmt.Errorf("agy models returned no models")
	}
	return models, nil
}
