package settings

import (
	"fmt"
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

func validateClassifier(c Config) error {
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
