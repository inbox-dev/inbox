package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func buildRealisticIdleWorkspace(tb testing.TB, closedCount, activeCount int, withRemote bool) (workspace.Paths, settings.Config) {
	tb.Helper()
	p := workspace.New(tb.TempDir())
	if err := p.Ensure(); err != nil {
		tb.Fatal(err)
	}
	projects := []string{"inbox", "j-ai", "varden", "slops", "j-ai-feedback", "home", "box", "justco", "kb-portal", "_general"}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.Notifications = false
	cfg.QuietSeconds = 1
	cfg.ScratchDays = 14
	cfg.Projects = map[string]string{}
	for _, proj := range projects {
		if proj != "_general" {
			cfg.Projects[proj] = tb.TempDir()
		}
	}
	if withRemote {
		cfg.Remote.Enabled = true
		cfg.Remote.Dir = tb.TempDir()
	}
	if err := settings.Save(p, cfg); err != nil {
		tb.Fatal(err)
	}

	// Build a realistic ~6.8 KB session.json payload (runs + quota + usage) matching ~8.4 MB / 1,240 tasks.
	quotaPayload := json.RawMessage(`{"provider":"agy","windows":[{"name":"5h","remaining_pct":81,"reset_at":"2026-12-23T11:49:00+08:00"},{"name":"7d","remaining_pct":48,"reset_at":"2026-12-27T14:45:00+08:00"}],"models":{"default":{"remaining":81,"limit":100},"fast":{"remaining":95,"limit":100},"padding":"` + strings.Repeat("q", 900) + `"}}`)
	usagePayload := json.RawMessage(`{"input_tokens":120450,"cached_input_tokens":2500000,"output_tokens":18320,"reasoning_tokens":4210}`)
	runs := make([]workspace.ExecutionRun, 4)
	for r := range runs {
		runs[r] = workspace.ExecutionRun{
			RoundID:             fmt.Sprintf("round-%d-20261220T100000Z", r+1),
			Engine:              "codex",
			Started:             "2026-12-20T10:00:00Z",
			SessionID:           fmt.Sprintf("019a1234-5678-7000-8000-%012d", r+1),
			SessionConfirmed:    true,
			ExecutionStartedAt:  "2026-12-20T10:00:02Z",
			ExecutionStartEvent: "thread.started",
			AgyQuota:            quotaPayload,
			QuotaAt:             "2026-12-20T10:05:00Z",
		}
	}

	now := time.Now()
	oldUpdated := now.Add(-30 * 24 * time.Hour)
	recentUpdated := now.Add(-2 * 24 * time.Hour)
	activeUpdated := now.Add(-10 * time.Minute)
	agedMtime := now.Add(-10 * time.Minute)

	writeAged := func(path string, data []byte) {
		tb.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			tb.Fatal(err)
		}
		if err := os.Chtimes(path, agedMtime, agedMtime); err != nil {
			tb.Fatal(err)
		}
	}

	for i := 0; i < closedCount; i++ {
		id := fmt.Sprintf("archived-task-%04d", i)
		proj := projects[i%len(projects)]
		taskDir := p.Task(id)
		runDir := filepath.Join(taskDir, ".run")
		if err := os.MkdirAll(runDir, 0700); err != nil {
			tb.Fatal(err)
		}
		updated := oldUpdated
		if i%4 == 0 {
			updated = recentUpdated
			scratchDir := filepath.Join(taskDir, "scratch")
			if err := os.MkdirAll(scratchDir, 0700); err != nil {
				tb.Fatal(err)
			}
			_ = os.Chtimes(scratchDir, agedMtime, agedMtime)
		}
		if i%4 == 1 {
			inboxDir := filepath.Join(runDir, "reply-inbox")
			if err := os.MkdirAll(inboxDir, 0700); err != nil {
				tb.Fatal(err)
			}
			_ = os.Chtimes(inboxDir, agedMtime, agedMtime)
		}
		if i%10 == 0 {
			sayDir := filepath.Join(runDir, "say")
			if err := os.MkdirAll(sayDir, 0700); err != nil {
				tb.Fatal(err)
			}
			_ = os.Chtimes(sayDir, agedMtime, agedMtime)
		}
		meta := workspace.Meta{
			Title:          id,
			Project:        proj,
			ReceiptProject: proj,
			Engine:         "codex",
			ReceiptEngine:  "codex",
			SessionID:      fmt.Sprintf("sess-%04d", i),
			Round:          4,
			HandedBack:     true,
			HandoffStatus:  "review",
			Started:        updated.Add(-10 * time.Minute).UTC().Format(time.RFC3339),
			Updated:        updated.UTC().Format(time.RFC3339),
			Runs:           runs,
			Quota:          quotaPayload,
			Usage:          usagePayload,
		}
		rawMeta, err := json.MarshalIndent(meta, "", "  ")
		if err != nil {
			tb.Fatal(err)
		}
		writeAged(filepath.Join(runDir, "session.json"), append(rawMeta, '\n'))
		writeAged(filepath.Join(taskDir, "request.md"), []byte(fmt.Sprintf("---\nproject: %q\n---\nCompleted historical task %d request body.\n", proj, i)))
		receiptBody := fmt.Sprintf("## 结论\n\n已完成历史任务 %d 的排查与交付。\n%s\n## 回复\n", i, strings.Repeat("详细说明内容记录。\n", 20))
		receiptDoc := workspace.Document(map[string]string{
			"status":  "closed",
			"project": proj,
			"updated": workspace.FormatTimestamp(updated),
		}, receiptBody)
		writeAged(filepath.Join(taskDir, "receipt.md"), []byte(receiptDoc))
		_ = os.Chtimes(runDir, agedMtime, agedMtime)
		_ = os.Chtimes(taskDir, agedMtime, agedMtime)
	}

	activeStatuses := []string{"review", "needs-you", "later"}
	for i := 0; i < activeCount; i++ {
		id := fmt.Sprintf("active-task-%02d", i)
		proj := projects[i%len(projects)]
		status := activeStatuses[i%len(activeStatuses)]
		taskDir := p.Task(id)
		runDir := filepath.Join(taskDir, ".run")
		if err := os.MkdirAll(runDir, 0700); err != nil {
			tb.Fatal(err)
		}
		meta := workspace.Meta{
			Title:          id,
			Project:        proj,
			ReceiptProject: proj,
			Engine:         "codex",
			ReceiptEngine:  "codex",
			Round:          1,
			Started:        activeUpdated.UTC().Format(time.RFC3339),
			Updated:        activeUpdated.UTC().Format(time.RFC3339),
			Runs:           runs[:1],
			Quota:          quotaPayload,
			Usage:          usagePayload,
		}
		rawMeta, err := json.MarshalIndent(meta, "", "  ")
		if err != nil {
			tb.Fatal(err)
		}
		writeAged(filepath.Join(runDir, "session.json"), append(rawMeta, '\n'))
		writeAged(filepath.Join(taskDir, "request.md"), []byte(fmt.Sprintf("---\nproject: %q\n---\nActive task %d.\n", proj, i)))
		receiptDoc := workspace.Document(map[string]string{
			"status":  status,
			"project": proj,
			"updated": workspace.FormatTimestamp(activeUpdated),
		}, "## 结论\n\n待查看。\n\n## 回复\n")
		writeAged(filepath.Join(taskDir, "receipt.md"), []byte(receiptDoc))
		_ = os.Chtimes(runDir, agedMtime, agedMtime)
		_ = os.Chtimes(taskDir, agedMtime, agedMtime)
	}
	_ = os.Chtimes(p.TasksDir(), agedMtime, agedMtime)

	// Seed realistic project artifacts (300 files across projects) to exercise SyncViews asset walks.
	for i := 0; i < 300; i++ {
		proj := projects[i%len(projects)]
		artDir := p.ProjectArtifacts(proj)
		if err := os.MkdirAll(artDir, 0700); err != nil {
			tb.Fatal(err)
		}
		writeAged(filepath.Join(artDir, fmt.Sprintf("report-%03d.md", i)), []byte("# Report\n"))
	}

	return p, cfg
}

