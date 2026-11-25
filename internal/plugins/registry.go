// Package plugins registers Inbox's official bundled capability plugins and
// layers workspace-local plugins loaded via Plugin Contract v1.
package plugins

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/inbox-dev/inbox/internal/plugin"
	"github.com/inbox-dev/inbox/internal/plugins/dreaming"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const (
	// Dreaming is the official bundled knowledge & artifact consolidation plugin.
	Dreaming = dreaming.ID
	// Knowledge is kept as a backwards-compatible alias for Dreaming.
	Knowledge = dreaming.LegacyAlias
	// MaintenanceSchedule is the default schedule filename stem for Dreaming.
	MaintenanceSchedule = dreaming.MaintenanceSchedule
)

type Descriptor = plugin.Descriptor

// DefaultRegistry is the explicit registry for official bundled plugins.
func DefaultRegistry() *plugin.Registry {
	r := &plugin.Registry{}
	if err := r.Register(dreaming.New()); err != nil {
		panic(err)
	}
	return r
}

// WorkspaceRegistry returns the bundled registry merged with any valid
// workspace-local plugins under <workspace>/plugins/<id>/plugin.json.
func WorkspaceRegistry(p workspace.Paths) (*plugin.Registry, error) {
	return plugin.LoadWorkspace(DefaultRegistry(), p)
}

func registryFor(p workspace.Paths) *plugin.Registry {
	if p.Root == "" {
		return DefaultRegistry()
	}
	reg, err := WorkspaceRegistry(p)
	if err != nil {
		slog.Warn("workspace plugin discovery failed; falling back to bundled plugins", "error", err)
		return DefaultRegistry()
	}
	return reg
}

func Enabled(c settings.Config, id string) bool {
	r := DefaultRegistry()
	canonical := r.Resolve(id)
	_, known := r.Get(canonical)
	return known && r.ConfigFor(c, canonical).Enabled
}

func EnabledInWorkspace(p workspace.Paths, c settings.Config, id string) bool {
	r := registryFor(p)
	canonical := r.Resolve(id)
	_, known := r.Get(canonical)
	return known && r.ConfigFor(c, canonical).Enabled
}

// Entries lists bundled plugins with their effective workspace state.
func Entries(c settings.Config) []Descriptor {
	return DefaultRegistry().Entries(c)
}

// EntriesInWorkspace lists both bundled and workspace-local plugins.
func EntriesInWorkspace(p workspace.Paths, c settings.Config) ([]Descriptor, error) {
	reg, err := WorkspaceRegistry(p)
	if err != nil {
		return nil, err
	}
	return reg.Entries(c), nil
}

// Instruction is appended to each round at dispatch time. Disabled plugins
// never leave active instructions in the base contract.
func Instruction(p workspace.Paths, c settings.Config) string {
	return registryFor(p).PromptFragment(p, c)
}

func ScheduleAllowed(c settings.Config, owner string) bool {
	if owner == "" {
		return true
	}
	r := DefaultRegistry()
	canonical := r.Resolve(owner)
	if _, known := r.Get(canonical); !known {
		if cfg, ok := c.Plugins[owner]; ok {
			return cfg.Enabled && cfg.Maintenance
		}
		return true
	}
	cfg := r.ConfigFor(c, canonical)
	return cfg.Enabled && cfg.Maintenance
}

// SetDreaming persists Dreaming enablement and maintenance settings.
func SetDreaming(p workspace.Paths, enabled, maintenance bool) error {
	if err := DefaultRegistry().Set(p, Dreaming, settings.PluginConfig{Enabled: enabled, Maintenance: maintenance}); err != nil {
		return err
	}
	slog.Info("plugin setting changed", "plugin", Dreaming, "enabled", enabled, "maintenance", maintenance, "outcome", "saved")
	return nil
}

// SetKnowledge is a backwards-compatible wrapper around SetDreaming.
func SetKnowledge(p workspace.Paths, enabled, maintenance bool) error {
	return SetDreaming(p, enabled, maintenance)
}

// AllowTask checks the plugin named by a request or schedule.
func AllowTask(c settings.Config, id, task string) bool {
	if id == "" {
		return true
	}
	if task != "" {
		root := filepath.Dir(filepath.Dir(task))
		return registryFor(workspace.New(root)).AllowTask(c, id, task)
	}
	return DefaultRegistry().AllowTask(c, id, task)
}

// TaskPlugin reads the plugin declared by a task's request frontmatter.
func TaskPlugin(task string) string {
	raw, err := os.ReadFile(filepath.Join(task, "request.md"))
	if err != nil {
		return ""
	}
	fields, _ := workspace.ReadDocument(string(raw))
	return fields["plugin"]
}

func IsKnowledgeTask(task string) bool {
	p := TaskPlugin(task)
	return p == Dreaming || p == Knowledge
}

func TaskAllowed(c settings.Config, task string) bool {
	return AllowTask(c, TaskPlugin(task), task)
}

func TransformDraft(p workspace.Paths, c settings.Config, task, draft string) string {
	return registryFor(p).TransformDraft(p, c, task, draft)
}

func Set(p workspace.Paths, id string, config settings.PluginConfig) error {
	reg, err := WorkspaceRegistry(p)
	if err != nil {
		return err
	}
	return reg.Set(p, id, config)
}

func RunAction(p workspace.Paths, c settings.Config, id, action, query string) (title, body string, err error) {
	reg, err := WorkspaceRegistry(p)
	if err != nil {
		return "", "", err
	}
	return reg.RunAction(p, c, id, action, query)
}

func RunTool(p workspace.Paths, c settings.Config, id string, args []string, out io.Writer) error {
	reg, err := WorkspaceRegistry(p)
	if err != nil {
		return err
	}
	return reg.RunTool(p, c, id, args, out)
}

// Request submits a Dreaming/Knowledge action (recall or update).
func Request(p workspace.Paths, c settings.Config, action, query string) (title, body string, err error) {
	return DefaultRegistry().RunAction(p, c, Dreaming, action, query)
}

func MaintenanceTemplate(language string) string {
	return dreaming.MaintenanceTemplate(language)
}
