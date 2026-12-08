package runner

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func setupStaleViewWorkspace(t *testing.T, viewStyle string, quietSeconds int) (workspace.Paths, settings.Config) {
	t.Helper()
	p := workspace.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "zh"
	cfg.ViewStyle = viewStyle
	cfg.QuietSeconds = quietSeconds
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	return p, cfg
}

func writeAgedStaleFile(t *testing.T, path, content string) {
	t.Helper()
	if err := workspace.AtomicWrite(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileStaleViewFileRecoversReplyAfterBackgroundRename(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows navigation uses the editor tree")
	}
	p, cfg := setupStaleViewWorkspace(t, "numbered", 1)
	taskDir := p.Task("pending-e1063ca50f8c")
	if err := os.MkdirAll(taskDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte("---\nproject: \"inbox\"\n---\ncheck paste\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "receipt.md"), []byte(workspace.Receipt("review", "zh", "已完成修复。")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Title: "vscode-copy-paste-broken"}); err != nil {
		t.Fatal(err)
	}
	if err := workspace.SyncViews(p, "numbered"); err != nil {
		t.Fatal(err)
	}

	// Simulate an editor saving the stale tab path from before background naming.
	stalePath := filepath.Join(p.Root, "1-doing", "pending-e1063ca50f8c.md")
	staleContent := strings.Join([]string{
		"---",
		`status: "running"`,
		`updated: "2026-11-25T16:35:16+08:00"`,
		"---",
		"## 结论",
		"",
		"正在执行；在这里回复即可中断并继续。",
		"",
		"<!-- inbox-session:start -->",
		"运行进度：[progress.log](.run/progress.log)",
		"<!-- inbox-session:end -->",
		"",
		"## 你的答复",
		"然后progress.log和chat.md通过里面的链接也点不过去",
		"",
	}, "\n")
	writeAgedStaleFile(t, stalePath, staleContent)

	svc := &Service{paths: p}
	tasks, err := workspace.List(p)
	if err != nil {
		t.Fatal(err)
	}
	svc.reconcileStaleViewFiles(cfg, tasks)

	if _, err := os.Lstat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("stale view file was not removed: %v", err)
	}
	mailboxPath, queued, err := oldestReply(taskDir)
	if err != nil {
		t.Fatal(err)
	}
	if mailboxPath == "" || queued != "然后progress.log和chat.md通过里面的链接也点不过去" {
		t.Fatalf("expected recovered reply in mailbox, got path=%q text=%q", mailboxPath, queued)
	}

	// Canonical view hardlink in 2-done must remain intact.
	receiptInfo, err := os.Stat(filepath.Join(taskDir, "receipt.md"))
	if err != nil {
		t.Fatal(err)
	}
	canonicalLink := filepath.Join(p.Root, "2-done", "vscode-copy-paste-broken.md")
	if info, err := os.Lstat(canonicalLink); err != nil || !info.Mode().IsRegular() || !os.SameFile(info, receiptInfo) {
		t.Fatalf("canonical view hardlink damaged: %v", err)
	}
}

func TestReconcileStaleViewFileRestoresBlockedSymlinkAndCopiesAttachments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows navigation uses the editor tree")
	}
	p, cfg := setupStaleViewWorkspace(t, "numbered", 1)
	taskDir := p.Task("pending-abc123")
	if err := os.MkdirAll(taskDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte("---\nproject: \"inbox\"\n---\ncheck layout\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "receipt.md"), []byte(workspace.Receipt("review", "zh", "先看下效果。")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Title: "fix-layout"}); err != nil {
		t.Fatal(err)
	}
	if err := workspace.SyncViews(p, "numbered"); err != nil {
		t.Fatal(err)
	}

	// Place a pasted screenshot in workspace attach/ referenced relatively from 3-done/.
	shotPath := filepath.Join(p.Root, "attach", "shot.png")
	if err := workspace.AtomicWrite(shotPath, []byte("png-bytes"), 0600); err != nil {
		t.Fatal(err)
	}

	// Replace the active symlink with a stale regular receipt file carrying a reply + attachment.
	viewPath := filepath.Join(p.Root, "2-done", "fix-layout.md")
	if err := os.Remove(viewPath); err != nil {
		t.Fatal(err)
	}
	staleContent := workspace.Receipt("review", "zh", "先看下效果。") + "请看截图 ![shot.png](../attach/shot.png)\n"
	writeAgedStaleFile(t, viewPath, staleContent)

	svc := &Service{paths: p}
	tasks, err := workspace.List(p)
	if err != nil {
		t.Fatal(err)
	}
	svc.reconcileStaleViewFiles(cfg, tasks)

	if _, err := os.Lstat(viewPath); !os.IsNotExist(err) {
		t.Fatalf("blocking stale regular file survived: %v", err)
	}
	if err := workspace.SyncViews(p, "numbered"); err != nil {
		t.Fatalf("SyncViews failed after stale file removal: %v", err)
	}
	receiptInfo, err := os.Stat(filepath.Join(taskDir, "receipt.md"))
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(viewPath)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, receiptInfo) {
		t.Fatalf("expected hardlink to be restored at %s, err=%v", viewPath, err)
	}
	_, queued, err := oldestReply(taskDir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(queued, "attachments/shot.png") {
		t.Fatalf("expected attachment link rewritten in recovered reply, got %q", queued)
	}
	if _, err := os.Stat(filepath.Join(taskDir, "attachments", "shot.png")); err != nil {
		t.Fatalf("expected attachment copied into task attachments/: %v", err)
	}
	if _, err := os.Stat(shotPath); !os.IsNotExist(err) {
		t.Fatalf("expected temporary workspace attach/shot.png cleaned up, err=%v", err)
	}
}