func ageWorkViewDirs(p workspace.Paths, age time.Duration) {
	past := time.Now().Add(-age)
	for _, group := range workspace.AllViewDirs() {
		dir := filepath.Join(p.Root, group)
		_ = os.Chtimes(dir, past, past)
	}
}

func TestTickSkipsUnchangedClosedTasksAcross1200Archive(t *testing.T) {
	p, _ := buildRealisticIdleWorkspace(t, 1200, 5, true)
	s := instance(p)
	ctx := context.Background()

	// Warmup tick 1 populates cache & views; age newly created work-view dirs;
	// warmup tick 2 stabilizes view dir stamps.
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	ageWorkViewDirs(p, 10*time.Second)
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}

	if got := len(s.cache().closed); got != 1200 {
		t.Fatalf("expected 1200 quiescent closed tasks cached, got %d", got)
	}

	before := workspace.TaskCacheStats()
	for i := 0; i < 5; i++ {
		if err := s.tick(ctx); err != nil {
			t.Fatalf("idle tick %d failed: %v", i, err)
		}
	}
	after := workspace.TaskCacheStats()

	if got := after.MetaReads - before.MetaReads; got != 0 {
		t.Fatalf("expected 0 session.json disk reads across 5 idle ticks, got %d", got)
	}
	if got := after.ReceiptReads - before.ReceiptReads; got != 0 {
		t.Fatalf("expected 0 receipt.md disk reads across 5 idle ticks, got %d", got)
	}
	if got := after.HashReads - before.HashReads; got != 0 {
		t.Fatalf("expected 0 receipt sha256 reads across 5 idle ticks, got %d", got)
	}
}

