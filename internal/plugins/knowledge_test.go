package plugins

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestKnowledgeSwitchPreservesPagesAndStopsInstructions(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	c := settings.Defaults()
	if Instruction(p, c) != "" || ScheduleAllowed(c, Knowledge) {
		t.Fatal("new workspace unexpectedly uses Knowledge")
	}
	if err := settings.Save(p, c); err != nil {
		t.Fatal(err)
	}
	if err := SetKnowledge(p, true, true); err != nil {
		t.Fatal(err)
	}
	page := filepath.Join(p.Root, "library", "knowledge", "topic.md")
	if err := os.WriteFile(page, []byte("original evidence"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if Instruction(p, c) == "" || !ScheduleAllowed(c, Knowledge) {
		t.Fatal("enabled Knowledge has no instruction or schedule")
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
	if Instruction(p, c) != "" || ScheduleAllowed(c, Knowledge) {
		t.Fatal("disabled Knowledge still contributes")
	}
	if raw, err := os.ReadFile(page); err != nil || string(raw) != "original evidence" {
		t.Fatalf("page changed on disable: %v %q", err, raw)
	}
}

func TestKnowledgeCannotDisableWhileItsRoundIsRunning(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := settings.Save(p, settings.Defaults()); err != nil {
		t.Fatal(err)
	}
	if err := SetKnowledge(p, true, false); err != nil {
		t.Fatal(err)
	}
	task := p.Task("knowledge-test")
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
	if err := SetKnowledge(p, false, false); err == nil {
		t.Fatal("disabled Knowledge while its task was running")
	}
	c, err := settings.Load(p)
	if err != nil || !Enabled(c, Knowledge) {
		t.Fatalf("failed disable changed settings: %v", err)
	}
}

func TestKnowledgeRegisteredCapability(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	c := settings.Defaults()
	if err := settings.Save(p, c); err != nil {
		t.Fatal(err)
	}
	r := DefaultRegistry()
	if got := r.IDs(); len(got) != 1 || got[0] != Knowledge {
		t.Fatalf("registered plugins: %v", got)
	}
	if err := Set(p, Knowledge, settings.PluginConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	c, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !AllowTask(c, Knowledge, "") || !Enabled(c, Knowledge) {
		t.Fatal("enabled Knowledge cannot accept tasks")
	}
	title, body, err := RunAction(p, c, Knowledge, "recall", "What changed?")
	if err != nil || title == "" || !strings.Contains(body, "What changed?") {
		t.Fatalf("registered action: %q %q %v", title, body, err)
	}
	if got := TransformDraft(p, c, "task", "draft"); got != "draft" {
		t.Fatalf("knowledge changed a draft: %q", got)
	}
}