func TestReconcileStaleViewFilePreservesNonReceiptAndRespectsQuietAndDedup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows navigation uses the editor tree")
	}
	p, cfg := setupStaleViewWorkspace(t, "numbered", 60)
	taskDir := p.Task("pending-safe1")
	if err := os.MkdirAll(taskDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte("---\nproject: \"inbox\"\n---\nhello\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "receipt.md"), []byte(workspace.Receipt("review", "zh", "ok")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Title: "safe-task", LastAnswer: "same reply"}); err != nil {
		t.Fatal(err)
	}
	if err := workspace.SyncViews(p, "numbered"); err != nil {
		t.Fatal(err)
	}

	// 1) Unrelated regular file matching task ID must NEVER be touched.
	keepPath := filepath.Join(p.Root, "1-doing", "pending-safe1.md")
	if err := workspace.AtomicWrite(keepPath, []byte("keep me\n"), 0644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-5 * time.Minute)
	if err := os.Chtimes(keepPath, past, past); err != nil {
		t.Fatal(err)
	}

	// 2) Fresh stale receipt inside quiet window must wait.
	freshPath := filepath.Join(p.Root, "1-doing", "safe-task.md")
	if err := workspace.AtomicWrite(freshPath, []byte(workspace.Receipt("running", "zh", "working")+"same reply\n"), 0644); err != nil {
		t.Fatal(err)
	}

	svc := &Service{paths: p}
	tasks, err := workspace.List(p)
	if err != nil {
		t.Fatal(err)
	}
	svc.reconcileStaleViewFiles(cfg, tasks)

	if data, err := os.ReadFile(keepPath); err != nil || string(data) != "keep me\n" {
		t.Fatalf("unrelated file altered or removed: %q %v", data, err)
	}
	if _, err := os.Stat(freshPath); err != nil {
		t.Fatalf("fresh stale file should wait for quiet period: %v", err)
	}

	// Once quiet period elapses, duplicate reply is NOT re-queued and stale file is cleaned up.
	if err := os.Chtimes(freshPath, past, past); err != nil {
		t.Fatal(err)
	}
	svc.reconcileStaleViewFiles(cfg, tasks)
	if _, err := os.Lstat(freshPath); !os.IsNotExist(err) {
		t.Fatalf("stale duplicate file should have been removed after quiet period: %v", err)
	}
	if mailboxPath, queued, err := oldestReply(taskDir); err != nil || mailboxPath != "" || queued != "" {
		t.Fatalf("duplicate reply should not be re-queued: path=%q queued=%q err=%v", mailboxPath, queued, err)
	}
	if data, err := os.ReadFile(keepPath); err != nil || string(data) != "keep me\n" {
		t.Fatalf("unrelated file altered after second pass: %q %v", data, err)
	}
}

