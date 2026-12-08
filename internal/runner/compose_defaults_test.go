package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/templates"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestResolveIntakeModelFromComposeDefaults(t *testing.T) {
	cfg := settings.Defaults()
	cfg.DefaultExecutor = "agy"
	cfg.Engines["agy"] = settings.Engine{Command: "agy", Model: "model-alpha", ReasoningEffort: "high"}
	cfg.Engines["codex"] = settings.Engine{Command: "codex", Model: "model-beta", ReasoningEffort: "medium"}
	cfg.Engines["pi"] = settings.Engine{Command: "pi", Model: "model-flash"}

	cases := []struct {
		name       string
		fm         map[string]string
		wantEngine string
		wantModel  string
		wantEffort string
	}{
		{
			name:       "untouched defaults",
			fm:         map[string]string{"engine": "agy", "model": "model-alpha", "effort": "high"},
			wantEngine: "agy", wantModel: "model-alpha", wantEffort: "high",
		},
		{
			name:       "switch engine only inherits target model and effort",
			fm:         map[string]string{"engine": "codex", "model": "model-alpha", "effort": "high"},
			wantEngine: "codex", wantModel: "model-beta", wantEffort: "medium",
		},
		{
			name:       "switch to pi inherits pi default model and empty effort",
			fm:         map[string]string{"engine": "pi", "model": "model-alpha", "effort": "high"},
			wantEngine: "pi", wantModel: "model-flash", wantEffort: "",
		},
		{
			name:       "switch engine with explicit model and effort",
			fm:         map[string]string{"engine": "codex", "model": "model-custom", "effort": "xhigh"},
			wantEngine: "codex", wantModel: "model-custom", wantEffort: "xhigh",
		},
		{
			name:       "keep default engine and override model and effort",
			fm:         map[string]string{"engine": "agy", "model": "model-other", "effort": "low"},
			wantEngine: "agy", wantModel: "model-other", wantEffort: "low",
		},
		{
			name:       "keep default engine and switch via engine/model syntax",
			fm:         map[string]string{"engine": "agy", "model": "codex/model-custom", "effort": "high"},
			wantEngine: "codex", wantModel: "model-custom", wantEffort: "medium",
		},
		{
			name:       "keep default engine and switch via bare executor name in model",
			fm:         map[string]string{"engine": "agy", "model": "pi", "effort": "high"},
			wantEngine: "pi", wantModel: "model-flash", wantEffort: "",
		},
		{
			name:       "schedule without engine key preserves explicit effort",
			fm:         map[string]string{"model": "codex/model-custom", "effort": "high"},
			wantEngine: "codex", wantModel: "model-custom", wantEffort: "high",
		},
		{
			name:       "legacy reasoning_effort key still supported",
			fm:         map[string]string{"reasoning_effort": "low"},
			wantEngine: "agy", wantModel: "model-alpha", wantEffort: "low",
		},
		{
			name:       "unknown engine preserved so start reports validation error",
			fm:         map[string]string{"engine": "bogus", "model": "model-alpha", "effort": "high"},
			wantEngine: "bogus", wantModel: "", wantEffort: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine, model, effort := resolveIntakeModel(cfg, tc.fm)
			if engine != tc.wantEngine || model != tc.wantModel || effort != tc.wantEffort {
				t.Fatalf("resolveIntakeModel(%v) = (%q, %q, %q), want (%q, %q, %q)",
					tc.fm, engine, model, effort, tc.wantEngine, tc.wantModel, tc.wantEffort)
			}
		})
	}
}

