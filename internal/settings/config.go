package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/executor/builtin"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

// Config is the user-owned part of an Inbox installation. Credentials remain
// in each executor's own login store.
type Config struct {
	Version             int                     `json:"version"`
	Language            string                  `json:"language"`
	Mode                string                  `json:"mode"`
	DefaultExecutor     string                  `json:"default_executor"`
	DefaultProject      string                  `json:"default_project"`
	AutoClassify        bool                    `json:"auto_classify,omitempty"`
	NativeConfigMode    string                  `json:"native_config_mode,omitempty"`
	Editor              string                  `json:"editor,omitempty"`
	ViewStyle           string                  `json:"view_style,omitempty"`
	CodexSandbox        string                  `json:"codex_sandbox,omitempty"`
	Projects            map[string]string       `json:"projects"`
	Engines             map[string]Engine       `json:"engines"`
	PollSeconds         int                     `json:"poll_seconds"`
	QuietSeconds        int                     `json:"quiet_seconds"`
	ReviewSeconds       int                     `json:"review_seconds"`
	ScratchDays         int                     `json:"scratch_days"`
	Notifications       bool                    `json:"notifications"`
	NotificationSound   map[string]string       `json:"notification_sound,omitempty"`
	NotificationCommand string                  `json:"notification_command,omitempty"`
	Unattended          bool                    `json:"unattended"`
	Phone               Phone                   `json:"phone"`
	CodexImport         bool                    `json:"codex_import"`
	Plugins             map[string]PluginConfig `json:"plugins,omitempty"`
	Subtask             SubtaskConfig           `json:"subtask,omitempty"`
}

// SubtaskConfig controls explicit Inbox subtasks spawned by parent tasks.
type SubtaskConfig struct {
	Engine        string `json:"engine,omitempty"`
	Model         string `json:"model,omitempty"`
	Effort        string `json:"reasoning_effort,omitempty"`
	MaxConcurrent int    `json:"max_concurrent,omitempty"`
	BlockNative   *bool  `json:"block_native,omitempty"`
}

const (
	DefaultSubtaskMaxConcurrent = 4
	DefaultSubtaskEffort        = "medium"
)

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

// ResolveExecutorModel resolves raw engine/model values (including "engine/model"
// shorthand and executor-ID-as-model notation) against configured engines.
func (c Config) ResolveExecutorModel(rawEngine, rawModel string) (string, string, error) {
	selection := strings.TrimSpace(rawEngine)
	if selection == "" {
		selection = c.DefaultExecutor
	}
	model := strings.TrimSpace(rawModel)
	if strings.Contains(model, "/") {
		parts := strings.SplitN(model, "/", 2)
		selection, model = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	}
	if _, isExecutor := executors.Get(model); isExecutor {
		selection = model
		model = ""
	}
	engine, ok := c.Engines[selection]
	_, supported := executors.Get(selection)
	if !ok || !supported {
		return "", "", fmt.Errorf("unknown engine %q", selection)
	}
	if model == "" {
		model = engine.Model
	}
	return selection, model, nil
}

// ResolveTaskModel is the single source of truth for resolving effective engine,
// model, and reasoning effort for normal tasks and subtasks across intake and CLI.
func (c Config) ResolveTaskModel(rawEngine, rawModel, rawEffort string, isSubtask bool) (engine, model, effort string) {
	rawEngine = strings.TrimSpace(rawEngine)
	rawModel = strings.TrimSpace(rawModel)
	rawEffort = strings.ToLower(strings.TrimSpace(rawEffort))

	defaultEngine := strings.TrimSpace(c.DefaultExecutor)
	defaultModel := strings.TrimSpace(c.Engines[defaultEngine].Model)
	defaultEffort := strings.ToLower(strings.TrimSpace(c.Engines[defaultEngine].ReasoningEffort))
	if isSubtask {
		defaultEngine, defaultModel, defaultEffort = c.ResolveSubtaskDefaults()
	}

	targetEngine := rawEngine
	targetModel := rawModel
	targetEffort := rawEffort

	if isSubtask {
		if targetEngine == "" && !strings.Contains(targetModel, "/") {
			targetEngine = defaultEngine
		}
		if targetModel == "" && (rawEngine == "" || rawEngine == defaultEngine) {
			targetModel = defaultModel
		}
		if targetEffort == "" && (rawEngine == "" || rawEngine == defaultEngine) {
			targetEffort = defaultEffort
		}
	}

	if rawEngine != "" && rawEngine != defaultEngine {
		if targetModel == defaultModel {
			targetModel = ""
		}
		if targetEffort == defaultEffort {
			targetEffort = ""
		}
	}
	resolvedEngine, resolvedModel, err := c.ResolveExecutorModel(targetEngine, targetModel)
	if err != nil {
		return targetEngine, targetModel, targetEffort
	}
	if rawEngine != "" && resolvedEngine != rawEngine && targetEffort == defaultEffort {
		targetEffort = ""
	}
	if targetEffort == "" {
		if isSubtask && resolvedEngine == defaultEngine {
			targetEffort = defaultEffort
		} else {
			targetEffort = strings.ToLower(strings.TrimSpace(c.Engines[resolvedEngine].ReasoningEffort))
		}
	}
	return resolvedEngine, resolvedModel, targetEffort
}