func TestReconcileStaleViewFileDisambiguatesDuplicateTitles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows navigation uses the editor tree")
	}
	p, cfg := setupStaleViewWorkspace(t, "numbered", 1)
	for _, spec := range []struct {
		id, session string
	}{
		{"pending-one", "sess-111"},
		{"pending-two", "sess-222"},
	} {
		dir := p.Task(spec.id)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := workspace.AtomicWrite(filepath.Join(dir, "request.md"), []byte("---\nproject: \"inbox\"\n---\ntask\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := workspace.AtomicWrite(filepath.Join(dir, "receipt.md"), []byte(workspace.Receipt("review", "zh", "done")), 0600); err != nil {
			t.Fatal(err)
		}
		if err := workspace.WriteMeta(dir, workspace.Meta{Title: "shared-title", SessionID: spec.session}); err != nil {
			t.Fatal(err)
		}
	}
	if err := workspace.SyncViews(p, "numbered"); err != nil {
		t.Fatal(err)
	}

	// Ambiguous file without task path or session ID hint must be preserved.
	ambiguousPath := filepath.Join(p.Root, "1-doing", "shared-title.md")
	writeAgedStaleFile(t, ambiguousPath, workspace.Receipt("running", "zh", "working")+"hello\n")
	svc := &Service{paths: p}
	tasks, err := workspace.List(p)
	if err != nil {
		t.Fatal(err)
	}
	svc.reconcileStaleViewFiles(cfg, tasks)
	if _, err := os.Stat(ambiguousPath); err != nil {
		t.Fatalf("ambiguous stale file should be preserved, err=%v", err)
	}

	// With a session ID hint, it routes unambiguously to pending-two.
	disambiguated := strings.Join([]string{
		"---",
		`status: "running"`,
		"---",
		"## 结论",
		"",
		"working",
		"",
		"<!-- inbox-session:start -->",
		"会话 ID：`sess-222`",
		"<!-- inbox-session:end -->",
		"",
		"## 你的答复",
		"route to two",
		"",
	}, "\n")
	writeAgedStaleFile(t, ambiguousPath, disambiguated)
	svc.reconcileStaleViewFiles(cfg, tasks)
	if _, err := os.Lstat(ambiguousPath); !os.IsNotExist(err) {
		t.Fatalf("disambiguated stale file should be removed: %v", err)
	}
	if _, queued, err := oldestReply(p.Task("pending-two")); err != nil || queued != "route to two" {
		t.Fatalf("expected reply routed to pending-two, got %q err=%v", queued, err)
	}
	if _, queued, err := oldestReply(p.Task("pending-one")); err != nil || queued != "" {
		t.Fatalf("pending-one should not receive reply, got %q err=%v", queued, err)
	}
}

func TestTickRecoversControlReplyFromStaleViewFileEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows navigation uses the editor tree")
	}
	p, _ := setupStaleViewWorkspace(t, "numbered", 1)
	taskDir := p.Task("pending-e2e")
	if err := os.MkdirAll(taskDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte("---\nproject: \"inbox\"\n---\ntest\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "receipt.md"), []byte(workspace.Receipt("review", "zh", "已完成。")), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Title: "done-task"}); err != nil {
		t.Fatal(err)
	}
	if err := workspace.SyncViews(p, "numbered"); err != nil {
		t.Fatal(err)
	}

	// Save a "later" reply into the stale pre-rename path in 1-doing/.
	stalePath := filepath.Join(p.Root, "1-doing", "pending-e2e.md")
	writeAgedStaleFile(t, stalePath, workspace.Receipt("running", "zh", "处理中")+"later\n")

	if err := Tick(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(stalePath); !os.IsNotExist(err) {
		t.Fatalf("stale view file remained after Tick: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(taskDir, "receipt.md"))
	if err != nil {
		t.Fatal(err)
	}
	if got := workspace.Status(string(data)); got != "later" {
		t.Fatalf("expected task status transitioned to later via recovered reply, got %q", got)
	}
	receiptInfo, err := os.Stat(filepath.Join(taskDir, "receipt.md"))
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(filepath.Join(p.Root, "3-later", "done-task.md")); err != nil || !info.Mode().IsRegular() || !os.SameFile(info, receiptInfo) {
		t.Fatalf("expected hardlink in 3-later/done-task.md, err=%v", err)
	}
}