func TestIntakeAutoProjectAndEngineSwitch(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	otherDir := t.TempDir()
	cfg.Projects["other"] = otherDir
	cfg.AutoClassify = true
	cfg.DefaultExecutor = "agy"
	cfg.Engines["agy"] = settings.Engine{Command: cfg.Engines["codex"].Command, Model: "model-alpha", ReasoningEffort: "high"}
	cfg.Engines["codex"] = settings.Engine{Command: cfg.Engines["codex"].Command, Model: "model-beta", ReasoningEffort: "medium"}
	cfg.QuietSeconds = 1
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	s := instance(p)
	source := filepath.Join(p.Root, "new.md")
	// Switch engine from agy to codex while leaving agy's pre-filled model/effort,
	// and keep project: auto to trigger background project classification.
	content := "---\nproject: auto\nengine: codex\nmodel: model-alpha\neffort: high\n---\nSwitch engine task\n"
	if err := os.WriteFile(source, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-3 * time.Second)
	if err := os.Chtimes(source, past, past); err != nil {
		t.Fatal(err)
	}
	if err := s.intakeSource(context.Background(), cfg, source, true); err != nil {
		t.Fatal(err)
	}
	tasks, err := workspace.List(p)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %+v err=%v", tasks, err)
	}
	meta := tasks[0].Meta
	if meta.Project != "demo" {
		t.Fatalf("auto project should start in DefaultProject demo, got %q", meta.Project)
	}
	if meta.Naming == nil || !meta.Naming.Project {
		t.Fatalf("project: auto should request background project classification, got %+v", meta.Naming)
	}
	if meta.Engine != "codex" || meta.Model != "model-beta" || meta.Effort != "medium" {
		t.Fatalf("expected switched codex defaults, got engine=%q model=%q effort=%q", meta.Engine, meta.Model, meta.Effort)
	}
	// Reset compose file must reflect config defaults without goal.
	reset, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	fm, _ := workspace.ReadDocument(string(reset))
	if _, hasGoal := fm["goal"]; hasGoal {
		t.Fatalf("reset new.md still contains goal: %s", reset)
	}
	if fm["project"] != "auto" || fm["engine"] != "agy" || fm["model"] != "model-alpha" || fm["effort"] != "high" {
		t.Fatalf("reset new.md frontmatter mismatch: %+v", fm)
	}
	if !strings.Contains(string(reset), "Switch engine task") || !strings.Contains(string(reset), "tasks/"+tasks[0].ID+"/receipt.md") {
		t.Fatalf("reset new.md missing accepted notice: %s", reset)
	}
}

