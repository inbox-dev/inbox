package settings

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/inbox-dev/inbox/internal/executor"
)

// ClassifierConfig optionally overrides the model and reasoning effort used
// for pre-start project routing and background task slug naming.
type ClassifierConfig struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"reasoning_effort,omitempty"`
}

// ResolveClassifierConfig returns the executor config used for routing and
// naming calls, defaulting to low reasoning effort when supported.
func (c Config) ResolveClassifierConfig() executor.Config {
	engine := c.Engines[c.DefaultExecutor]
	cfg := engine.ExecutorConfig(c.Language)
	if model := strings.TrimSpace(c.Classifier.Model); model != "" {
		cfg.Model = model
	}
	if eff := strings.ToLower(strings.TrimSpace(c.Classifier.Effort)); eff != "" {
		cfg.Effort = eff
	} else if adapter, ok := executors.Get(c.DefaultExecutor); ok && adapter.ValidateConfig(executor.Config{Effort: "low"}) == nil {
		cfg.Effort = "low"
	}
	return cfg
}

func validateSubtask(c Config) error {
	if c.Subtask.MaxConcurrent < 0 {
		return fmt.Errorf("subtask.max_concurrent must be non-negative")
	}
	if strings.ContainsAny(c.Subtask.Model, "\r\n\x00") {
		return fmt.Errorf("subtask.model contains a control character")
	}
	if engName := strings.TrimSpace(c.Subtask.Engine); engName != "" {
		if _, ok := executors.Get(engName); !ok {
			return fmt.Errorf("unsupported subtask.engine %q", engName)
		}
		if _, ok := c.Engines[engName]; !ok {
			return fmt.Errorf("subtask.engine %q is missing from engines", engName)
		}
	}
	if eff := strings.ToLower(strings.TrimSpace(c.Subtask.Effort)); eff != "" {
		targetEngine := strings.TrimSpace(c.Subtask.Engine)
		if targetEngine == "" {
			targetEngine = strings.TrimSpace(c.DefaultExecutor)
		}
		if adapter, ok := executors.Get(targetEngine); ok {
			if err := adapter.ValidateConfig(executor.Config{Effort: eff}); err != nil {
				return fmt.Errorf("subtask.reasoning_effort: %w", err)
			}
		}
	}
	return nil
}

func validateClassifier(c Config) error {
	if prefix := strings.TrimSpace(c.ExternalLinkPrefix); prefix != "" {
		if strings.ContainsAny(prefix, " \t\r\n\x00") || !strings.Contains(prefix, "://") {
			return fmt.Errorf("external_link_prefix must be a URI prefix containing \"://\"")
		}
	}
	if strings.ContainsAny(c.Classifier.Model, "\r\n\x00") {
		return fmt.Errorf("classifier.model contains a control character")
	}
	if eff := strings.ToLower(strings.TrimSpace(c.Classifier.Effort)); eff != "" {
		if adapter, ok := executors.Get(strings.TrimSpace(c.DefaultExecutor)); ok {
			if err := adapter.ValidateConfig(executor.Config{Effort: eff}); err != nil {
				return fmt.Errorf("classifier.reasoning_effort: %w", err)
			}
		}
	}
	return nil
}

func validateProjects(c Config) error {
	for name, path := range c.Projects {
		if !safeName(name) || !filepath.IsAbs(path) {
			return fmt.Errorf("project %q must have a safe name and absolute path", name)
		}
		stat, err := os.Stat(path)
		if err != nil || !stat.IsDir() {
			return fmt.Errorf("project %q directory is unavailable", name)
		}
	}
	for name, hint := range c.ProjectHints {
		if c.Projects[name] == "" {
			return fmt.Errorf("project_hints %q is not a configured project", name)
		}
		if strings.ContainsAny(hint, "\r\n\x00") {
			return fmt.Errorf("project_hints %q contains a control character", name)
		}
	}
	return nil
}

// MatchProjectByPath returns the registered project whose root is the longest
// path prefix of dir, or empty string when dir is outside all projects.
func MatchProjectByPath(projects map[string]string, dir string) string {
	if len(projects) == 0 || strings.TrimSpace(dir) == "" {
		return ""
	}
	cleanDir := canonicalPath(dir)
	names := make([]string, 0, len(projects))
	for name := range projects {
		names = append(names, name)
	}
	sort.Strings(names)
	bestName := ""
	bestLen := -1
	for _, name := range names {
		root := canonicalPath(projects[name])
		if root == "" {
			continue
		}
		if pathWithin(cleanDir, root) && len(root) > bestLen {
			bestName = name
			bestLen = len(root)
		}
	}
	return bestName
}

func canonicalPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return filepath.Clean(p)
}

func pathWithin(target, root string) bool {
	if target == root {
		return true
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
