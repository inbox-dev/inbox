package notice

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func statusLabel(language, status string, fault bool) string {
	if fault {
		return i18n.T(language, "notice.status.fault")
	}
	switch status {
	case "needs-you":
		return i18n.T(language, "notice.status.needs_you")
	case "your-todo":
		return i18n.T(language, "notice.status.your_todo")
	case "review":
		return i18n.T(language, "notice.status.review")
	default:
		return ""
	}
}

type noticeOptions struct {
	brand, display, sound, target, editor string
	budget                                time.Duration
	fault                                 bool
}

func editorOpen(editor, target string) (string, string) {
	fileURI := (&url.URL{Scheme: "file", Path: filepath.ToSlash(target)}).String()
	switch editor {
	case "", "auto":
		return "-open", fileURI
	case "vscode", "cursor":
		return "-open", (&url.URL{Scheme: editor, Host: "file", Path: filepath.ToSlash(target)}).String()
	case "obsidian":
		return "-open", "obsidian://open?path=" + url.QueryEscape(target)
	case "terminal":
		return "-execute", "open -a 'Terminal' " + shellQuote(target)
	default:
		return "-execute", "open -a " + shellQuote(editor) + " " + shellQuote(target)
	}
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

type Command struct {
	Name string
	Args []string
	Env  []string
}

func Build(goos, language, id, status, sound string, brand ...string) (Command, error) {
	title := "Inbox"
	if len(brand) > 0 {
		title = brand[0]
	}
	label := statusLabel(language, status, false)
	if label == "" {
		return Command{}, nil
	}
	message := id + " · " + label
	switch goos {
	case "darwin":
		// macOS banners must use terminal-notifier / notification_command rather than
		// osascript, which Notification Center attributes to Script Editor.app.
		return Command{}, nil
	case "linux":
		return Command{"notify-send", []string{"--app-name=" + title, title, message}, nil}, nil
	case "windows":
		script := `Add-Type -AssemblyName System.Windows.Forms; $n=New-Object System.Windows.Forms.NotifyIcon; $n.Icon=[System.Drawing.SystemIcons]::Information; $n.Visible=$true; $n.ShowBalloonTip(3000,'Inbox',$env:INBOX_NOTICE,[System.Windows.Forms.ToolTipIcon]::Info); Start-Sleep -Seconds 3; $n.Dispose()`
		if title == "box" {
			script = strings.Replace(script, "'Inbox'", "'box'", 1)
		}
		return Command{"powershell", []string{"-NoProfile", "-NonInteractive", "-Command", script}, []string{"INBOX_NOTICE=" + message}}, nil
	default:
		return Command{}, fmt.Errorf("notifications unavailable on %s", goos)
	}
}

var currentGOOS = runtime.GOOS

var runNoticeCommand = func(ctx context.Context, name string, args, env []string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(env) > 0 {
		cmd.Env = append(os.Environ(), env...)
	}
	return cmd.Run()
}

var runPlaySound = func(ctx context.Context, path string) error {
	return exec.CommandContext(ctx, "/usr/bin/afplay", path).Run()
}

var lookPath = exec.LookPath

var defaultMacNotifiers = []string{
	"/opt/homebrew/bin/terminal-notifier",
	"/usr/local/bin/terminal-notifier",
}

var macNotifierMissingOnce sync.Once

func isExecutableFile(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0
}

// ResolveMacNotifier returns an executable desktop notifier path on macOS.
// When configured is non-empty, only that explicit path is validated.
// When configured is empty, terminal-notifier is auto-detected from PATH and
// standard Homebrew bin directories so LaunchAgent processes with a minimal
// PATH still locate it without falling back to osascript / Script Editor.
func ResolveMacNotifier(configured string) (string, bool) {
	if configured != "" {
		if isExecutableFile(configured) {
			return configured, true
		}
		return "", false
	}
	if found, err := lookPath("terminal-notifier"); err == nil && isExecutableFile(found) {
		return found, true
	}
	for _, candidate := range defaultMacNotifiers {
		if isExecutableFile(candidate) {
			return candidate, true
		}
	}
	return "", false
}

func resolveNoticeTask(root, viewStyle, id, status string) (display, target string, fault bool) {
	display = id
	p := workspace.New(root)
	meta, err := workspace.ReadMeta(p.Task(id))
	if err == nil {
		fault = meta.Fault != ""
		if workspace.SafeID(meta.Title) {
			display = meta.Title
		}
	}
	target = workspace.ViewTarget(p, viewStyle, id, status, meta)
	return display, target, fault
}

func Send(ctx context.Context, cfg settings.Config, root, id, status string) error {
	if !cfg.Notifications {
		return nil
	}
	if status == "running" || status == "later" || status == "closed" {
		sound, selected := cfg.NotificationSound[status]
		if !selected || !strings.HasPrefix(sound, "settings/sounds/") {
			return nil
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return playSound(ctx, filepath.Join(root, filepath.FromSlash(sound)))
	}
	display, target, fault := resolveNoticeTask(root, cfg.ViewStyle, id, status)
	var sound string
	var selected bool
	if fault {
		sound, selected = cfg.NotificationSound["error"]
	}
	if !selected {
		sound, selected = cfg.NotificationSound[status]
	}
	if !selected {
		sound = cfg.NotificationSound["default"]
	}
	budget := 5 * time.Second
	if currentGOOS == "windows" {
		// PowerShell startup + System.Windows.Forms balloon tip disposal needs extra headroom.
		budget = 8 * time.Second
	}
	options := noticeOptions{
		brand: "Inbox", display: display, sound: sound,
		editor: cfg.Editor,
		target: target, budget: budget,
		fault: fault,
	}
	sound = options.sound
	soundFile := ""
	if strings.HasPrefix(sound, "settings/sounds/") {
		soundFile = filepath.Join(root, filepath.FromSlash(sound))
		sound = ""
	}
	label := statusLabel(cfg.Language, status, options.fault)
	if label == "" {
		return nil
	}
	var c Command
	if currentGOOS != "darwin" {
		var err error
		c, err = Build(currentGOOS, cfg.Language, options.display, status, sound, options.brand)
		if err != nil || c.Name == "" {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, options.budget)
	defer cancel()

	// Start custom audio concurrently with the visual banner on macOS so the sound
	// plays in sync with the notification instead of trailing behind process exit.
	var soundErrCh chan error
	if soundFile != "" && currentGOOS == "darwin" {
		soundErrCh = make(chan error, 1)
		go func() {
			soundErrCh <- playSound(ctx, soundFile)
		}()
	}

	waitSound := func(noticeErr error) error {
		var soundErr error
		if soundErrCh != nil {
			soundErr = <-soundErrCh
		}
		if noticeErr != nil {
			return noticeErr
		}
		return soundErr
	}

	if currentGOOS == "darwin" {
		command, ok := ResolveMacNotifier(cfg.NotificationCommand)
		if !ok {
			if cfg.NotificationCommand != "" {
				return waitSound(fmt.Errorf("notification command unavailable: %s", cfg.NotificationCommand))
			}
			macNotifierMissingOnce.Do(func() {
				slog.Info("macOS desktop banners skipped: terminal-notifier not found; install with 'brew install terminal-notifier' or set notification_command")
			})
			slog.Debug("notification banner skipped", "task", id, "status", status, "reason", "terminal-notifier not found")
			return waitSound(nil)
		}
		openFlag, openTarget := editorOpen(options.editor, options.target)
		args := []string{"-title", options.brand, "-subtitle", label, "-message", options.display, "-group", id, openFlag, openTarget}
		if sound != "" {
			args = append(args, "-sound", sound)
		}
		attempt, stop := context.WithTimeout(ctx, 3*time.Second)
		started := time.Now()
		err := runNoticeCommand(attempt, command, args, nil)
		stop()
		if err != nil {
			slog.Debug("notification command failed", "task", id, "status", status, "notifier", command, "duration_ms", time.Since(started).Milliseconds(), "error", err)
			return waitSound(fmt.Errorf("notification (%s): %w", command, err))
		}
		slog.Debug("notification banner sent", "task", id, "status", status, "notifier", command, "duration_ms", time.Since(started).Milliseconds())
		return waitSound(nil)
	}
	if err := runNoticeCommand(ctx, c.Name, c.Args, c.Env); err != nil {
		return waitSound(fmt.Errorf("notification: %w", err))
	}
	return waitSound(nil)
}

func playSound(ctx context.Context, path string) error {
	if path == "" || currentGOOS != "darwin" {
		return nil
	}
	selected, err := resolveSound(path)
	if err != nil {
		return err
	}
	if err := runPlaySound(ctx, selected); err != nil {
		return fmt.Errorf("notification sound: %w", err)
	}
	return nil
}

// A configured directory chooses among its audio files, without following links.
func resolveSound(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("notification sound is unavailable: %w", err)
	}
	if info.Mode().IsRegular() {
		return path, nil
	}
	if !info.IsDir() {
		return "", fmt.Errorf("notification sound must be a regular file or directory")
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return "", err
	}
	var files []string
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || entry.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".wav", ".aiff", ".aif", ".mp3", ".m4a", ".caf":
			if item, err := entry.Info(); err == nil && item.Mode().IsRegular() {
				files = append(files, filepath.Join(path, entry.Name()))
			}
		}
	}
	if len(files) == 0 {
		return "", fmt.Errorf("notification sound directory has no audio files")
	}
	return files[rand.IntN(len(files))], nil
}