func TestCopyAttachmentsHandlesStagedAndViewRelativeLinks(t *testing.T) {
	p, _ := setup(t)
	taskDir := p.Task("demo-task")
	if err := os.MkdirAll(filepath.Join(taskDir, "attachments"), 0700); err != nil {
		t.Fatal(err)
	}
	attachTray := filepath.Join(p.Root, "attach")
	inboxStaged := filepath.Join(p.Queue(), ".attachments")
	if err := os.MkdirAll(attachTray, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(inboxStaged, 0700); err != nil {
		t.Fatal(err)
	}
	trayFile := filepath.Join(attachTray, "123-shot.png")
	stagedFile := filepath.Join(inboxStaged, "abc-note.txt")
	existingTaskFile := filepath.Join(taskDir, "attachments", "existing.png")
	for file, content := range map[string]string{
		trayFile:         "PNG-TRAY",
		stagedFile:       "LONG-TEXT",
		existingTaskFile: "PNG-EXISTING",
	} {
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. new.md referencing .inbox/queue/.attachments/ copies into task attachments and cleans up staging file.
	updatedNew, cleanupNew, err := copyAttachmentsWithCleanup(p.Root, filepath.Join(p.Root, "new.md"), taskDir, "[pasted-text.txt](.inbox/queue/.attachments/abc-note.txt)")
	if err != nil {
		t.Fatal(err)
	}
	if updatedNew != "[pasted-text.txt](attachments/abc-note.txt)" {
		t.Fatalf("unexpected new.md rewrite: %q", updatedNew)
	}
	if len(cleanupNew) != 1 || cleanupNew[0] != stagedFile {
		t.Fatalf("expected .inbox/queue/.attachments cleanup, got %v", cleanupNew)
	}

	// 2. Reply from symlinked view referencing ../attach/ and ../.inbox/tasks/<id>/attachments/
	receipt := filepath.Join(taskDir, "receipt.md")
	reply := "![shot](../attach/123-shot.png)\n![existing](../.inbox/tasks/demo-task/attachments/existing.png)"
	updatedReply, cleanupReply, err := copyAttachmentsWithCleanup(p.Root, receipt, taskDir, reply)
	if err != nil {
		t.Fatal(err)
	}
	wantReply := "![shot](attachments/123-shot.png)\n![existing](attachments/existing.png)"
	if updatedReply != wantReply {
		t.Fatalf("unexpected reply rewrite:\ngot:  %q\nwant: %q", updatedReply, wantReply)
	}
	if len(cleanupReply) != 1 || cleanupReply[0] != trayFile {
		t.Fatalf("expected attach/ cleanup only, got %v", cleanupReply)
	}
	if _, err := os.Stat(existingTaskFile); err != nil {
		t.Fatalf("existing task attachment must remain intact: %v", err)
	}
}

func TestSyncComposeTemplateTracksConfigAndProtectsUserEdits(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Projects["other"] = t.TempDir()
	cfg.AutoClassify = true
	cfg.DefaultExecutor = "agy"
	cfg.Engines["agy"] = settings.Engine{Command: "agy", Model: "model-alpha", ReasoningEffort: "high"}
	cfg.Engines["codex"] = settings.Engine{Command: "codex", Model: "model-beta", ReasoningEffort: "medium"}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	s := instance(p)
	source := filepath.Join(p.Root, "new.md")

	// 1. Legacy empty new.md with an accepted notice is upgraded in-place, preserving the notice.
	legacy := "---\nproject:\ngoal:\nmodel:\n---\n<!-- legacy guidance -->\n\n> 2026-11-25 13:45 已收下。 [old](vscode://file/tmp/receipt.md)\n"
	if err := os.WriteFile(source, []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	if err := s.syncComposeTemplate(cfg); err != nil {
		t.Fatal(err)
	}
	upgraded, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	fm, body := workspace.ReadDocument(string(upgraded))
	if _, hasGoal := fm["goal"]; hasGoal {
		t.Fatalf("legacy goal survived sync: %s", upgraded)
	}
	if fm["project"] != "auto" || fm["engine"] != "agy" || fm["model"] != "model-alpha" || fm["effort"] != "high" {
		t.Fatalf("unexpected synced frontmatter: %+v", fm)
	}
	if !strings.Contains(body, "> 2026-11-25 13:45 已收下。") || !strings.HasSuffix(string(upgraded), "\n\n") {
		t.Fatalf("accepted notice or trailing blank line lost during sync: %q", upgraded)
	}

	// 2. Config change updates untouched new.md automatically and still keeps the notice.
	cfg.DefaultExecutor = "codex"
	if err := s.syncComposeTemplate(cfg); err != nil {
		t.Fatal(err)
	}
	synced, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	fm, body = workspace.ReadDocument(string(synced))
	if fm["engine"] != "codex" || fm["model"] != "model-beta" || fm["effort"] != "medium" || !strings.Contains(body, "> 2026-11-25 13:45 已收下。") {
		t.Fatalf("config update did not refresh new.md: %s", synced)
	}

	// 3. User edits frontmatter before typing a body -> must NOT be overwritten on config change.
	edited := strings.Replace(string(synced), "engine: codex", "engine: pi", 1)
	if err := os.WriteFile(source, []byte(edited), 0644); err != nil {
		t.Fatal(err)
	}
	cfg.Engines["codex"] = settings.Engine{Command: "codex", Model: "model-gamma", ReasoningEffort: "low"}
	if err := s.syncComposeTemplate(cfg); err != nil {
		t.Fatal(err)
	}
	preserved, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if string(preserved) != edited {
		t.Fatalf("user frontmatter edit was overwritten:\ngot:\n%s\nwant:\n%s", preserved, edited)
	}

	// 4. User has a draft body -> must NOT be overwritten.
	draft := string(templates.ComposeForConfig(cfg)) + "\nDraft in progress\n"
	if err := os.WriteFile(source, []byte(draft), 0644); err != nil {
		t.Fatal(err)
	}
	cfg.DefaultExecutor = "agy"
	if err := s.syncComposeTemplate(cfg); err != nil {
		t.Fatal(err)
	}
	afterDraft, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterDraft) != draft {
		t.Fatalf("draft body was overwritten: %s", afterDraft)
	}
}

func TestComposeRestoredAfterEachSubmission(t *testing.T) {
	p, _ := setup(t)
	cfg, err := settings.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	cfg.AutoClassify = false
	cfg.QuietSeconds = 1
	s := instance(p)
	source := filepath.Join(p.Root, "new.md")
	for _, body := range []string{"first request", "second request"} {
		if err := os.WriteFile(source, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		past := time.Now().Add(-3 * time.Second)
		if err := os.Chtimes(source, past, past); err != nil {
			t.Fatal(err)
		}
		if err := s.intakeSource(context.Background(), cfg, source, true); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(source)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(got), string(templates.ComposeForConfig(cfg))) || !strings.Contains(string(got), body) || !strings.Contains(string(got), "receipt.md)") || !strings.HasSuffix(string(got), "\n\n") {
			t.Fatalf("template, accepted notice, or trailing blank line not restored: %q", got)
		}
		if err := s.intakeSource(context.Background(), cfg, source, true); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(p.TasksDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("template produced a phantom task: %d", len(entries))
	}
}