// PluginConfig is workspace-owned; disabling a plugin never removes its data.
type PluginConfig struct {
	Enabled     bool `json:"enabled"`
	Maintenance bool `json:"maintenance"`
}

type Phone struct {
	Enabled bool   `json:"enabled"`
	Account string `json:"account"`
	Folder  string `json:"folder"`
}

type Engine struct {
	Command         string   `json:"command"`
	Model           string   `json:"model"`
	ReasoningEffort string   `json:"reasoning_effort,omitempty"`
	Skills          []string `json:"skills,omitempty"`
	MCP             []string `json:"mcp,omitempty"`
}

func Defaults() Config {
	return Config{
		Version: 1, Language: i18n.DefaultLocale, Mode: "normal", DefaultExecutor: "codex",
		Projects:         map[string]string{},
		Engines:          defaultEngines(),
		NativeConfigMode: "inherit", Editor: "auto",
		PollSeconds: 2, QuietSeconds: 5, ReviewSeconds: 3600,
		ScratchDays: 14, Notifications: true, NotificationSound: map[string]string{},
		Phone:   Phone{Account: "iCloud", Folder: "Inbox"},
		Plugins: map[string]PluginConfig{"dreaming": {}},
	}
}

var executors = builtin.NewRegistry()

func defaultEngines() map[string]Engine {
	engines := make(map[string]Engine)
	for _, id := range executors.IDs() {
		engines[id] = Engine{Command: id}
	}
	return engines
}

func (e Engine) ExecutorConfig(language string) executor.Config {
	return executor.Config{Command: e.Command, Model: e.Model, Effort: e.ReasoningEffort, Language: language}
}

// Load never silently repairs malformed or unknown configuration keys.
func Load(p workspace.Paths) (Config, error) {
	c, _, err := LoadSnapshot(p)
	return c, err
}

// LoadSnapshot binds acknowledgement to the exact bytes that were validated.
func LoadSnapshot(p workspace.Paths) (Config, string, error) {
	raw, err := os.ReadFile(p.Config())
	if errors.Is(err, os.ErrNotExist) {
		return Defaults(), "", nil
	}
	if err != nil {
		return Config{}, "", err
	}
	sourceHash := sourceHash(raw)
	var c Config
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		return Config{}, sourceHash, fmt.Errorf("%s: %w", p.Config(), err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return Config{}, sourceHash, fmt.Errorf("%s: trailing JSON data", p.Config())
	}
	if err := Validate(c); err != nil {
		return Config{}, sourceHash, fmt.Errorf("%s: %w", p.Config(), err)
	}
	return c, sourceHash, nil
}

func Save(p workspace.Paths, c Config) error {
	if err := Validate(c); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return workspace.AtomicWrite(p.Config(), raw, 0600)
}

