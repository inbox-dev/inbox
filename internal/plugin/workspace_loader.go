package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

// Manifest is the declarative schema for a workspace-local plugin stored at
// <workspace>/plugins/<id>/plugin.json.
type Manifest struct {
	ID            string                    `json:"id"`
	Version       string                    `json:"version"`
	RequiresInbox string                    `json:"requires_inbox,omitempty"`
	Name          string                    `json:"name"`
	Description   string                    `json:"description,omitempty"`
	Reads         []string                  `json:"reads,omitempty"`
	Writes        []string                  `json:"writes,omitempty"`
	PromptFile    string                    `json:"prompt_file,omitempty"`
	Schedules     []string                  `json:"schedules,omitempty"`
	Tools         map[string]string         `json:"tools,omitempty"`
	Actions       map[string]ActionTemplate `json:"actions,omitempty"`
}

// ActionTemplate declares a task-submitting action contributed by a local plugin.
type ActionTemplate struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type externalPlugin struct {
	dir      string
	manifest Manifest
}

// LoadWorkspace discovers declarative workspace-local plugins under
// <workspace>/plugins/<id>/plugin.json and registers them into a clone of base.
func LoadWorkspace(base *Registry, p workspace.Paths) (*Registry, error) {
	reg := base.Clone()
	pluginsDir := filepath.Join(p.Root, "plugins")
	entries, err := os.ReadDir(pluginsDir)
	if errors.Is(err, os.ErrNotExist) {
		return reg, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dir := filepath.Join(pluginsDir, entry.Name())
		manifestPath := filepath.Join(dir, "plugin.json")
		raw, err := os.ReadFile(manifestPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", manifestPath, err)
		}
		var m Manifest
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&m); err != nil {
			return nil, fmt.Errorf("parse %s: %w", manifestPath, err)
		}
		if m.ID == "" {
			m.ID = entry.Name()
		}
		if m.ID != entry.Name() {
			return nil, fmt.Errorf("plugin manifest %s id %q must match directory %q", manifestPath, m.ID, entry.Name())
		}
		if !safePluginID(m.ID) {
			return nil, fmt.Errorf("invalid workspace plugin id %q", m.ID)
		}
		if m.Version == "" {
			m.Version = "0.1.0"
		}
		if m.Name == "" {
			m.Name = m.ID
		}
		if err := validateExternalPaths(dir, m); err != nil {
			return nil, fmt.Errorf("plugin %q: %w", m.ID, err)
		}
		if err := reg.Register(&externalPlugin{dir: dir, manifest: m}); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

func safePluginID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func validateExternalPaths(dir string, m Manifest) error {
	checkRel := func(rel string) error {
		if rel == "" {
			return nil
		}
		if filepath.IsAbs(rel) {
			return fmt.Errorf("path %q must be relative to plugin directory", rel)
		}
		cleaned := filepath.Clean(filepath.Join(dir, rel))
		r, err := filepath.Rel(dir, cleaned)
		if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return fmt.Errorf("path %q escapes plugin directory", rel)
		}
		return nil
	}
	if err := checkRel(m.PromptFile); err != nil {
		return err
	}
	for _, s := range m.Schedules {
		if err := checkRel(s); err != nil {
			return err
		}
	}
	for name, cmdPath := range m.Tools {
		if !safePluginID(name) {
			return fmt.Errorf("invalid tool name %q", name)
		}
		if err := checkRel(cmdPath); err != nil {
			return err
		}
	}
	return nil
}

func (e *externalPlugin) ID() string { return e.manifest.ID }

func (e *externalPlugin) Descriptor(_ string, config settings.PluginConfig) Descriptor {
	contributes := []string{}
	if e.manifest.PromptFile != "" {
		contributes = append(contributes, "task-guidance")
	}
	if len(e.manifest.Actions) > 0 {
		contributes = append(contributes, "actions")
	}
	if len(e.manifest.Tools) > 0 {
		contributes = append(contributes, "tools")
	}
	if len(e.manifest.Schedules) > 0 {
		contributes = append(contributes, "maintenance-schedule")
	}
	return Descriptor{
		ID:            e.manifest.ID,
		Version:       e.manifest.Version,
		RequiresInbox: e.manifest.RequiresInbox,
		Source:        "workspace",
		Name:          e.manifest.Name,
		Description:   e.manifest.Description,
		Contributes:   contributes,
		Tools:         e.Tools(),
		Reads:         e.manifest.Reads,
		Writes:        e.manifest.Writes,
		Enabled:       config.Enabled,
		Maintenance:   config.Maintenance,
	}
}

