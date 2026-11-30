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

func TestConfiguredMacNotifierUsesArgumentVector(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS notifier")
	}
	root := t.TempDir()
	command := filepath.Join(root, "notifier")
	if err := os.WriteFile(command, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	var gotName string
	var gotArgs []string
	prevRun := runNoticeCommand
	runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
		if name == "osascript" {
			t.Fatalf("unexpected fallback to osascript: %v", args)
		}
		gotName = name
		gotArgs = append([]string(nil), args...)
		return nil
	}
	t.Cleanup(func() { runNoticeCommand = prevRun })

	cfg := settings.Defaults()
	cfg.NotificationCommand = command
	if err := Send(context.Background(), cfg, root, "task-1", "review"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(gotArgs, "\n") + "\n"
	if gotName != command || !strings.Contains(joined, "-title\nInbox\n") || !strings.Contains(joined, "-message\ntask-1\n") || !strings.Contains(joined, "-open\nfile://"+filepath.Join(workspace.New(root).Task("task-1"), "receipt.md")) {
		t.Fatalf("notifier did not receive safe args: %s %q", gotName, joined)
	}
}

func TestResolveSoundDirectory(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "tone.wav"), []byte("audio"), 0600)
	os.WriteFile(filepath.Join(root, "readme.txt"), []byte("not audio"), 0600)
	got, err := resolveSound(root)
	if err != nil || got != filepath.Join(root, "tone.wav") {
		t.Fatalf("%s %v", got, err)
	}
	empty := t.TempDir()
	if _, err := resolveSound(empty); err == nil {
		t.Fatal("accepted an empty sound directory")
	}
}