func Validate(c Config) error {
	for name, plugin := range c.Plugins {
		if !safeName(name) {
			return fmt.Errorf("unsupported plugin %q", name)
		}
		if plugin.Maintenance && !plugin.Enabled {
			return fmt.Errorf("%s maintenance requires the plugin to be enabled", name)
		}
	}
	if c.Mode != "" && c.Mode != "normal" && c.Mode != "reset" {
		return fmt.Errorf("mode must be normal or reset")
	}
	if c.NativeConfigMode != "" && c.NativeConfigMode != "managed" && c.NativeConfigMode != "inherit" {
		return fmt.Errorf("native_config_mode must be managed or inherit")
	}
	if c.CodexSandbox != "" && c.CodexSandbox != "workspace-write" && c.CodexSandbox != "danger-full-access" {
		return fmt.Errorf("codex_sandbox must be workspace-write or danger-full-access")
	}
	if c.Version != 1 {
		return fmt.Errorf("unsupported config version %d", c.Version)
	}
	if !i18n.IsSupported(c.Language) {
		return fmt.Errorf("language must be one of: %s", strings.Join(i18n.Supported(), ", "))
	}
	if _, ok := executors.Get(c.DefaultExecutor); !ok {
		return fmt.Errorf("unsupported default_executor %q", c.DefaultExecutor)
	}
	if strings.ContainsAny(c.Editor, "\r\n\x00") {
		return fmt.Errorf("editor contains a control character")
	}
	if c.ViewStyle != "" && c.ViewStyle != "natural" && c.ViewStyle != "plain" && c.ViewStyle != "numbered" {
		return fmt.Errorf("view_style must be natural, plain, or numbered")
	}
	if c.Engines == nil || c.Projects == nil {
		return fmt.Errorf("engines and projects must be objects")
	}
	for name := range c.Engines {
		if _, ok := executors.Get(name); !ok {
			return fmt.Errorf("unsupported engine %q", name)
		}
	}
	// Validate the selected engine first so an incomplete config reports its
	// missing dependency before optional engines.
	if _, ok := c.Engines[c.DefaultExecutor]; !ok {
		return fmt.Errorf("engine %s needs a command", c.DefaultExecutor)
	}
	for _, name := range executors.IDs() {
		e, ok := c.Engines[name]
		if !ok {
			continue
		}
		if strings.TrimSpace(e.Command) == "" {
			return fmt.Errorf("engine %s needs a command", name)
		}
		if strings.ContainsAny(e.Command, "\r\n\x00") {
			return fmt.Errorf("engine %s command contains a control character", name)
		}
		adapter, _ := executors.Get(name)
		if err := adapter.ValidateConfig(e.ExecutorConfig(c.Language)); err != nil {
			return err
		}
		for _, list := range [][]string{e.Skills, e.MCP} {
			seen := map[string]bool{}
			for _, item := range list {
				if !safeName(item) || seen[item] {
					return fmt.Errorf("invalid or repeated engine capability %q", item)
				}
				seen[item] = true
			}
		}
	}
	for name, path := range c.Projects {
		if !safeName(name) || !filepath.IsAbs(path) {
			return fmt.Errorf("project %q must have a safe name and absolute path", name)
		}
		stat, err := os.Stat(path)
		if err != nil || !stat.IsDir() {
			return fmt.Errorf("project %q directory is unavailable", name)
		}
	}
	if c.DefaultProject != "" && c.Projects[c.DefaultProject] == "" {
		return fmt.Errorf("default_project is missing from projects")
	}
	if c.PollSeconds < 1 || c.QuietSeconds < 1 || c.ReviewSeconds < 1 || c.ScratchDays < 1 {
		return fmt.Errorf("timing values must be positive")
	}
	for status, sound := range c.NotificationSound {
		if status != "default" && status != "running" && status != "error" && status != "needs-you" && status != "your-todo" && status != "review" && status != "later" && status != "closed" {
			return fmt.Errorf("unsupported notification status %q", status)
		}
		if !safeSound(sound) {
			return fmt.Errorf("notification sound must be a name or settings/sounds file")
		}
	}
	if c.NotificationCommand != "" && (!filepath.IsAbs(c.NotificationCommand) || strings.ContainsAny(c.NotificationCommand, "\r\n\x00")) {
		return fmt.Errorf("notification command must be an absolute path")
	}
	for _, value := range []string{c.Phone.Account, c.Phone.Folder} {
		if strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("phone account and folder cannot contain control characters")
		}
	}
	if c.Phone.Enabled && (strings.TrimSpace(c.Phone.Account) == "" || strings.TrimSpace(c.Phone.Folder) == "") {
		return fmt.Errorf("enabled phone sync needs account and folder")
	}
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

func safeSound(sound string) bool {
	if strings.ContainsAny(sound, "\r\n\x00\\") {
		return false
	}
	if !strings.Contains(sound, "/") {
		return sound != "." && sound != ".."
	}
	if !strings.HasPrefix(sound, "settings/sounds/") || strings.Count(sound, "/") != 2 {
		return false
	}
	name := strings.TrimPrefix(sound, "settings/sounds/")
	return name != "" && name != "." && name != ".." && !strings.Contains(name, "..")
}

func safeName(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}
