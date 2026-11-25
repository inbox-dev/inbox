// Package plugin defines Plugin Contract v1: the bounded extension surface for
// Inbox workspace capability plugins.
//
// Core invariants:
//   - Plugins extend workspace semantics (prompts, schedules, actions, and
//     deterministic tools) without mutating watcher-private .run/ state.
//   - Built-in registration is explicit; workspace-local external plugins are
//     loaded declaratively from <workspace>/plugins/<id>/plugin.json.
package plugin

import (
	"fmt"
	"io"
	"sort"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

// Descriptor describes a plugin to terminal and editor clients.
type Descriptor struct {
	ID            string   `json:"id"`
	Version       string   `json:"version"`
	RequiresInbox string   `json:"requires_inbox"`
	Source        string   `json:"source,omitempty"` // "builtin" or "workspace"
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Aliases       []string `json:"aliases,omitempty"`
	Contributes   []string `json:"contributes"`
	Tools         []string `json:"tools,omitempty"`
	Reads         []string `json:"reads"`
	Writes        []string `json:"writes"`
	Enabled       bool     `json:"enabled"`
	Maintenance   bool     `json:"maintenance"`
}

// CapabilityPlugin owns its configuration, task policy, prompt contribution,
// draft transformation, and optional task-submitting actions.
// Hooks do not persist settings directly.
type CapabilityPlugin interface {
	ID() string
	Descriptor(language string, config settings.PluginConfig) Descriptor
	ValidateConfig(config settings.PluginConfig) error
	OnEnable(paths workspace.Paths, config settings.Config, next settings.PluginConfig) error
	OnDisable(paths workspace.Paths, config settings.Config) error
	AllowTask(config settings.Config, task string) bool
	PromptFragment(paths workspace.Paths, config settings.Config) string
	TransformDraft(paths workspace.Paths, config settings.Config, task, draft string) string
	RunAction(paths workspace.Paths, config settings.Config, action, query string) (title, body string, err error)
}

// ToolPlugin is an optional extension of CapabilityPlugin for plugins that
// expose deterministic local CLI tools (e.g. collect, validate, audit, commit)
// invoked via `inbox plugin <id> <tool> [args...]`.
type ToolPlugin interface {
	CapabilityPlugin
	Tools() []string
	RunTool(paths workspace.Paths, config settings.Config, args []string, out io.Writer) error
}

// AliasProvider is an optional extension for built-in plugins that accept
// legacy IDs (such as "knowledge" -> "dreaming") for smooth migration.
type AliasProvider interface {
	Aliases() []string
}

// Registry contains the plugins available for a build or workspace.
// Its zero value is usable.
type Registry struct {
	plugins map[string]CapabilityPlugin
	aliases map[string]string
}

func (r *Registry) Register(p CapabilityPlugin) error {
	if p == nil || p.ID() == "" {
		return fmt.Errorf("plugin needs an ID")
	}
	if r.plugins == nil {
		r.plugins = make(map[string]CapabilityPlugin)
	}
	if r.aliases == nil {
		r.aliases = make(map[string]string)
	}
	id := p.ID()
	if _, exists := r.plugins[id]; exists {
		return fmt.Errorf("plugin %q is already registered", id)
	}
	if _, exists := r.aliases[id]; exists {
		return fmt.Errorf("plugin %q conflicts with an existing alias", id)
	}
	r.plugins[id] = p
	if ap, ok := p.(AliasProvider); ok {
		for _, alias := range ap.Aliases() {
			if alias == "" || alias == id {
				continue
			}
			if _, exists := r.plugins[alias]; exists {
				return fmt.Errorf("plugin alias %q conflicts with plugin ID", alias)
			}
			if _, exists := r.aliases[alias]; exists {
				return fmt.Errorf("plugin alias %q is already registered", alias)
			}
			r.aliases[alias] = id
		}
	}
	return nil
}

// Resolve canonicalizes a plugin ID or alias to its registered plugin ID.
func (r *Registry) Resolve(id string) string {
	if _, ok := r.plugins[id]; ok {
		return id
	}
	if target, ok := r.aliases[id]; ok {
		return target
	}
	return id
}

func (r *Registry) Get(id string) (CapabilityPlugin, bool) {
	p, ok := r.plugins[r.Resolve(id)]
	return p, ok
}

// ConfigFor returns the effective PluginConfig for a plugin ID, combining
// canonical and legacy alias keys present in settings/config.json.
func (r *Registry) ConfigFor(c settings.Config, id string) settings.PluginConfig {
	canonical := r.Resolve(id)
	effective := c.Plugins[canonical]
	if p, ok := r.plugins[canonical]; ok {
		if ap, hasAliases := p.(AliasProvider); hasAliases {
			for _, alias := range ap.Aliases() {
				if aliasCfg, exists := c.Plugins[alias]; exists {
					if aliasCfg.Enabled {
						effective.Enabled = true
					}
					if aliasCfg.Maintenance {
						effective.Maintenance = true
					}
				}
			}
		}
	}
	return effective
}

func (r *Registry) IDs() []string {
	ids := make([]string, 0, len(r.plugins))
	for id := range r.plugins {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (r *Registry) Entries(c settings.Config) []Descriptor {
	entries := make([]Descriptor, 0, len(r.plugins))
	for _, id := range r.IDs() {
		entries = append(entries, r.plugins[id].Descriptor(c.Language, r.ConfigFor(c, id)))
	}
	return entries
}

func (r *Registry) PromptFragment(paths workspace.Paths, c settings.Config) string {
	var fragment string
	for _, id := range r.IDs() {
		if r.ConfigFor(c, id).Enabled {
			fragment += r.plugins[id].PromptFragment(paths, c)
		}
	}
	return fragment
}

func (r *Registry) TransformDraft(paths workspace.Paths, c settings.Config, task, draft string) string {
	for _, id := range r.IDs() {
		if r.ConfigFor(c, id).Enabled {
			draft = r.plugins[id].TransformDraft(paths, c, task, draft)
		}
	}
	return draft
}

func (r *Registry) AllowTask(c settings.Config, id, task string) bool {
	if id == "" {
		return true
	}
	canonical := r.Resolve(id)
	p, ok := r.plugins[canonical]
	return ok && r.ConfigFor(c, canonical).Enabled && p.AllowTask(c, task)
}

// Set validates and runs transition hooks before persisting the new config.
func (r *Registry) Set(paths workspace.Paths, id string, next settings.PluginConfig) error {
	canonical := r.Resolve(id)
	p, ok := r.plugins[canonical]
	if !ok {
		return fmt.Errorf("unsupported plugin %q", id)
	}
	if err := p.ValidateConfig(next); err != nil {
		return err
	}
	c, err := settings.Load(paths)
	if err != nil {
		return err
	}
	previous := r.ConfigFor(c, canonical)
	if next.Enabled {
		if err := p.OnEnable(paths, c, next); err != nil {
			return err
		}
	} else if previous.Enabled {
		if err := p.OnDisable(paths, c); err != nil {
			return err
		}
	}
	if c.Plugins == nil {
		c.Plugins = make(map[string]settings.PluginConfig)
	}
	c.Plugins[canonical] = next
	// Keep legacy alias keys aligned if the workspace config already uses one,
	// so older tools or schedules inspecting the alias key stay consistent.
	if ap, hasAliases := p.(AliasProvider); hasAliases {
		for _, alias := range ap.Aliases() {
			if _, exists := c.Plugins[alias]; exists {
				c.Plugins[alias] = next
			}
		}
	}
	return settings.Save(paths, c)
}

func (r *Registry) RunAction(paths workspace.Paths, c settings.Config, id, action, query string) (title, body string, err error) {
	canonical := r.Resolve(id)
	p, ok := r.plugins[canonical]
	if !ok {
		return "", "", fmt.Errorf("unsupported plugin %q", id)
	}
	if !r.ConfigFor(c, canonical).Enabled {
		return "", "", fmt.Errorf("plugin %q is disabled", canonical)
	}
	return p.RunAction(paths, c, action, query)
}

func (r *Registry) RunTool(paths workspace.Paths, c settings.Config, id string, args []string, out io.Writer) error {
	canonical := r.Resolve(id)
	p, ok := r.plugins[canonical]
	if !ok {
		return fmt.Errorf("unsupported plugin %q", id)
	}
	tp, ok := p.(ToolPlugin)
	if !ok {
		return fmt.Errorf("plugin %q does not provide deterministic tools", canonical)
	}
	return tp.RunTool(paths, c, args, out)
}

// Clone returns a shallow copy of the registry so workspace-local plugins can
// be layered onto a built-in registry without mutating global state.
func (r *Registry) Clone() *Registry {
	copyReg := &Registry{
		plugins: make(map[string]CapabilityPlugin, len(r.plugins)),
		aliases: make(map[string]string, len(r.aliases)),
	}
	for k, v := range r.plugins {
		copyReg.plugins[k] = v
	}
	for k, v := range r.aliases {
		copyReg.aliases[k] = v
	}
	return copyReg
}
