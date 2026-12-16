package notice

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func setupDarwinNoticeHooks(t *testing.T) {
	t.Helper()
	prevGOOS, prevRun, prevPlay, prevLook, prevDefaults := currentGOOS, runNoticeCommand, runPlaySound, lookPath, defaultMacNotifiers
	currentGOOS = "darwin"
	t.Cleanup(func() {
		currentGOOS = prevGOOS
		runNoticeCommand = prevRun
		runPlaySound = prevPlay
		lookPath = prevLook
		defaultMacNotifiers = prevDefaults
	})
}

func writeFakeExec(t *testing.T, path string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPlatformNotificationsUseDataArguments(t *testing.T) {
	c, err := Build("darwin", "zh", "task-1", "needs-you", "Glass")
	if err != nil || c.Name != "" {
		t.Fatalf("darwin Build must not return osascript command, got %+v err=%v", c, err)
	}
	for _, goos := range []string{"linux", "windows"} {
		c, err := Build(goos, "zh", "task-1", "needs-you", "Glass")
		if err != nil || c.Name == "" {
			t.Fatal(c, err)
		}
		if goos == "windows" && !strings.Contains(strings.Join(c.Env, " "), "task-1") {
			t.Fatal(c)
		}
	}
}

func TestResolveSoundDirectoryAndStatusLabels(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "tone.wav"), []byte("audio"), 0600)
	_ = os.WriteFile(filepath.Join(root, "readme.txt"), []byte("not audio"), 0600)
	if got, err := resolveSound(root); err != nil || got != filepath.Join(root, "tone.wav") {
		t.Fatalf("%s %v", got, err)
	}
	if _, err := resolveSound(t.TempDir()); err == nil {
		t.Fatal("accepted an empty sound directory")
	}
	for _, tc := range []struct {
		lang, status string
		fault        bool
		want         string
	}{
		{"en", "needs-you", false, "Needs you"},
		{"zh", "needs-you", false, "待你决定"},
		{"en", "needs-you", true, "Task failed"},
		{"zh", "needs-you", true, "执行异常"},
	} {
		if got := statusLabel(tc.lang, tc.status, tc.fault); got != tc.want {
			t.Fatalf("statusLabel(%q,%q,%v) = %q, want %q", tc.lang, tc.status, tc.fault, got, tc.want)
		}
	}
}

func TestDarwinNotifierArgsAndViewTargets(t *testing.T) {
	setupDarwinNoticeHooks(t)
	root := t.TempDir()
	command := writeFakeExec(t, filepath.Join(root, "notifier"))

	var gotName string
	var gotArgs []string
	runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
		if name == "osascript" {
			t.Fatalf("unexpected fallback to osascript: %v", args)
		}
		gotName = name
		gotArgs = append([]string(nil), args...)
		return nil
	}

	// 1. Default editor uses portable file:// URI and safe argument vector.
	cfg := settings.Defaults()
	cfg.NotificationSound = nil
	cfg.NotificationCommand = command
	if err := Send(context.Background(), cfg, root, "task-1", "review"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(gotArgs, "\n") + "\n"
	wantURI := "file://" + filepath.ToSlash(filepath.Join(workspace.New(root).Task("task-1"), "receipt.md"))
	if gotName != command || !strings.Contains(joined, "-title\nInbox\n") || !strings.Contains(joined, "-message\ntask-1\n") || !strings.Contains(joined, "-open\n"+wantURI) {
		t.Fatalf("notifier did not receive safe args: %s %q", gotName, joined)
	}

	if runtime.GOOS == "windows" {
		return
	}
	// 2. Named and numbered view targets resolve task title + editor URI.
	p := workspace.New(root)
	taskDir := p.Task("pending-abc123")
	_ = os.MkdirAll(filepath.Join(taskDir, ".run"), 0700)
	_ = os.WriteFile(filepath.Join(taskDir, "receipt.md"), []byte("---\nstatus: review\n---\n"), 0600)
	_ = workspace.WriteMeta(taskDir, workspace.Meta{Title: "fix-orders-api"})
	_ = os.MkdirAll(filepath.Join(root, "done"), 0700)
	namedView := filepath.Join(root, "done", "fix-orders-api.md")
	if err := os.Symlink(filepath.Join("..", ".inbox", "tasks", "pending-abc123", "receipt.md"), namedView); err != nil {
		t.Fatal(err)
	}

	cfg.Editor = "vscode"
	if err := Send(context.Background(), cfg, root, "pending-abc123", "review"); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(gotArgs, "\n") + "\n"
	if !strings.Contains(joined, "-message\nfix-orders-api\n") || !strings.Contains(joined, "-open\nvscode://file"+filepath.ToSlash(namedView)+"\n") {
		t.Fatalf("named view target mismatch: %q", joined)
	}

	if err := workspace.SyncViews(p, "numbered"); err != nil {
		t.Fatal(err)
	}
	cfg.ViewStyle = "numbered"
	if err := Send(context.Background(), cfg, root, "pending-abc123", "review"); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(gotArgs, "\n") + "\n"
	numberedView := filepath.Join(root, "2-done", "fix-orders-api.md")
	if !strings.Contains(joined, "-open\nvscode://file"+filepath.ToSlash(numberedView)+"\n") {
		t.Fatalf("numbered view target mismatch: %q", joined)
	}
}