func (e *externalPlugin) ValidateConfig(config settings.PluginConfig) error {
	if config.Maintenance && !config.Enabled {
		return fmt.Errorf("plugin %q maintenance requires the plugin to be enabled", e.manifest.ID)
	}
	return nil
}

func (e *externalPlugin) OnEnable(p workspace.Paths, _ settings.Config, next settings.PluginConfig) error {
	if !next.Maintenance || len(e.manifest.Schedules) == 0 {
		return nil
	}
	schedDir := filepath.Join(p.Root, "settings", "schedules")
	if err := os.MkdirAll(schedDir, 0700); err != nil {
		return err
	}
	for _, rel := range e.manifest.Schedules {
		src := filepath.Join(e.dir, rel)
		body, err := os.ReadFile(src)
		if err != nil {
			return fmt.Errorf("read schedule template %s: %w", rel, err)
		}
		dst := filepath.Join(schedDir, filepath.Base(rel))
		if _, err := os.Lstat(dst); errors.Is(err, os.ErrNotExist) {
			if err := workspace.AtomicWrite(dst, body, 0600); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}

func (e *externalPlugin) OnDisable(_ workspace.Paths, _ settings.Config) error { return nil }
func (e *externalPlugin) AllowTask(_ settings.Config, _ string) bool           { return true }

func (e *externalPlugin) PromptFragment(_ workspace.Paths, _ settings.Config) string {
	if e.manifest.PromptFile == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(e.dir, e.manifest.PromptFile))
	if err != nil {
		return ""
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return ""
	}
	return text + "\n"
}

func (e *externalPlugin) TransformDraft(_ workspace.Paths, _ settings.Config, _, draft string) string {
	return draft
}

func (e *externalPlugin) RunAction(_ workspace.Paths, _ settings.Config, action, query string) (string, string, error) {
	tmpl, ok := e.manifest.Actions[action]
	if !ok {
		return "", "", fmt.Errorf("plugin %q does not support action %q", e.manifest.ID, action)
	}
	title := tmpl.Title
	if title == "" {
		title = e.manifest.Name + " " + action
	}
	body := strings.ReplaceAll(tmpl.Body, "{{query}}", strings.TrimSpace(query))
	if strings.TrimSpace(body) == "" {
		body = strings.TrimSpace(query)
	}
	return title, body + "\n", nil
}

func (e *externalPlugin) Tools() []string {
	if len(e.manifest.Tools) == 0 {
		return nil
	}
	names := make([]string, 0, len(e.manifest.Tools))
	for name := range e.manifest.Tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (e *externalPlugin) RunTool(p workspace.Paths, _ settings.Config, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("plugin %q requires a tool name (available: %s)", e.manifest.ID, strings.Join(e.Tools(), ", "))
	}
	toolName := args[0]
	rel, ok := e.manifest.Tools[toolName]
	if !ok {
		return fmt.Errorf("plugin %q has no tool %q", e.manifest.ID, toolName)
	}
	target := filepath.Join(e.dir, rel)
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		return fmt.Errorf("plugin %q tool %q is unavailable: %s", e.manifest.ID, toolName, target)
	}
	cmd := exec.Command(target, args[1:]...)
	cmd.Dir = e.dir
	cmd.Env = append(os.Environ(), "INBOX_WORKSPACE="+p.Root, "INBOX_PLUGIN_DIR="+e.dir)
	var stderr bytes.Buffer
	cmd.Stdout = out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("%s %s: %w: %s", e.manifest.ID, toolName, err, msg)
		}
		return fmt.Errorf("%s %s: %w", e.manifest.ID, toolName, err)
	}
	return nil
}
