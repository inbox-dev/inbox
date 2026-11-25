package notice

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func TestPlatformNotificationsUseDataArguments(t *testing.T) {
	for _, goos := range []string{"darwin", "linux", "windows"} {
		c, err := Build(goos, "zh", "task-1", "needs-you", "Glass")
		if err != nil || c.Name == "" {
			t.Fatal(c, err)
		}
		if goos == "windows" && !strings.Contains(strings.Join(c.Env, " "), "task-1") {
			t.Fatal(c)
		}
		if goos == "darwin" && strings.Contains(c.Args[1], "task-1") {
			t.Fatal("interpolated data in script")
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
	if gotName != command || !strings.Contains(joined, "-title\nInbox\n") || !strings.Contains(joined, "-message\ntask-1\n") || !strings.Contains(joined, "-open\nfile://"+filepath.Join(root, "tasks", "task-1", "receipt.md")) {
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
	taskDir := filepath.Join(root, "tasks", "pending-abc123")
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
	if err := os.Symlink(filepath.Join("..", "tasks", "pending-abc123", "receipt.md"), namedView); err != nil {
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

	// Verify numbered view style resolves 3-done/<title>.md.
	p := workspace.New(root)
	if err := workspace.SyncViews(p, "numbered"); err != nil {
		t.Fatal(err)
	}
	cfg.ViewStyle = "numbered"
	gotArgs = nil
	if err := Send(context.Background(), cfg, root, "pending-abc123", "review"); err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(gotArgs, "\n") + "\n"
	numberedView := filepath.Join(root, "3-done", "fix-orders-api.md")
	if !strings.Contains(joined, "-open\nvscode://file"+filepath.ToSlash(numberedView)+"\n") {
		t.Fatalf("notification did not open numbered view link: %q", joined)
	}
}