func TestSendUsesTaskTitleAndNamedViewTarget(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS notifier")
	}
	root := t.TempDir()
	command := filepath.Join(root, "notifier")
	if err := os.WriteFile(command, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p := workspace.New(root)
	taskDir := p.Task("pending-abc123")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	receipt := filepath.Join(taskDir, "receipt.md")
	if err := os.WriteFile(receipt, []byte("---\nstatus: review\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Title: "fix-orders-api"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "done"), 0700); err != nil {
		t.Fatal(err)
	}
	namedView := filepath.Join(root, "done", "fix-orders-api.md")
	if err := os.Symlink(filepath.Join("..", ".inbox", "tasks", "pending-abc123", "receipt.md"), namedView); err != nil {
		t.Fatal(err)
	}

	var gotArgs []string
	prevRun := runNoticeCommand
	runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
		gotArgs = append([]string(nil), args...)
		return nil
	}
	t.Cleanup(func() { runNoticeCommand = prevRun })

	cfg := settings.Defaults()
	cfg.Editor = "vscode"
	cfg.NotificationCommand = command
	if err := Send(context.Background(), cfg, root, "pending-abc123", "review"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(gotArgs, "\n") + "\n"
	if !strings.Contains(joined, "-message\nfix-orders-api\n") {
		t.Fatalf("notification did not use task title: %q", joined)
	}
	if !strings.Contains(joined, "-open\nvscode://file"+filepath.ToSlash(namedView)+"\n") {
		t.Fatalf("notification did not open named view link: %q", joined)
	}

	// Verify numbered view style resolves 2-done/<title>.md.
	if err := workspace.SyncViews(p, "numbered"); err != nil {
		t.Fatal(err)
	}
	cfg.ViewStyle = "numbered"
	gotArgs = nil
	if err := Send(context.Background(), cfg, root, "pending-abc123", "review"); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(gotArgs, "\n") + "\n"
	numberedView := filepath.Join(root, "2-done", "fix-orders-api.md")
	if !strings.Contains(joined, "-open\nvscode://file"+filepath.ToSlash(numberedView)+"\n") {
		t.Fatalf("notification did not open numbered view link: %q", joined)
	}
}

func TestFaultUsesErrorSoundAndSubtleStatesAreSoundOnly(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS sound playback")
	}
	root := t.TempDir()
	soundsDir := filepath.Join(root, "settings", "sounds")
	if err := os.MkdirAll(soundsDir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"error.wav", "needs-you.wav", "started.wav", "later.wav", "closed.wav"} {
		if err := os.WriteFile(filepath.Join(soundsDir, name), []byte("RIFF"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	command := filepath.Join(root, "notifier")
	if err := os.WriteFile(command, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	taskDir := workspace.New(root).Task("task-fault")
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "receipt.md"), []byte("---\nstatus: needs-you\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WriteMeta(taskDir, workspace.Meta{Fault: "process crashed"}); err != nil {
		t.Fatal(err)
	}

	var noticeCalls int
	var played []string
	prevRun := runNoticeCommand
	prevPlay := runPlaySound
	runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
		noticeCalls++
		return nil
	}
	runPlaySound = func(ctx context.Context, path string) error {
		played = append(played, filepath.Base(path))
		return nil
	}
	t.Cleanup(func() {
		runNoticeCommand = prevRun
		runPlaySound = prevPlay
	})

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

	// Fault task should show banner AND prefer "error" sound over "needs-you".
	if err := Send(context.Background(), cfg, root, "task-fault", "needs-you"); err != nil {
		t.Fatal(err)
	}
	if noticeCalls != 1 || len(played) != 1 || played[0] != "error.wav" {
		t.Fatalf("fault notice mismatch: calls=%d played=%v", noticeCalls, played)
	}

	// Sound-only states should play their configured audio without showing a banner.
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

	// Unconfigured subtle states must stay silent (no fallback to "default").
	delete(cfg.NotificationSound, "running")
	played = nil
	if err := Send(context.Background(), cfg, root, "task-fault", "running"); err != nil {
		t.Fatal(err)
	}
	if len(played) != 0 {
		t.Fatalf("unconfigured running played sound: %v", played)
	}
}

func TestCustomSoundStartsConcurrentlyWithBanner(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS sound playback")
	}
	root := t.TempDir()
	soundsDir := filepath.Join(root, "settings", "sounds")
	if err := os.MkdirAll(soundsDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(soundsDir, "done.wav"), []byte("RIFF"), 0600); err != nil {
		t.Fatal(err)
	}
	command := filepath.Join(root, "notifier")
	if err := os.WriteFile(command, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}

	soundStarted := make(chan struct{})
	prevRun := runNoticeCommand
	prevPlay := runPlaySound
	runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
		// Block until sound playback has started; sequential execution would time out.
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
	t.Cleanup(func() {
		runNoticeCommand = prevRun
		runPlaySound = prevPlay
	})

	cfg := settings.Defaults()
	cfg.NotificationCommand = command
	cfg.NotificationSound = map[string]string{"review": "settings/sounds/done.wav"}
	if err := Send(context.Background(), cfg, root, "task-sync", "review"); err != nil {
		t.Fatalf("expected sound to run concurrently with banner: %v", err)
	}
}

func TestStatusLabelLocalizedIncludingFault(t *testing.T) {
	if got := statusLabel("en", "needs-you", false); got != "Decision needed" {
		t.Fatalf("en needs-you = %q", got)
	}
	if got := statusLabel("zh", "needs-you", false); got != "要你拍板" {
		t.Fatalf("zh needs-you = %q", got)
	}
	if got := statusLabel("en", "needs-you", true); got != "System fault" {
		t.Fatalf("en fault = %q, want System fault", got)
	}
	if got := statusLabel("zh", "needs-you", true); got != "系统故障" {
		t.Fatalf("zh fault = %q, want 系统故障", got)
	}
}

func TestDarwinAutoDetectsTerminalNotifierFromPathAndDefaults(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS notifier")
	}
	root := t.TempDir()
	pathNotifier := filepath.Join(root, "path-terminal-notifier")
	brewNotifier := filepath.Join(root, "brew-terminal-notifier")
	for _, p := range []string{pathNotifier, brewNotifier} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}

	var gotName string
	var gotArgs []string
	prevRun := runNoticeCommand
	prevLook := lookPath
	prevDefaults := defaultMacNotifiers
	runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
		gotName = name
		gotArgs = append([]string(nil), args...)
		return nil
	}
	t.Cleanup(func() {
		runNoticeCommand = prevRun
		lookPath = prevLook
		defaultMacNotifiers = prevDefaults
	})

	// 1. Prefer terminal-notifier found on PATH.
	lookPath = func(file string) (string, error) {
		if file == "terminal-notifier" {
			return pathNotifier, nil
		}
		return "", exec.ErrNotFound
	}
	defaultMacNotifiers = []string{brewNotifier}

	cfg := settings.Defaults()
	cfg.NotificationCommand = ""
	if err := Send(context.Background(), cfg, root, "task-path", "review"); err != nil {
		t.Fatal(err)
	}
	if gotName != pathNotifier || !strings.Contains(strings.Join(gotArgs, "\n"), "-message\ntask-path") {
		t.Fatalf("expected PATH terminal-notifier, got %q args=%v", gotName, gotArgs)
	}

	// 2. Fall back to standard Homebrew path when PATH is minimal (e.g. LaunchAgent).
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	gotName = ""
	gotArgs = nil
	if err := Send(context.Background(), cfg, root, "task-brew", "review"); err != nil {
		t.Fatal(err)
	}
	if gotName != brewNotifier || !strings.Contains(strings.Join(gotArgs, "\n"), "-message\ntask-brew") {
		t.Fatalf("expected Homebrew terminal-notifier fallback, got %q args=%v", gotName, gotArgs)
	}
}

