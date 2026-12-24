package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestBuildProjectCatalogIncludesHintsKnowledgeAndRepoFallback(t *testing.T) {
	root := t.TempDir()
	paths := workspace.New(root)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	alphaDir := filepath.Join(t.TempDir(), "alpha-repo")
	betaDir := filepath.Join(t.TempDir(), "beta-repo")
	if err := os.MkdirAll(alphaDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(betaDir, 0755); err != nil {
		t.Fatal(err)
	}
	knowledgeDir := filepath.Join(root, "projects", "alpha", "knowledge")
	if err := os.MkdirAll(knowledgeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(knowledgeDir, "README.md"), []byte("# Alpha Platform (Chat and Billing)\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(knowledgeDir, "changelog.md"), []byte("# Changelog\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(betaDir, "README.md"), []byte("# Beta Service\n\nHandles webhook ingestion and alerts.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Config{
		Projects: map[string]string{
			"alpha": alphaDir,
			"beta":  betaDir,
		},
		ProjectHints: map[string]string{
			"alpha": "MobileApp, Assistant",
		},
	}
	prompt := buildClassificationPrompt(paths, cfg, []string{"alpha", "beta"}, true, true, false, "", "Design MobileApp flow")
	for _, want := range []string{
		"- alpha: MobileApp, Assistant · Alpha Platform (Chat and Billing)",
		"- beta: Beta Service — Handles webhook ingestion and alerts.",
		"Registered projects:",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("classification prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "Changelog") {
		t.Fatalf("classification prompt should skip changelog.md:\n%s", prompt)
	}
}

func TestSessionReceiptIncludesProjectAndHidesStaleResumeHint(t *testing.T) {
	root := t.TempDir()
	paths := workspace.New(root)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(t.TempDir(), "alpha")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	taskDir := paths.Task("demo-task")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Projects = map[string]string{"alpha": projDir}
	base := workspace.Receipt("needs-you", "en", "Ready.")

	meta := workspace.Meta{
		Engine:        "codex",
		Model:         "model-alpha",
		SessionID:     "sess-123",
		Project:       "alpha",
		ActiveProject: "alpha",
	}
	got := sessionReceipt(base, taskDir, cfg, meta)
	fm, _ := workspace.ReadDocument(got)
	if fm["project"] != "alpha" {
		t.Fatalf("expected frontmatter project=alpha, got %q", fm["project"])
	}
	if !strings.Contains(got, "sess-123") {
		t.Fatalf("expected resume hint when active project matches:\n%s", got)
	}

	// Switching target project while idle should update frontmatter and hide the stale resume hint.
	meta.Project = ""
	gotSwitched := sessionReceipt(base, taskDir, cfg, meta)
	fmSwitched, _ := workspace.ReadDocument(gotSwitched)
	if fmSwitched["project"] != workspace.DefaultProjectDir {
		t.Fatalf("expected frontmatter project=_general, got %q", fmSwitched["project"])
	}
	if strings.Contains(gotSwitched, "sess-123") {
		t.Fatalf("expected stale resume hint to be omitted after project switch:\n%s", gotSwitched)
	}
}

func TestSyncTaskProjectIdleEditAndCompactAlias(t *testing.T) {
	root := t.TempDir()
	paths := workspace.New(root)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(t.TempDir(), "my-app")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.QuietSeconds = 1
	cfg.Projects = map[string]string{"my-app": projDir}

	taskDir := paths.Task("switch-test")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{
		Engine:         "codex",
		Project:        "",
		ActiveProject:  workspace.DefaultProjectDir,
		ReceiptProject: workspace.DefaultProjectDir,
		SessionID:      "old-sess",
		Naming:         &workspace.PendingNaming{Project: true},
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	// User writes compact alias "myapp" in receipt frontmatter.
	edited := workspace.Document(map[string]string{
		"status":  "needs-you",
		"project": "myapp",
		"updated": workspace.FormatTimestamp(time.Now()),
	}, "## Summary\n\nDone.\n\n## Reply\n\n")
	if err := workspace.AtomicWrite(receiptPath, []byte(edited), 0644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-5 * time.Second)
	if err := os.Chtimes(receiptPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	svc := &Service{paths: paths, active: map[string]*process{}}
	task := workspace.Task{ID: "switch-test", Path: taskDir, Status: "needs-you", Meta: meta}
	handled, err := svc.syncTaskProject(cfg, task, taskDir, &meta, edited, nil)
	if err != nil || handled {
		t.Fatalf("syncTaskProject idle returned handled=%v err=%v", handled, err)
	}
	updatedMeta, err := workspace.ReadMeta(taskDir)
	if err != nil {
		t.Fatal(err)
	}
	if updatedMeta.Project != "my-app" || updatedMeta.ReceiptProject != "my-app" {
		t.Fatalf("expected canonical project my-app, got project=%q receipt_project=%q", updatedMeta.Project, updatedMeta.ReceiptProject)
	}
	if updatedMeta.Naming != nil {
		t.Fatalf("expected pending naming.project to be cleared, got %+v", updatedMeta.Naming)
	}
	rawReceipt, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	fm, _ := workspace.ReadDocument(string(rawReceipt))
	if fm["project"] != "my-app" {
		t.Fatalf("expected refreshed receipt frontmatter project=my-app, got %q", fm["project"])
	}
	if strings.Contains(string(rawReceipt), "old-sess") {
		t.Fatalf("expected stale resume hint removed after idle project switch:\n%s", string(rawReceipt))
	}
}

func TestSyncTaskProjectInvalidProjectSetsError(t *testing.T) {
	root := t.TempDir()
	paths := workspace.New(root)
	if err := paths.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.QuietSeconds = 1
	taskDir := paths.Task("bad-project")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{Engine: "codex", ReceiptProject: workspace.DefaultProjectDir}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	receiptPath := filepath.Join(taskDir, "receipt.md")
	edited := workspace.Document(map[string]string{
		"status":  "needs-you",
		"project": "does-not-exist",
		"updated": workspace.FormatTimestamp(time.Now()),
	}, "## Summary\n\nDone.\n\n## Reply\n\n")
	if err := workspace.AtomicWrite(receiptPath, []byte(edited), 0644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-5 * time.Second)
	if err := os.Chtimes(receiptPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	svc := &Service{paths: paths, active: map[string]*process{}}
	task := workspace.Task{ID: "bad-project", Path: taskDir, Status: "needs-you", Meta: meta}
	handled, err := svc.syncTaskProject(cfg, task, taskDir, &meta, edited, nil)
	if err != nil || !handled {
		t.Fatalf("expected invalid project to be handled cleanly, got handled=%v err=%v", handled, err)
	}
	raw, err := os.ReadFile(receiptPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "does-not-exist") {
		t.Fatalf("expected invalid project error in receipt:\n%s", string(raw))
	}
}
