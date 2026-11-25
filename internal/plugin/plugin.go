// Package plugin defines the capabilities a workspace plugin can contribute.
// Registration is explicit so each build chooses its available plugins.
package plugin

import (
	"fmt"
	"sort"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

// Descriptor describes a plugin to terminal and editor clients.
type Descriptor struct {
	ID            string   `json:"id"`
	Version       string   `json:"version"`
	RequiresInbox string   `json:"requires_inbox"`
	Name          string   `json:"name"`
	Description   string   `json:"description"`
	Contributes   []string `json:"contributes"`
	Reads         []string `json:"reads"`
	Writes        []string `json:"writes"`
	Enabled       bool     `json:"enabled"`
	Maintenance   bool     `json:"maintenance"`
}

// CapabilityPlugin owns its configuration, task policy, prompt contribution,
// draft transformation, and optional actions. Hooks do not persist settings.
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

// Registry contains the plugins chosen by a build. Its zero value is usable.
type Registry struct {
	plugins map[string]CapabilityPlugin
}

func (r *Registry) Register(p CapabilityPlugin) error {
	if p == nil || p.ID() == "" {
		return fmt.Errorf("plugin needs an ID")
	}
	if r.plugins == nil {
		r.plugins = make(map[string]CapabilityPlugin)
	}
	if _, exists := r.plugins[p.ID()]; exists {
		return fmt.Errorf("plugin %q is already registered", p.ID())
	}
	r.plugins[p.ID()] = p
	return nil
}

func (r *Registry) Get(id string) (CapabilityPlugin, bool) {
	p, ok := r.plugins[id]
	return p, ok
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
		entries = append(entries, r.plugins[id].Descriptor(c.Language, c.Plugins[id]))
	}
	return entries
}

func (r *Registry) PromptFragment(paths workspace.Paths, c settings.Config) string {
	var fragment string
	for _, id := range r.IDs() {
		if c.Plugins[id].Enabled {
			fragment += r.plugins[id].PromptFragment(paths, c)
		}
	}
	return fragment
}

func (r *Registry) TransformDraft(paths workspace.Paths, c settings.Config, task, draft string) string {
	for _, id := range r.IDs() {
		if c.Plugins[id].Enabled {
			draft = r.plugins[id].TransformDraft(paths, c, task, draft)
		}
	}
	return draft
}

func (r *Registry) AllowTask(c settings.Config, id, task string) bool {
	if id == "" {
		return true
	}
	p, ok := r.Get(id)
	return ok && c.Plugins[id].Enabled && p.AllowTask(c, task)
}

// Set validates and runs transition hooks before persisting the new config.
func (r *Registry) Set(paths workspace.Paths, id string, next settings.PluginConfig) error {
	p, ok := r.Get(id)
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
	previous := c.Plugins[id]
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
	c.Plugins[id] = next
	return settings.Save(paths, c)
}

func (r *Registry) RunAction(paths workspace.Paths, c settings.Config, id, action, query string) (title, body string, err error) {
	p, ok := r.Get(id)
	if !ok {
		return "", "", fmt.Errorf("unsupported plugin %q", id)
	}
	if !c.Plugins[id].Enabled {
		return "", "", fmt.Errorf("plugin %q is disabled", id)
	}
	return p.RunAction(paths, c, action, query)
}