func TestDarwinSoundRoutingAndConcurrency(t *testing.T) {
	setupDarwinNoticeHooks(t)
	root := t.TempDir()
	soundsDir := filepath.Join(root, "settings", "sounds")
	_ = os.MkdirAll(soundsDir, 0700)
	for _, name := range []string{"error.wav", "needs-you.wav", "started.wav", "later.wav", "closed.wav", "done.wav"} {
		_ = os.WriteFile(filepath.Join(soundsDir, name), []byte("RIFF"), 0600)
	}
	command := writeFakeExec(t, filepath.Join(root, "notifier"))
	taskDir := workspace.New(root).Task("task-fault")
	_ = os.MkdirAll(filepath.Join(taskDir, ".run"), 0700)
	_ = os.WriteFile(filepath.Join(taskDir, "receipt.md"), []byte("---\nstatus: needs-you\n---\n"), 0600)
	_ = workspace.WriteMeta(taskDir, workspace.Meta{Fault: "process crashed"})

	var noticeCalls int
	var played []string
	runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
		noticeCalls++
		return nil
	}
	runPlaySound = func(ctx context.Context, path string) error {
		played = append(played, filepath.Base(path))
		return nil
	}

	cfg := settings.Defaults()
	cfg.NotificationCommand = command
	cfg.NotificationSound = map[string]string{
		"needs-you": "settings/sounds/needs-you.wav",
		"error":     "settings/sounds/error.wav",
		"running":   "settings/sounds/started.wav",
		"later":     "settings/sounds/later.wav",
		"closed":    "settings/sounds/closed.wav",
		"default":   "settings/sounds/needs-you.wav",
	}

	// Fault task shows banner and prefers "error" sound over "needs-you".
	if err := Send(context.Background(), cfg, root, "task-fault", "needs-you"); err != nil {
		t.Fatal(err)
	}
	if noticeCalls != 1 || len(played) != 1 || played[0] != "error.wav" {
		t.Fatalf("fault notice mismatch: calls=%d played=%v", noticeCalls, played)
	}

	// Sound-only states play audio without showing a banner; unconfigured subtle states stay silent.
	for _, tc := range []struct{ status, want string }{
		{"running", "started.wav"},
		{"later", "later.wav"},
		{"closed", "closed.wav"},
	} {
		played = nil
		before := noticeCalls
		if err := Send(context.Background(), cfg, root, "task-fault", tc.status); err != nil {
			t.Fatalf("%s failed: %v", tc.status, err)
		}
		if noticeCalls != before || len(played) != 1 || played[0] != tc.want {
			t.Fatalf("%s mismatch: noticeDelta=%d played=%v", tc.status, noticeCalls-before, played)
		}
	}
	delete(cfg.NotificationSound, "running")
	played = nil
	if err := Send(context.Background(), cfg, root, "task-fault", "running"); err != nil || len(played) != 0 {
		t.Fatalf("unconfigured running should stay silent: err=%v played=%v", err, played)
	}

	// Custom sound starts concurrently with banner (sequential execution would time out).
	soundStarted := make(chan struct{})
	runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
		select {
		case <-soundStarted:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	runPlaySound = func(ctx context.Context, path string) error {
		close(soundStarted)
		return nil
	}
	cfg.NotificationSound = map[string]string{"review": "settings/sounds/done.wav"}
	if err := Send(context.Background(), cfg, root, "task-sync", "review"); err != nil {
		t.Fatalf("expected sound to run concurrently with banner: %v", err)
	}
}

