package remote

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func setupRemoteWorkspace(t *testing.T) (workspace.Paths, string, settings.Config) {
	t.Helper()
	root := t.TempDir()
	remoteDir := filepath.Join(t.TempDir(), "InboxRemote")
	p := workspace.New(root)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	cfg := settings.Defaults()
	cfg.Language = "en"
	cfg.Remote = settings.Remote{
		Enabled:             true,
		Dir:                 remoteDir,
		SubmitMode:          "checkbox",
		QuietSeconds:        2,
		DoingRefreshSeconds: 30,
		MaxArtifactKB:       1024,
		CacheDays:           7,
	}
	if err := settings.Save(p, cfg); err != nil {
		t.Fatal(err)
	}
	return p, remoteDir, cfg
}

func seedTask(t *testing.T, p workspace.Paths, id, title, status, receipt string) {
	t.Helper()
	taskDir := p.Task(id)
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	meta := workspace.Meta{Title: title, Project: "demo"}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "receipt.md"), []byte(receipt), 0600); err != nil {
		t.Fatal(err)
	}
}

func readQueuedReplies(t *testing.T, taskDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(taskDir, ".run", "reply-inbox"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(taskDir, ".run", "reply-inbox", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, strings.TrimSpace(string(raw)))
	}
	return out
}