func TestDarwinSkipsBannerWithoutOsascriptWhenNotifierMissing(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS notifier")
	}
	root := t.TempDir()
	soundsDir := filepath.Join(root, "settings", "sounds")
	if err := os.MkdirAll(soundsDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(soundsDir, "done.wav"), []byte("RIFF"), 0600); err != nil {
		t.Fatal(err)
	}

	var played []string
	prevRun := runNoticeCommand
	prevPlay := runPlaySound
	prevLook := lookPath
	prevDefaults := defaultMacNotifiers
	runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
		t.Fatalf("unexpected notification command invoked when terminal-notifier is absent: %s %v", name, args)
		return nil
	}
	runPlaySound = func(ctx context.Context, path string) error {
		played = append(played, filepath.Base(path))
		return nil
	}
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	defaultMacNotifiers = nil
	t.Cleanup(func() {
		runNoticeCommand = prevRun
		runPlaySound = prevPlay
		lookPath = prevLook
		defaultMacNotifiers = prevDefaults
	})

	cfg := settings.Defaults()
	cfg.NotificationCommand = ""
	cfg.NotificationSound = map[string]string{"review": "settings/sounds/done.wav"}
	if err := Send(context.Background(), cfg, root, "task-silent", "review"); err != nil {
		t.Fatalf("expected nil when terminal-notifier is absent, got %v", err)
	}
	if len(played) != 1 || played[0] != "done.wav" {
		t.Fatalf("expected custom sound to still play without banner, got %v", played)
	}
}

func TestDarwinExplicitNotifierMissingOrFailingNeverFallsBackToOsascript(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS notifier")
	}
	root := t.TempDir()
	existing := filepath.Join(root, "terminal-notifier")
	if err := os.WriteFile(existing, []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}

	var calls []string
	prevRun := runNoticeCommand
	prevLook := lookPath
	prevDefaults := defaultMacNotifiers
	runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
		calls = append(calls, name)
		return errors.New("boom")
	}
	lookPath = func(string) (string, error) { return existing, nil }
	defaultMacNotifiers = []string{existing}
	t.Cleanup(func() {
		runNoticeCommand = prevRun
		lookPath = prevLook
		defaultMacNotifiers = prevDefaults
	})

	// 1. Missing explicit notification_command returns an error without running anything.
	cfg := settings.Defaults()
	cfg.NotificationCommand = filepath.Join(root, "missing-notifier")
	err := Send(context.Background(), cfg, root, "task-missing", "review")
	if err == nil || !strings.Contains(err.Error(), "notification command unavailable") {
		t.Fatalf("expected missing notification_command error, got %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("expected zero command invocations for missing explicit notifier, got %v", calls)
	}

	// 2. Failing notifier returns error and never falls back to osascript.
	cfg.NotificationCommand = existing
	err = Send(context.Background(), cfg, root, "task-fail", "review")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected wrapped notifier error, got %v", err)
	}
	if len(calls) != 1 || calls[0] != existing {
		t.Fatalf("expected exactly one invocation of %q without osascript fallback, got %v", existing, calls)
	}
}
