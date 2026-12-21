package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func writeFakeAgyModelsScript(t *testing.T, dir string, lines string) string {
	t.Helper()
	path := filepath.Join(dir, "fake-agy.sh")
	body := "#!/bin/sh\nif [ \"$1\" = \"models\" ]; then\ncat <<'EOF'\n" + lines + "\nEOF\nexit 0\nfi\nexit 1\n"
	if err := os.WriteFile(path, []byte(body), 0755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestModelWatchBaselineThenDiffAndAlertDedup(t *testing.T) {
	root := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	scriptDir := t.TempDir()
	fakeBin := writeFakeAgyModelsScript(t, scriptDir, "model-old-low Old (Low)\nmodel-old-medium Old (Medium)\nmodel-main-medium Main (Medium)")

	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.DefaultExecutor = "agy"
	cfg.Notifications = false
	cfg.Engines["agy"] = settings.Engine{Command: fakeBin, Model: "model-main", ReasoningEffort: "medium"}
	cfg.Classifier.Model = "model-old"
	cfg.Subtask.Engine = "agy"
	cfg.Subtask.Model = "model-old"
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	schedPath := filepath.Join(p.Settings(), "schedules", "daily.md")
	if err := os.MkdirAll(filepath.Dir(schedPath), 0700); err != nil {
		t.Fatal(err)
	}
	sched := "---\nschedule: 0 10 * * *\nmodel: agy/model-old\n---\nRun daily check with agy/model-old.\n"
	if err := os.WriteFile(schedPath, []byte(sched), 0644); err != nil {
		t.Fatal(err)
	}

	svc := &Service{paths: p, active: map[string]*process{}, lastSchedule: map[string]string{}}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// First run establishes baseline; all configured models are valid -> no alert task.
	if err := svc.runModelWatchOnce(ctx, cfg, true); err != nil {
		t.Fatalf("baseline run failed: %v", err)
	}
	tasks, _ := os.ReadDir(p.TasksDir())
	if len(tasks) != 0 {
		t.Fatalf("expected 0 alert tasks on clean baseline, got %d", len(tasks))
	}

	// Simulate model churn: model-old removed, model-new added.
	writeFakeAgyModelsScript(t, scriptDir, "model-new-low New (Low)\nmodel-new-medium New (Medium)\nmodel-main-medium Main (Medium)")

	if err := svc.runModelWatchOnce(ctx, cfg, true); err != nil {
		t.Fatalf("diff run failed: %v", err)
	}
	tasks, _ = os.ReadDir(p.TasksDir())
	if len(tasks) != 1 {
		t.Fatalf("expected 1 alert task after model change, got %d", len(tasks))
	}
	taskDir := filepath.Join(p.TasksDir(), tasks[0].Name())
	receiptRaw, err := os.ReadFile(filepath.Join(taskDir, "receipt.md"))
	if err != nil {
		t.Fatal(err)
	}
	receipt := string(receiptRaw)
	if workspace.Status(receipt) != "needs-you" {
		t.Fatalf("expected needs-you status, got %q:\n%s", workspace.Status(receipt), receipt)
	}
	for _, want := range []string{"model-new", "model-old", "inbox models replace"} {
		if !strings.Contains(receipt, want) {
			t.Fatalf("alert receipt missing %q:\n%s", want, receipt)
		}
	}

	// Re-running with same diff must not create a duplicate alert task.
	if err := svc.runModelWatchOnce(ctx, cfg, true); err != nil {
		t.Fatalf("dedup run failed: %v", err)
	}
	tasks, _ = os.ReadDir(p.TasksDir())
	if len(tasks) != 1 {
		t.Fatalf("expected alert dedup to keep 1 task, got %d", len(tasks))
	}
}

func TestReplaceModelUpdatesConfigAndSchedules(t *testing.T) {
	root := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.DefaultExecutor = "agy"
	cfg.Engines["agy"] = settings.Engine{Command: "agy", Model: "model-main", ReasoningEffort: "medium"}
	cfg.Engines["codex"] = settings.Engine{Command: "codex", Model: "model-old", ReasoningEffort: "high"}
	cfg.Classifier.Model = "model-old"
	cfg.Subtask.Engine = "agy"
	cfg.Subtask.Model = "model-old"
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	schedDir := filepath.Join(p.Settings(), "schedules")
	if err := os.MkdirAll(schedDir, 0700); err != nil {
		t.Fatal(err)
	}
	schedPath := filepath.Join(schedDir, "audit.md")
	sched := "---\nschedule: 0 22 * * *\nmodel: agy/model-old\n---\nUse agy/model-old and keep model-old-extra untouched, and keep codex/model-old untouched.\n"
	if err := os.WriteFile(schedPath, []byte(sched), 0644); err != nil {
		t.Fatal(err)
	}

	report, err := ReplaceModel(p, "model-old", "model-new", "agy")
	if err != nil {
		t.Fatalf("ReplaceModel failed: %v", err)
	}
	if report.Total != 4 {
		t.Fatalf("expected 4 replacements (2 in config + 2 in schedule), got %d: %+v", report.Total, report.Changes)
	}
	updatedCfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if updatedCfg.Classifier.Model != "model-new" || updatedCfg.Subtask.Model != "model-new" {
		t.Fatalf("config models not updated: classifier=%q subtask=%q", updatedCfg.Classifier.Model, updatedCfg.Subtask.Model)
	}
	if updatedCfg.Engines["codex"].Model != "model-old" {
		t.Fatalf("codex engine model should remain untouched, got %q", updatedCfg.Engines["codex"].Model)
	}
	rawSched, err := os.ReadFile(schedPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(rawSched)
	if !strings.Contains(text, "model: agy/model-new") || !strings.Contains(text, "Use agy/model-new") {
		t.Fatalf("schedule agy/model-old not replaced:\n%s", text)
	}
	if !strings.Contains(text, "model-old-extra") || !strings.Contains(text, "codex/model-old") {
		t.Fatalf("unrelated model tokens should stay untouched:\n%s", text)
	}
}
