package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestDreamingSwitchPreservesPagesAndSupportsLegacyAlias(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	c := settings.Defaults()
	if Instruction(p, c) != "" || ScheduleAllowed(c, Knowledge) || ScheduleAllowed(c, Dreaming) {
		t.Fatal("new workspace unexpectedly uses Dreaming/Knowledge")
	}
	if err := settings.Save(p, c); err != nil {
		t.Fatal(err)
	}
	if err := SetKnowledge(p, true, true); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.ProjectKnowledge("default"), 0700); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(p.ProjectKnowledge("default"), "topic.md")
	if err := os.WriteFile(page, []byte("original evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if Instruction(p, c) == "" || !ScheduleAllowed(c, Knowledge) || !ScheduleAllowed(c, Dreaming) {
		t.Fatal("enabled Dreaming has no instruction or schedule")
	}
	if _, body, err := Request(p, c, "recall", "What did we decide?"); err != nil || !strings.Contains(body, "What did we decide?") {
		t.Fatalf("recall request missing: %v %q", err, body)
	}
	if err := SetKnowledge(p, false, false); err != nil {
		t.Fatal(err)
	}
	c, err = settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if Instruction(p, c) != "" || ScheduleAllowed(c, Knowledge) || ScheduleAllowed(c, Dreaming) {
		t.Fatal("disabled Dreaming still contributes")
	}
	if raw, err := os.ReadFile(page); err != nil || string(raw) != "original evidence" {
		t.Fatalf("page changed on disable: %v %q", err, raw)
	}
}

func TestDreamingCannotDisableWhileItsRoundIsRunning(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := settings.Save(p, settings.Defaults()); err != nil {
		t.Fatal(err)
	}
	if err := SetDreaming(p, true, false); err != nil {
		t.Fatal(err)
	}
	task := p.Task("dreaming-test")
	if err := os.MkdirAll(task, 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"request.md": workspace.Document(map[string]string{"plugin": Knowledge}, "Update knowledge\n"),
		"receipt.md": workspace.Receipt("running", "en", "Working"),
	} {
		if err := os.WriteFile(filepath.Join(task, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetDreaming(p, false, false); err == nil {
		t.Fatal("disabled Dreaming while its task was running")
	}
	c, err := settings.Load(p)
	if err != nil || !Enabled(c, Dreaming) || !Enabled(c, Knowledge) {
		t.Fatalf("failed disable changed settings: %v", err)
	}
}

func TestDreamingRegisteredCapability(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	c := settings.Defaults()
	if err := settings.Save(p, c); err != nil {
		t.Fatal(err)
	}
	r := DefaultRegistry()
	if got := r.IDs(); len(got) != 1 || got[0] != Dreaming {
		t.Fatalf("registered plugins: %v", got)
	}
	if err := Set(p, Knowledge, settings.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	c, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !AllowTask(c, Dreaming, "") || !AllowTask(c, Knowledge, "") || !Enabled(c, Dreaming) {
		t.Fatal("enabled Dreaming cannot accept tasks")
	}
	title, body, err := RunAction(p, c, Dreaming, "recall", "What changed?")
	if err != nil || title == "" || !strings.Contains(body, "What changed?") {
		t.Fatalf("registered action: %q %q %v", title, body, err)
	}
	if got := TransformDraft(p, c, "task", "draft"); got != "draft" {
		t.Fatalf("dreaming changed a draft: %q", got)
	}
}
