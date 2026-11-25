package dreaming

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func setupDreamingWorkspace(t *testing.T) (workspace.Paths, settings.Config) {
	t.Helper()
	root := t.TempDir()
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	knowDir := filepath.Join(root, "library", "knowledge")
	if err := os.MkdirAll(filepath.Join(knowDir, "inbox"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "library", "artifacts", "inbox"), 0700); err != nil {
		t.Fatal(err)
	}
	// Initialize git repository inside library/knowledge
	if _, stderr, err := gitRun(knowDir, "init"); err != nil {
		t.Fatalf("git init: %v %s", err, stderr)
	}
	_, _, _ = gitRun(knowDir, "config", "user.email", "test@example.com")
	_, _, _ = gitRun(knowDir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(knowDir, "README.md"), []byte("# Knowledge Index\n\n- [inbox](inbox/README.md)\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(knowDir, "inbox", "README.md"), []byte("# Inbox\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, stderr, err := gitRun(knowDir, "add", "-A"); err != nil {
		t.Fatalf("git add: %v %s", err, stderr)
	}
	if _, stderr, err := gitRun(knowDir, "commit", "-m", "init knowledge"); err != nil {
		t.Fatalf("git commit: %v %s", err, stderr)
	}

	projDir := filepath.Join(root, "repo-inbox")
	if err := os.MkdirAll(projDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Projects = map[string]string{"inbox": projDir}
	cfg.DefaultProject = "inbox"
	cfg.Plugins[ID] = settings.PluginConfig{Enabled: true, Maintenance: true}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	return p, cfg
}

func TestDreamingCollectValidateAndCommitFlow(t *testing.T) {
	p, cfg := setupDreamingWorkspace(t)
	opts := DefaultOptions()

	// Create 3 tasks: 1 completed, 1 running (skipped), 1 trivial greeting (auto-skipped)
	doneDir := p.Task("arch-cleanup")
	if err := os.MkdirAll(filepath.Join(doneDir, "scratch"), 0700); err != nil {
		t.Fatal(err)
	}
	scratchReport := filepath.Join(doneDir, "scratch", "design.md")
	if err := os.WriteFile(scratchReport, []byte("# Design\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(doneDir, "request.md"), []byte(workspace.Document(map[string]string{"project": "inbox"}, "Design plugin contract\n")), 0600); err != nil {
		t.Fatal(err)
	}
	receiptBody := "---\nstatus: review\nupdated: 2026-11-25T10:00:00Z\n---\n## 结论\nDefined Plugin Contract v1.\n\n## 产物\n- [design.md](scratch/design.md)\n\n## 你的答复\n"
	if err := os.WriteFile(filepath.Join(doneDir, "receipt.md"), []byte(receiptBody), 0600); err != nil {
		t.Fatal(err)
	}

	runDir := p.Task("active-work")
	if err := os.MkdirAll(runDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "receipt.md"), []byte("---\nstatus: running\n---\nWorking...\n"), 0600); err != nil {
		t.Fatal(err)
	}

	helloDir := p.Task("hello-greeting-1")
	if err := os.MkdirAll(helloDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(helloDir, "receipt.md"), []byte("---\nstatus: closed\n---\nHi!\n"), 0600); err != nil {
		t.Fatal(err)
	}

	batch, err := Collect(p, cfg, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	if batch.Summary.SelectedCandidates != 1 || batch.Summary.RunningSkipped != 1 || batch.Summary.AutoSkip != 1 {
		t.Fatalf("unexpected collect summary: %+v", batch.Summary)
	}
	if batch.Summary.PromotionCandidates != 1 {
		t.Fatalf("expected 1 promotion candidate, got %+v", batch.PromotionCandidates)
	}
	if len(batch.ByProject["inbox"]) != 1 || batch.ByProject["inbox"][0].ID != "arch-cleanup" {
		t.Fatalf("unexpected project routing: %+v", batch.ByProject)
	}

	// Write batch file and update a topic page
	batchFile := filepath.Join(t.TempDir(), "batch.json")
	if err := writeJSONFile(batchFile, batch); err != nil {
		t.Fatal(err)
	}
	topicPage := filepath.Join(p.Root, "library", "knowledge", "inbox", "plugins.md")
	if err := os.WriteFile(topicPage, []byte("# Plugins\n\nPlugin Contract v1 finalized.\n"), 0600); err != nil {
		t.Fatal(err)
	}

	// Validate passes on valid page
	val := Validate(p, opts, false, true)
	if !val.OK || val.DirtyCount == 0 {
		t.Fatalf("expected valid dirty knowledge repo, got %+v", val)
	}

	// Require-clean fails before commit
	cleanCheck := Validate(p, opts, true, false)
	if cleanCheck.OK {
		t.Fatal("expected require-clean to fail on dirty knowledge repo")
	}

	// Commit succeeds and updates state atomically
	res, err := Commit(p, opts, CommitOptions{
		BatchJSON: batchFile,
		Message:   "test dreaming commit",
	})
	if err != nil || !res.OK || res.KnowledgeCommit == "" || res.SourcesUpdated != 2 {
		t.Fatalf("unexpected commit result: %+v err=%v", res, err)
	}

	// Re-collecting reports unchanged and 0 selected candidates
	batch2, err := Collect(p, cfg, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	if batch2.Summary.SelectedCandidates != 0 || batch2.Summary.Unchanged != 2 {
		t.Fatalf("expected idempotent second collect, got %+v", batch2.Summary)
	}
}

func TestDreamingValidateDetectsBudgetAndBrokenLink(t *testing.T) {
	p, _ := setupDreamingWorkspace(t)
	opts := DefaultOptions()
	oversized := filepath.Join(p.Root, "library", "knowledge", "inbox", "huge.md")
	content := strings.Repeat("a", opts.Budgets.TopicMaxChars+50) + "\n[missing](missing-file.md)\n"
	if err := os.WriteFile(oversized, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	val := Validate(p, opts, false, true)
	if val.OK {
		t.Fatal("expected validation failure")
	}
	joined := strings.Join(val.Errors, "\n")
	if !strings.Contains(joined, "budget exceeded") || !strings.Contains(joined, "broken link") {
		t.Fatalf("expected budget + broken link errors, got: %s", joined)
	}
}

func TestDreamingAuditAndSoftArchiveArtifacts(t *testing.T) {
	p, cfg := setupDreamingWorkspace(t)
	opts := DefaultOptions()
	art := filepath.Join(p.Root, "library", "artifacts", "inbox")

	// Build leak + duplicate dir + stale snapshot
	if err := os.MkdirAll(filepath.Join(art, "demo"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(art, "demo 2"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(art, "demo 2", "copy.md"), []byte("dup"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(art, "node_modules"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(art, "node_modules", "pkg.js"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(art, "old-report.md")
	if err := os.WriteFile(stale, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-45 * 24 * time.Hour)
	if err := os.Chtimes(stale, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	report := AuditArtifacts(p, opts)
	if len(report.BuildLeaks) != 1 || len(report.DuplicateDirs) != 1 || report.StaleSnapshotsCount != 1 {
		t.Fatalf("unexpected audit counts: leaks=%d dups=%d stale=%d", len(report.BuildLeaks), len(report.DuplicateDirs), report.StaleSnapshotsCount)
	}
	md := RenderChecklistMarkdown(report)
	if !strings.Contains(md, "Duplicate dir") || strings.Contains(md, "vscode://") {
		t.Fatalf("unexpected checklist markdown: %s", md)
	}

	// Dry-run does not move files
	dry, err := SoftArchiveGroups(p, opts, map[string]bool{"A": true, "D": true}, true)
	if err != nil || dry.MovedEntries != 3 {
		t.Fatalf("unexpected dry-run archive: %+v err=%v", dry, err)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Fatal("dry-run moved stale file")
	}

	// Real soft-archive moves unreferenced items into _archive/YYYY-MM/
	realRes, err := SoftArchiveGroups(p, opts, map[string]bool{"A": true, "D": true}, false)
	if err != nil || realRes.MovedEntries != 3 || realRes.ManifestPath == "" {
		t.Fatalf("unexpected archive result: %+v err=%v", realRes, err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("stale file was not moved")
	}
	if _, err := os.Stat(realRes.ManifestPath); err != nil {
		t.Fatal("archive-manifest.json missing")
	}

	// Verify CLI tool dispatch works end-to-end
	var buf bytes.Buffer
	if err := New().RunTool(p, cfg, []string{"status"}, &buf); err != nil {
		t.Fatalf("RunTool status failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil || parsed["plugin"] != ID {
		t.Fatalf("unexpected status JSON: %s", buf.String())
	}
}
