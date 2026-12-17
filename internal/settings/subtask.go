package settings

import (
	"strings"

	"github.com/inbox-dev/inbox/internal/executor"
)

// SubtaskConfig controls explicit Inbox subtasks spawned by parent tasks.
type SubtaskConfig struct {
	Engine           string   `json:"engine,omitempty"`
	Model            string   `json:"model,omitempty"`
	Effort           string   `json:"reasoning_effort,omitempty"`
	MaxConcurrent    int      `json:"max_concurrent,omitempty"`
	BlockNative      *bool    `json:"block_native,omitempty"`
	AllowNativeTypes []string `json:"allow_native_types,omitempty"`
}

const (
	DefaultSubtaskMaxConcurrent = 4
	DefaultSubtaskEffort        = "medium"
)

// DefaultSubtaskAllowNativeTypes lists capability-only built-in subagent types
// (such as image generation) that cannot be replaced by `inbox subtask spawn`
// and are allowed through the PreToolUse hook by default.
var DefaultSubtaskAllowNativeTypes = []string{"image-generator"}

func (c Config) EffectiveSubtaskMaxConcurrent() int {
	if c.Subtask.MaxConcurrent > 0 {
		return c.Subtask.MaxConcurrent
	}
	return DefaultSubtaskMaxConcurrent
}

func (c Config) EffectiveSubtaskBlockNative() bool {
	if c.Subtask.BlockNative != nil {
		return *c.Subtask.BlockNative
	}
	return true
}

// EffectiveSubtaskAllowNativeTypes returns the normalized (trimmed, lowercase,
// deduplicated) list of built-in invoke_subagent TypeName values allowed when
// native subagent blocking is active. A nil config list uses the default list;
// an explicit empty slice disables all allowlisted types.
func (c Config) EffectiveSubtaskAllowNativeTypes() []string {
	src := c.Subtask.AllowNativeTypes
	if src == nil {
		src = DefaultSubtaskAllowNativeTypes
	}
	out := make([]string, 0, len(src))
	seen := make(map[string]struct{}, len(src))
	for _, raw := range src {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// AllowsNativeSubagentType reports whether a built-in invoke_subagent TypeName
// is permitted by EffectiveSubtaskAllowNativeTypes.
func (c Config) AllowsNativeSubagentType(typeName string) bool {
	target := strings.ToLower(strings.TrimSpace(typeName))
	if target == "" {
		return false
	}
	for _, allowed := range c.EffectiveSubtaskAllowNativeTypes() {
		if allowed == target {
			return true
		}
	}
	return false
}

// ResolveSubtaskDefaults returns the effective default engine, model, and effort
// for subtasks when not explicitly overridden in the subtask request.
func (c Config) ResolveSubtaskDefaults() (engine, model, effort string) {
	engine = strings.TrimSpace(c.Subtask.Engine)
	if engine == "" {
		engine = strings.TrimSpace(c.DefaultExecutor)
	}
	model = strings.TrimSpace(c.Subtask.Model)
	if model == "" {
		if eng, ok := c.Engines[engine]; ok {
			model = strings.TrimSpace(eng.Model)
		}
	}
	effort = strings.ToLower(strings.TrimSpace(c.Subtask.Effort))
	if effort == "" {
		if adapter, ok := executors.Get(engine); ok && adapter.ValidateConfig(executor.Config{Effort: DefaultSubtaskEffort}) == nil {
			effort = DefaultSubtaskEffort
		} else if eng, ok := c.Engines[engine]; ok {
			effort = strings.ToLower(strings.TrimSpace(eng.ReasoningEffort))
		}
	}
	return engine, model, effort
}