func TestSyncMirrorDraftProtectAndCheckboxSubmit(t *testing.T) {
	p, remoteDir, cfg := setupRemoteWorkspace(t)
	origNow := nowFunc
	curTime := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return curTime }
	t.Cleanup(func() { nowFunc = origNow })

	receipt := "---\nstatus: needs-you\nproject: demo\n---\n## Summary\n\nPick option A or B.\n\n## Reply\n"
	seedTask(t, p, "task-1", "pick-option", "needs-you", receipt)

	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	remoteFile := filepath.Join(remoteDir, "action", "pick-option.md")
	raw, err := os.ReadFile(remoteFile)
	if err != nil {
		t.Fatalf("expected mirrored task file: %v", err)
	}
	text := string(raw)
	if !strings.Contains(text, "Pick option A or B.") || !strings.Contains(text, "- [ ] send") || !strings.Contains(text, "- [ ] close") {
		t.Fatalf("unexpected remote mirror:\n%s", text)
	}

	// Unchecked draft must NOT trigger a reply and must NOT be overwritten by a computer update.
	draft := text + "\nHalf-typed mobile draft"
	if err := os.WriteFile(remoteFile, []byte(draft), 0600); err != nil {
		t.Fatal(err)
	}
	updatedLocal := "---\nstatus: needs-you\nproject: demo\n---\n## Summary\n\nPick option A or B (updated).\n\n## Reply\n"
	if err := os.WriteFile(filepath.Join(p.Task("task-1"), "receipt.md"), []byte(updatedLocal), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	if replies := readQueuedReplies(t, p.Task("task-1")); len(replies) != 0 {
		t.Fatalf("unchecked draft should not queue reply, got %v", replies)
	}
	afterDraft, _ := os.ReadFile(remoteFile)
	if !strings.Contains(string(afterDraft), "Half-typed mobile draft") {
		t.Fatalf("computer refresh clobbered mobile draft:\n%s", string(afterDraft))
	}

	// Checking [x] send queues the clean reply text (without control checkboxes).
	sent := strings.Replace(draft, "- [ ] send", "- [x] send", 1)
	if err := os.WriteFile(remoteFile, []byte(sent), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	if replies := readQueuedReplies(t, p.Task("task-1")); len(replies) != 1 || replies[0] != "Half-typed mobile draft" {
		t.Fatalf("queued replies = %v, want [%q]", replies, "Half-typed mobile draft")
	}

	// When computer transitions task to running, remote file moves from action/ to doing/.
	runningReceipt := "---\nstatus: running\nproject: demo\n---\n## Summary\n\nRunning...\n\n## Reply\n"
	if err := os.WriteFile(filepath.Join(p.Task("task-1"), "receipt.md"), []byte(runningReceipt), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(remoteFile); !os.IsNotExist(err) {
		t.Fatalf("expected old action/ mirror removed after moving to doing/")
	}
	if _, err := os.Stat(filepath.Join(remoteDir, "doing", "pick-option.md")); err != nil {
		t.Fatalf("expected doing/ mirror created: %v", err)
	}
}

func TestSyncCloseRemovesRemoteFileAndConflictCopyRecovers(t *testing.T) {
	p, remoteDir, cfg := setupRemoteWorkspace(t)
	receipt := "---\nstatus: review\nproject: demo\n---\n## Summary\n\nAll done.\n\n## Reply\n"
	seedTask(t, p, "task-close", "ship-it", "review", receipt)
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}

	// Simulate an iCloud conflict copy checking [x] close.
	donePath := filepath.Join(remoteDir, "done", "ship-it.md")
	orig, err := os.ReadFile(donePath)
	if err != nil {
		t.Fatal(err)
	}
	conflictPath := filepath.Join(remoteDir, "done", "ship-it 2.md")
	closedCopy := strings.Replace(string(orig), "- [ ] close", "- [x] close", 1)
	if err := os.WriteFile(conflictPath, []byte(closedCopy), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	if replies := readQueuedReplies(t, p.Task("task-close")); len(replies) != 1 || replies[0] != "close" {
		t.Fatalf("conflict copy close queued = %v, want [close]", replies)
	}
	if _, err := os.Stat(conflictPath); !os.IsNotExist(err) {
		t.Fatalf("expected conflict copy cleaned after ingest")
	}

	// Simulate runner closing the task; original remote file must also be removed.
	closedLocal := "---\nstatus: closed\nproject: demo\n---\n## Summary\n\nAll done.\n\n## Reply\n"
	if err := os.WriteFile(filepath.Join(p.Task("task-close"), "receipt.md"), []byte(closedLocal), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(donePath); !os.IsNotExist(err) {
		t.Fatalf("expected closed task removed from remote done/")
	}
}

func TestSyncQuietModeVerbatimOverwrite(t *testing.T) {
	p, remoteDir, cfg := setupRemoteWorkspace(t)
	cfg.Remote.SubmitMode = "quiet"
	cfg.Remote.QuietSeconds = 3
	origNow := nowFunc
	curTime := time.Now().Add(10 * time.Second)
	nowFunc = func() time.Time { return curTime }
	t.Cleanup(func() { nowFunc = origNow })

	receipt := "---\nstatus: review\nproject: demo\n---\n## Summary\n\nLooks good.\n\n## Reply\n"
	seedTask(t, p, "task-q", "quiet-task", "review", receipt)
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	remoteFile := filepath.Join(remoteDir, "done", "quiet-task.md")
	got, err := os.ReadFile(remoteFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != receipt {
		t.Fatalf("quiet mode should mirror receipt verbatim:\ngot:\n%s\nwant:\n%s", string(got), receipt)
	}
	edited := receipt + "\nShip it now\n"
	if err := os.WriteFile(remoteFile, []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	oldMod := curTime.Add(-5 * time.Second)
	_ = os.Chtimes(remoteFile, oldMod, oldMod)
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	if replies := readQueuedReplies(t, p.Task("task-q")); len(replies) != 1 || replies[0] != "Ship it now" {
		t.Fatalf("quiet mode queued = %v, want [Ship it now]", replies)
	}
}

func TestSyncNewDocAnonymousQueueAndCleanLayout(t *testing.T) {
	p, remoteDir, cfg := setupRemoteWorkspace(t)
	origNow := nowFunc
	curTime := time.Now().Add(10 * time.Second)
	nowFunc = func() time.Time { return curTime }
	t.Cleanup(func() { nowFunc = origNow })

	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	// Root stays clean: no duplicate new/ folder, no default pull.md, no raw HTML comments in new.md.
	if _, err := os.Stat(filepath.Join(remoteDir, "new")); !os.IsNotExist(err) {
		t.Fatalf("expected no duplicate new/ folder in remote root")
	}
	if _, err := os.Stat(filepath.Join(remoteDir, "pull.md")); !os.IsNotExist(err) {
		t.Fatalf("expected pull.md to stay opt-in (not created by default)")
	}
	newPath := filepath.Join(remoteDir, "new.md")
	rawNew, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawNew), "<!--") {
		t.Fatalf("expected clean new.md without raw HTML comments, got:\n%s", string(rawNew))
	}
	imgPath := filepath.Join(remoteDir, "shot.png")
	if err := os.WriteFile(imgPath, []byte("fakepngbytes"), 0600); err != nil {
		t.Fatal(err)
	}
	editedNew := strings.Replace(string(rawNew), "- [ ] send", "- [x] send", 1) + "\nSummarize weekly metrics\n\n![shot](shot.png)\n"
	if err := os.WriteFile(newPath, []byte(editedNew), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(p.Queue())
	if err != nil {
		t.Fatal(err)
	}
	var queuedNames []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			queuedNames = append(queuedNames, e.Name())
		}
	}
	if len(queuedNames) != 1 || !strings.HasPrefix(queuedNames[0], "request-") || len(strings.TrimSuffix(strings.TrimPrefix(queuedNames[0], "request-"), ".md")) != 12 {
		t.Fatalf("expected single canonical request-<12hex>.md queue file for auto-naming, got %v", queuedNames)
	}
	resetNew, _ := os.ReadFile(newPath)
	if !strings.Contains(string(resetNew), "- [ ] send") || !strings.Contains(string(resetNew), "> ✓ Received") || !strings.Contains(string(resetNew), "Summarize weekly metrics") {
		t.Fatalf("expected new.md reset with received ack banner, got:\n%s", string(resetNew))
	}
	// A subsequent sync with no new user text must NOT re-queue the ack banner as a new task.
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	entries2, _ := os.ReadDir(p.Queue())
	mdCount2 := 0
	for _, e := range entries2 {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			mdCount2++
		}
	}
	if mdCount2 != 1 {
		t.Fatalf("ack banner in new.md must not re-trigger intake, got %d queued files", mdCount2)
	}
}

func TestSyncArtifactsPullAndTTLEviction(t *testing.T) {
	p, remoteDir, cfg := setupRemoteWorkspace(t)
	origNow := nowFunc
	curTime := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	nowFunc = func() time.Time { return curTime }
	t.Cleanup(func() { nowFunc = origNow })

	// Seed a small artifact, HTML report, PDF deck, project INDEX, and a task progress log.
	artLocal := filepath.Join(p.Root, "projects", "demo", "artifacts", "brief.md")
	if err := workspace.AtomicWrite(artLocal, []byte("# Brief\n\nHello mobile.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	htmlLocal := filepath.Join(p.Root, "projects", "demo", "artifacts", "report.html")
	if err := workspace.AtomicWrite(htmlLocal, []byte("<!doctype html><html><body><h1>Report</h1></body></html>"), 0600); err != nil {
		t.Fatal(err)
	}
	pdfLocal := filepath.Join(p.Root, "projects", "demo", "artifacts", "deck.pdf")
	if err := workspace.AtomicWrite(pdfLocal, []byte("%PDF-1.4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.AtomicWrite(filepath.Join(p.Root, "projects", "INDEX.md"), []byte("# Projects\n"), 0600); err != nil {
		t.Fatal(err)
	}
	receipt := "---\nstatus: review\nproject: demo\n---\n## Summary\n\nSee [brief.md](/projects/demo/artifacts/brief.md), [report.html](/projects/demo/artifacts/report.html), and [deck.pdf](/projects/demo/artifacts/deck.pdf).\n\n## Reply\n"
	seedTask(t, p, "task-art", "art-task", "review", receipt)
	if err := workspace.AtomicWrite(filepath.Join(p.Task("task-art"), ".run", "progress.log"), []byte("step 1 ok\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	// Small .md / .html / .pdf artifacts mirrored to exact matching paths + links rewritten to ../projects/...;
	// project INDEX files are NOT spammed into remote.
	for _, rel := range []string{"brief.md", "report.html", "deck.pdf"} {
		if _, err := os.Stat(filepath.Join(remoteDir, "projects", "demo", "artifacts", rel)); err != nil {
			t.Fatalf("expected active small artifact %s mirrored: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(remoteDir, "projects", "INDEX.md")); !os.IsNotExist(err) {
		t.Fatalf("expected projects/INDEX.md NOT auto-mirrored by default")
	}
	mirroredReceipt, _ := os.ReadFile(filepath.Join(remoteDir, "done", "art-task.md"))
	for _, want := range []string{
		"](../projects/demo/artifacts/brief.md)",
		"](../projects/demo/artifacts/report.html)",
		"](../projects/demo/artifacts/deck.pdf)",
	} {
		if !strings.Contains(string(mirroredReceipt), want) {
			t.Fatalf("expected portable relative link %q in mirrored receipt:\n%s", want, string(mirroredReceipt))
		}
	}

	// Opt-in pull.md: user creates pull.md to pull progress.log (wrapped) and report.html (raw) + reject traversal / config.json.
	pullPath := filepath.Join(remoteDir, "pull.md")
	pullReq := "# Pull to Cloud\n\n- [x] pull\n\ntasks/task-art/progress.log\nprojects/demo/artifacts/report.html\n../outside.txt\nsettings/config.json\n"
	if err := os.WriteFile(pullPath, []byte(pullReq), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	pulledLog := filepath.Join(remoteDir, "tasks", "task-art", "progress.log.md")
	logData, err := os.ReadFile(pulledLog)
	if err != nil {
		t.Fatalf("expected progress.log wrapped as .md: %v", err)
	}
	if !strings.Contains(string(logData), "```text\nstep 1 ok\n```") {
		t.Fatalf("unexpected wrapped log:\n%s", string(logData))
	}
	if _, err := os.Stat(filepath.Join(remoteDir, "projects", "demo", "artifacts", "report.html.md")); !os.IsNotExist(err) {
		t.Fatalf("expected pulled .html to stay raw .html rather than wrapped .html.md")
	}
	pullAfter, _ := os.ReadFile(pullPath)
	if !strings.Contains(string(pullAfter), "[tasks/task-art/progress.log.md](tasks/task-art/progress.log.md)") || !strings.Contains(string(pullAfter), "[projects/demo/artifacts/report.html](projects/demo/artifacts/report.html)") || !strings.Contains(string(pullAfter), "cannot be pulled") {
		t.Fatalf("unexpected pull.md output:\n%s", string(pullAfter))
	}

	// Advance time past cache_days (7d) and close task -> expired cloud cache is evicted, local untouched!
	closedLocal := "---\nstatus: closed\nproject: demo\n---\n## Summary\n\nClosed.\n\n## Reply\n"
	if err := os.WriteFile(filepath.Join(p.Task("task-art"), "receipt.md"), []byte(closedLocal), 0600); err != nil {
		t.Fatal(err)
	}
	curTime = curTime.Add(8 * 24 * time.Hour)
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(remoteDir, "projects", "demo", "artifacts", "brief.md")); !os.IsNotExist(err) {
		t.Fatalf("expected expired cloud artifact cache evicted")
	}
	if _, err := os.Stat(pulledLog); !os.IsNotExist(err) {
		t.Fatalf("expected expired pulled log evicted")
	}
	if _, err := os.Stat(artLocal); err != nil {
		t.Fatalf("local artifact must NEVER be deleted by cloud cache eviction: %v", err)
	}
}

func TestDetectProvidersAndCheckFile(t *testing.T) {
	home := t.TempDir()
	obsidianDir := filepath.Join(home, "Library", "Mobile Documents", "iCloud~md~obsidian", "Documents")
	onedriveDir := filepath.Join(home, "Library", "CloudStorage", "OneDrive-Personal")
	for _, d := range []string{obsidianDir, onedriveDir} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	providers := DetectProviders(home, "darwin")
	if len(providers) != 2 || providers[0].ID != "obsidian-icloud" || providers[1].ID != "onedrive" {
		t.Fatalf("unexpected darwin providers: %+v", providers)
	}

	remoteDir := filepath.Join(t.TempDir(), "InboxRemote")
	checkPath, err := WriteCheckFile(remoteDir, "natural", "zh")
	if err != nil {
		t.Fatal(err)
	}
	if CheckConfirmed(checkPath) {
		t.Fatal("check file should not start confirmed")
	}
	raw, _ := os.ReadFile(checkPath)
	_ = os.WriteFile(checkPath, []byte(strings.Replace(string(raw), "- [ ] confirm", "- [x] confirm", 1)), 0600)
	if !CheckConfirmed(checkPath) {
		t.Fatal("expected check file confirmed after toggling checkbox")
	}
	RemoveCheckFile(checkPath)
	if _, err := os.Stat(checkPath); !os.IsNotExist(err) {
		t.Fatal("expected check file removed")
	}
}

func TestPushNotificationsAndObsidianPluginSync(t *testing.T) {
	var gotPath, gotTitle, gotClick, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotTitle = r.Header.Get("Title")
		gotClick = r.Header.Get("Click")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	link := BuildObsidianDeepLink("/tmp/InboxRemote", "action/quick-greeting.md")
	if link != "obsidian://open?vault=InboxRemote&file=action%2Fquick-greeting" {
		t.Fatalf("unexpected obsidian deep link: %q", link)
	}
	payload := PushPayload{
		Event: "task_ready", Title: "Inbox · 已完成", Body: "quick-greeting", DeepLink: link,
	}
	if err := SendPush(context.Background(), srv.URL+"/bark-key", payload); err != nil {
		t.Fatalf("SendPush failed: %v", err)
	}
	if gotPath != "/bark-key" || !strings.Contains(gotBody, "quick-greeting") || !strings.Contains(gotBody, link) {
		t.Fatalf("unexpected push request: path=%q title=%q click=%q body=%q", gotPath, gotTitle, gotClick, gotBody)
	}

	// Verify auto-mirror of installed workspace Obsidian plugin into remote vault.
	p, remoteDir, cfg := setupRemoteWorkspace(t)
	srcPlugin := filepath.Join(p.Root, ".obsidian", "plugins", "inbox-agents")
	if err := os.MkdirAll(srcPlugin, 0700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"main.js":       "// mobile+desktop bundle",
		"manifest.json": `{"id":"inbox-agents","isDesktopOnly":false}`,
		"styles.css":    ".inbox-mobile-bar{}",
	} {
		if err := os.WriteFile(filepath.Join(srcPlugin, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(remoteDir, ".obsidian"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteDir, ".obsidian", "community-plugins.json"), []byte("[\"other-plugin\"]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Sync(context.Background(), p, cfg); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(remoteDir, ".obsidian", "plugins", "inbox-agents", "main.js")); err != nil || string(raw) != "// mobile+desktop bundle" {
		t.Fatalf("expected plugin main.js mirrored into remote vault: err=%v raw=%q", err, string(raw))
	}
	var enabled []string
	rawEnabled, err := os.ReadFile(filepath.Join(remoteDir, ".obsidian", "community-plugins.json"))
	if err != nil || json.Unmarshal(rawEnabled, &enabled) != nil {
		t.Fatalf("failed reading remote community-plugins.json: err=%v raw=%q", err, string(rawEnabled))
	}
	if len(enabled) != 2 || enabled[0] != "other-plugin" || enabled[1] != "inbox-agents" {
		t.Fatalf("expected existing plugins preserved and inbox-agents added, got %v", enabled)
	}
	rawApp, err := os.ReadFile(filepath.Join(remoteDir, ".obsidian", "app.json"))
	if err != nil || !strings.Contains(string(rawApp), `"showUnsupportedFiles": true`) {
		t.Fatalf("expected showUnsupportedFiles enabled in remote app.json, got %q (err=%v)", string(rawApp), err)
	}
}