func TestDarwinNotifierDiscoveryAndNoOsascriptFallback(t *testing.T) {
	setupDarwinNoticeHooks(t)
	root := t.TempDir()
	pathNotifier := writeFakeExec(t, filepath.Join(root, "path-terminal-notifier"))
	brewNotifier := writeFakeExec(t, filepath.Join(root, "brew-terminal-notifier"))
	soundsDir := filepath.Join(root, "settings", "sounds")
	_ = os.MkdirAll(soundsDir, 0700)
	_ = os.WriteFile(filepath.Join(soundsDir, "done.wav"), []byte("RIFF"), 0600)

	var calls []string
	var played []string
	var runErr error
	runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
		calls = append(calls, name)
		return runErr
	}
	runPlaySound = func(ctx context.Context, path string) error {
		played = append(played, filepath.Base(path))
		return nil
	}

	// 1. Prefer PATH terminal-notifier, then fall back to Homebrew default path.
	lookPath = func(file string) (string, error) {
		if file == "terminal-notifier" {
			return pathNotifier, nil
		}
		return "", exec.ErrNotFound
	}
	defaultMacNotifiers = []string{brewNotifier}
	cfg := settings.Defaults()
	cfg.NotificationSound = nil
	if err := Send(context.Background(), cfg, root, "task-path", "review"); err != nil || len(calls) != 1 || calls[0] != pathNotifier {
		t.Fatalf("expected PATH notifier, err=%v calls=%v", err, calls)
	}

	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	calls = nil
	if err := Send(context.Background(), cfg, root, "task-brew", "review"); err != nil || len(calls) != 1 || calls[0] != brewNotifier {
		t.Fatalf("expected Homebrew fallback notifier, err=%v calls=%v", err, calls)
	}

	// 2. When absent everywhere, skip banner without osascript while still playing custom sound.
	defaultMacNotifiers = nil
	calls = nil
	cfg.NotificationSound = map[string]string{"review": "settings/sounds/done.wav"}
	if err := Send(context.Background(), cfg, root, "task-silent", "review"); err != nil || len(calls) != 0 || len(played) != 1 || played[0] != "done.wav" {
		t.Fatalf("missing notifier should skip banner and keep sound: err=%v calls=%v played=%v", err, calls, played)
	}

	// 3. Explicit missing or failing notifier returns error and never falls back to osascript.
	lookPath = func(string) (string, error) { return pathNotifier, nil }
	defaultMacNotifiers = []string{pathNotifier}
	cfg.NotificationSound = nil
	cfg.NotificationCommand = filepath.Join(root, "missing-notifier")
	if err := Send(context.Background(), cfg, root, "task-missing", "review"); err == nil || !strings.Contains(err.Error(), "notification command unavailable") || len(calls) != 0 {
		t.Fatalf("missing explicit notifier mismatch: err=%v calls=%v", err, calls)
	}

	runErr = errors.New("boom")
	cfg.NotificationCommand = pathNotifier
	if err := Send(context.Background(), cfg, root, "task-fail", "review"); err == nil || !strings.Contains(err.Error(), "boom") || len(calls) != 1 || calls[0] != pathNotifier {
		t.Fatalf("failing explicit notifier mismatch: err=%v calls=%v", err, calls)
	}
}