func TestTickClosedTaskExternalEditsReactivateImmediately(t *testing.T) {
	p, _ := buildRealisticIdleWorkspace(t, 1050, 3, false)
	s := instance(p)
	ctx := context.Background()

	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	ageWorkViewDirs(p, 10*time.Second)
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if got := len(s.cache().closed); got != 1050 {
		t.Fatalf("expected 1050 closed tasks cached, got %d", got)
	}

	// Case A: External in-place edit to receipt.md changing status closed -> needs-you.
	editID := "archived-task-0500"
	editReceipt := filepath.Join(p.Task(editID), "receipt.md")
	reopenedDoc := workspace.Document(map[string]string{
		"status":  "needs-you",
		"project": "inbox",
		"updated": workspace.FormatTimestamp(time.Now()),
	}, "## 结论\n\n重新打开排查。\n\n## 回复\n")
	if err := os.WriteFile(editReceipt, []byte(reopenedDoc), 0644); err != nil {
		t.Fatal(err)
	}
	beforeA := workspace.TaskCacheStats()
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	afterA := workspace.TaskCacheStats()
	if got := afterA.ReceiptReads - beforeA.ReceiptReads; got > 2 {
		t.Fatalf("expected only edited task to re-read receipt.md, got %d reads", got)
	}
	if _, err := os.Lstat(filepath.Join(p.Root, "action", editID+".md")); err != nil {
		t.Fatalf("reopened closed task missing from action/: %v", err)
	}
	if _, stillClosed := s.cache().closed[editID]; stillClosed {
		t.Fatalf("reopened task %s should be evicted from closed cache", editID)
	}

	// Case B: External direct reply ("restore") in receipt.md must respect QuietSeconds
	// and MUST NOT prematurely re-enter closed quiescence before quiet elapses.
	replyID := "archived-task-0600"
	replyReceipt := filepath.Join(p.Task(replyID), "receipt.md")
	rawReply, err := os.ReadFile(replyReceipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replyReceipt, append(rawReply, []byte("restore\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	// Tick immediately while inside QuietSeconds (1s).
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, prematurelyCached := s.cache().closed[replyID]; prematurelyCached {
		t.Fatalf("task %s with unconsumed reply inside QuietSeconds was prematurely cached as quiescent", replyID)
	}
	// Advance mtime past QuietSeconds and tick again -> must restore to needs-you.
	pastQuiet := time.Now().Add(-5 * time.Second)
	if err := os.Chtimes(replyReceipt, pastQuiet, pastQuiet); err != nil {
		t.Fatal(err)
	}
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	afterReplyRaw, err := os.ReadFile(replyReceipt)
	if err != nil {
		t.Fatal(err)
	}
	if got := workspace.Status(string(afterReplyRaw)); got != "needs-you" {
		t.Fatalf("expected %s restored to needs-you after QuietSeconds, got %q", replyID, got)
	}
	if _, err := os.Lstat(filepath.Join(p.Root, "action", replyID+".md")); err != nil {
		t.Fatalf("restored task %s missing from action/: %v", replyID, err)
	}

	// Case C: External QueueReply on quiescent closed tasks BOTH without pre-existing
	// reply-inbox (0700: 700%4==0) and with pre-existing empty reply-inbox (0701: 701%4==1).
	for _, qid := range []string{"archived-task-0700", "archived-task-0701"} {
		if err := workspace.QueueReply(p.Task(qid), "restore"); err != nil {
			t.Fatalf("QueueReply(%s): %v", qid, err)
		}
	}
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	for _, qid := range []string{"archived-task-0700", "archived-task-0701"} {
		raw, err := os.ReadFile(filepath.Join(p.Task(qid), "receipt.md"))
		if err != nil {
			t.Fatal(err)
		}
		if got := workspace.Status(string(raw)); got != "needs-you" {
			t.Fatalf("expected queued restore on %s -> needs-you, got %q", qid, got)
		}
		if _, err := os.Lstat(filepath.Join(p.Root, "action", qid+".md")); err != nil {
			t.Fatalf("restored queued task %s missing from action/: %v", qid, err)
		}
	}

	// Case D: External project reclassification in receipt.md frontmatter on a closed task.
	reclassID := "archived-task-0800"
	reclassReceipt := filepath.Join(p.Task(reclassID), "receipt.md")
	reclassDoc := workspace.Document(map[string]string{
		"status":  "closed",
		"project": "varden",
		"updated": "2026-11-15 10:00:00",
	}, "## 结论\n\n改归类到 varden。\n\n## 回复\n")
	if err := os.WriteFile(reclassReceipt, []byte(reclassDoc), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(reclassReceipt, pastQuiet, pastQuiet); err != nil {
		t.Fatal(err)
	}
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	meta, err := workspace.ReadMeta(p.Task(reclassID))
	if err != nil || meta.Project != "varden" {
		t.Fatalf("expected %s project reclassified to varden, got %+v err=%v", reclassID, meta.Project, err)
	}
	matches, err := filepath.Glob(filepath.Join(p.ProjectArchive("varden"), "*", "*-"+reclassID+".md"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected archive link moved to projects/varden/archive, got %v err=%v", matches, err)
	}
}

func TestTickClosedTaskRetentionExpiryAndSubtaskReopen(t *testing.T) {
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "en"
	cfg.Notifications = false
	cfg.QuietSeconds = 1
	cfg.ScratchDays = 14
	cfg.Projects = map[string]string{"demo": t.TempDir()}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	aged := now.Add(-10 * time.Minute)
	// Task 1: closed 13 days ago (not expired yet), with scratch/ and stream.jsonl.
	retDir := p.Task("retention-due")
	if err := os.MkdirAll(filepath.Join(retDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(retDir, "scratch"), 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(retDir, ".run", "stream.jsonl"), []byte("{}\n"), 0600)
	_ = os.WriteFile(filepath.Join(retDir, "request.md"), []byte("---\nproject: \"demo\"\n---\ncheck retention\n"), 0600)
	_ = os.WriteFile(filepath.Join(retDir, "receipt.md"), []byte(workspace.Receipt("closed", "en", "done")), 0600)
	_ = workspace.WriteMeta(retDir, workspace.Meta{
		Project: "demo",
		Updated: now.Add(-13 * 24 * time.Hour).UTC().Format(time.RFC3339),
	})
	for _, target := range []string{
		filepath.Join(retDir, ".run", "session.json"),
		filepath.Join(retDir, ".run", "stream.jsonl"),
		filepath.Join(retDir, "request.md"),
		filepath.Join(retDir, "receipt.md"),
		filepath.Join(retDir, ".run"),
		retDir,
	} {
		_ = os.Chtimes(target, aged, aged)
	}

	// Task 2 + 3: closed parent + closed child linked via subtasks.jsonl.
	parentDir := p.Task("closed-parent")
	childDir := p.Task("closed-child")
	for _, dir := range []string{parentDir, childDir} {
		_ = os.MkdirAll(filepath.Join(dir, ".run"), 0700)
		_ = os.WriteFile(filepath.Join(dir, "request.md"), []byte("---\nproject: \"demo\"\n---\nhi\n"), 0600)
		_ = os.WriteFile(filepath.Join(dir, "receipt.md"), []byte(workspace.Receipt("closed", "en", "ok")), 0600)
		_ = workspace.WriteMeta(dir, workspace.Meta{Project: "demo", Updated: aged.UTC().Format(time.RFC3339)})
	}
	if err := workspace.RecordSubtask(parentDir, "closed-child"); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{parentDir, childDir} {
		for _, sub := range []string{".run/session.json", ".run/subtasks.jsonl", "request.md", "receipt.md", ".run", ""} {
			_ = os.Chtimes(filepath.Join(dir, filepath.FromSlash(sub)), aged, aged)
		}
	}
	_ = os.Chtimes(p.TasksDir(), aged, aged)

	s := instance(p)
	ctx := context.Background()
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	// Both retention-due and closed-parent should now be quiescent, and scratch/stream still present.
	if _, ok := s.cache().closed["retention-due"]; !ok {
		t.Fatal("expected retention-due to enter closed quiescence cache")
	}
	if _, err := os.Stat(filepath.Join(retDir, "scratch")); err != nil {
		t.Fatalf("scratch should still exist before ScratchDays expires: %v", err)
	}

	// Lower ScratchDays in config -> config change invalidates cache & sweeps expired scratch/stream.
	cfg.ScratchDays = 7
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(retDir, "scratch")); !os.IsNotExist(err) {
		t.Fatalf("expected scratch cleaned after ScratchDays lowered, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(retDir, ".run", "stream.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("expected stream.jsonl cleaned after ScratchDays lowered, err=%v", err)
	}

	// Verify natural retentionDueAt expiry triggers sweep without any config change.
	timerDir := p.Task("retention-timer")
	if err := os.MkdirAll(filepath.Join(timerDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(timerDir, "scratch"), 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(timerDir, "request.md"), []byte("---\nproject: \"demo\"\n---\ntimer\n"), 0600)
	_ = os.WriteFile(filepath.Join(timerDir, "receipt.md"), []byte(workspace.Receipt("closed", "en", "done")), 0600)
	_ = workspace.WriteMeta(timerDir, workspace.Meta{
		Project: "demo",
		Updated: time.Now().Add(-7*24*time.Hour + 1500*time.Millisecond).UTC().Format(time.RFC3339),
	})
	for _, target := range []string{
		filepath.Join(timerDir, ".run", "session.json"),
		filepath.Join(timerDir, "request.md"),
		filepath.Join(timerDir, "receipt.md"),
		filepath.Join(timerDir, ".run"),
		timerDir,
	} {
		_ = os.Chtimes(target, aged, aged)
	}
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	entry, ok := s.cache().closed["retention-timer"]
	if !ok || entry.retentionCleaned || entry.retentionDueAt.IsZero() {
		t.Fatalf("expected retention-timer cached with future retentionDueAt, got %+v ok=%v", entry, ok)
	}
	if _, err := os.Stat(filepath.Join(timerDir, "scratch")); err != nil {
		t.Fatalf("scratch should survive before retentionDueAt: %v", err)
	}
	time.Sleep(1600 * time.Millisecond)
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(timerDir, "scratch")); !os.IsNotExist(err) {
		t.Fatalf("expected scratch cleaned once retentionDueAt elapsed, err=%v", err)
	}
	if refreshed := s.cache().closed["retention-timer"]; refreshed == nil || !refreshed.retentionCleaned {
		t.Fatalf("expected retention-timer marked retentionCleaned after sweep, got %+v", refreshed)
	}

	// Re-verify closed-parent is quiescent, then manually reopen closed-child -> parent must re-close it.
	if _, ok := s.cache().closed["closed-parent"]; !ok {
		t.Fatal("expected closed-parent in closed cache")
	}
	if err := os.WriteFile(filepath.Join(childDir, "receipt.md"), []byte(workspace.Receipt("needs-you", "en", "reopened")), 0644); err != nil {
		t.Fatal(err)
	}
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	rawChild, err := os.ReadFile(filepath.Join(childDir, "receipt.md"))
	if err != nil {
		t.Fatal(err)
	}
	if got := workspace.Status(string(rawChild)); got != "closed" {
		t.Fatalf("expected closed parent to re-close reopened child subtask, got %q", got)
	}
}

func TestTickWorkViewExternalDeletionRestoredIncrementally(t *testing.T) {
	p, _ := buildRealisticIdleWorkspace(t, 1050, 3, false)
	s := instance(p)
	ctx := context.Background()
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	ageWorkViewDirs(p, 10*time.Second)
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}

	// active-task-01 has status "needs-you" -> action/active-task-01.md.
	linkPath := filepath.Join(p.Root, "action", "active-task-01.md")
	if err := os.Remove(linkPath); err != nil {
		t.Fatalf("remove work view link: %v", err)
	}
	before := workspace.TaskCacheStats()
	if err := s.tick(ctx); err != nil {
		t.Fatal(err)
	}
	after := workspace.TaskCacheStats()

	if _, err := os.Lstat(linkPath); err != nil {
		t.Fatalf("expected deleted work view link restored immediately: %v", err)
	}
	if got := after.MetaReads - before.MetaReads; got != 0 {
		t.Fatalf("expected 0 meta reads when restoring work view link, got %d", got)
	}
	if got := after.ReceiptReads - before.ReceiptReads; got != 0 {
		t.Fatalf("expected 0 receipt reads when restoring work view link, got %d", got)
	}
}

func BenchmarkTickIdle1200ClosedTasks(b *testing.B) {
	p, _ := buildRealisticIdleWorkspace(b, 1240, 7, false)
	s := instance(p)
	ctx := context.Background()
	if err := s.tick(ctx); err != nil {
		b.Fatal(err)
	}
	ageWorkViewDirs(p, 10*time.Second)
	if err := s.tick(ctx); err != nil {
		b.Fatal(err)
	}
	before := workspace.TaskCacheStats()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := s.tick(ctx); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	after := workspace.TaskCacheStats()
	b.ReportMetric(float64(after.MetaReads-before.MetaReads)/float64(b.N), "meta-reads/op")
	b.ReportMetric(float64(after.ReceiptReads-before.ReceiptReads)/float64(b.N), "receipt-reads/op")
}

func BenchmarkTickIdle1200ClosedTasksWithRemote(b *testing.B) {
	p, _ := buildRealisticIdleWorkspace(b, 1240, 7, true)
	s := instance(p)
	ctx := context.Background()
	if err := s.tick(ctx); err != nil {
		b.Fatal(err)
	}
	ageWorkViewDirs(p, 10*time.Second)
	if err := s.tick(ctx); err != nil {
		b.Fatal(err)
	}
	before := workspace.TaskCacheStats()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := s.tick(ctx); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	after := workspace.TaskCacheStats()
	b.ReportMetric(float64(after.MetaReads-before.MetaReads)/float64(b.N), "meta-reads/op")
	b.ReportMetric(float64(after.ReceiptReads-before.ReceiptReads)/float64(b.N), "receipt-reads/op")
}
