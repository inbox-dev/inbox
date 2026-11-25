package plugin

import (
	"reflect"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type testPlugin struct {
	id string
}

func (p testPlugin) ID() string { return p.id }
func (p testPlugin) Descriptor(_ string, c settings.PluginConfig) Descriptor {
	return Descriptor{ID: p.id, Enabled: c.Enabled}
}
func (testPlugin) ValidateConfig(settings.PluginConfig) error { return nil }
func (testPlugin) OnEnable(workspace.Paths, settings.Config, settings.PluginConfig) error {
	return nil
}
func (testPlugin) OnDisable(workspace.Paths, settings.Config) error { return nil }
func (testPlugin) AllowTask(settings.Config, string) bool           { return true }
func (p testPlugin) PromptFragment(workspace.Paths, settings.Config) string {
	return p.id
}
func (p testPlugin) TransformDraft(_ workspace.Paths, _ settings.Config, _, draft string) string {
	return draft + p.id
}
func (testPlugin) RunAction(workspace.Paths, settings.Config, string, string) (string, string, error) {
	return "title", "body", nil
}

func TestRegistryExplicitOrderAndEnabledDispatch(t *testing.T) {
	r := &Registry{}
	for _, id := range []string{"z", "a"} {
		if err := r.Register(testPlugin{id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Register(testPlugin{"a"}); err == nil {
		t.Fatal("duplicate plugin was accepted")
	}
	if !reflect.DeepEqual(r.IDs(), []string{"a", "z"}) {
		t.Fatalf("unexpected registration order: %v", r.IDs())
	}
	c := settings.Defaults()
	c.Plugins["a"] = settings.PluginConfig{Enabled: true}
	c.Plugins["z"] = settings.PluginConfig{}
	if got := r.PromptFragment(workspace.Paths{}, c); got != "a" {
		t.Fatalf("enabled prompt fragment: %q", got)
	}
	if got := r.TransformDraft(workspace.Paths{}, c, "task", "draft"); got != "drafta" {
		t.Fatalf("enabled draft transform: %q", got)
	}
	if !r.AllowTask(c, "a", "task") || r.AllowTask(c, "z", "task") || r.AllowTask(c, "missing", "task") {
		t.Fatal("task policy ignored registration or enablement")
	}
	if _, _, err := r.RunAction(workspace.Paths{}, c, "z", "run", ""); err == nil {
		t.Fatal("disabled action was accepted")
	}
}
