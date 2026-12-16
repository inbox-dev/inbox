package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/inbox-dev/inbox/internal/remote"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const remoteUsage = "remote init|notify|status|sync|off"

func remoteCommand(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, "Usage: inbox", remoteUsage)
		return nil
	}
	switch args[0] {
	case "init":
		return remoteInitCommand(p, args[1:], in, out)
	case "notify":
		return remoteNotifyCommand(p, args[1:], out)
	case "status":
		return remoteStatusCommand(p, out)
	case "sync":
		return remoteSyncCommand(p, out)
	case "off", "disable":
		return remoteOffCommand(p, out)
	default:
		return errors.New(remoteUsage)
	}
}

func remoteInitCommand(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("remote init", flag.ContinueOnError)
	fs.SetOutput(out)
	dirFlag := fs.String("dir", "", "target sync directory (e.g. inside iCloud Drive, OneDrive, or Syncthing)")
	modeFlag := fs.String("mode", settings.DefaultRemoteSubmitMode, "submit mode: checkbox or quiet")
	noTest := fs.Bool("no-test", false, "skip waiting for phone connection check")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("remote init [--dir PATH] [--mode checkbox|quiet] [--no-test]")
	}
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	chosenDir, providerID, err := pickRemoteDir(*dirFlag, cfg.Language, in, out)
	if err != nil {
		return err
	}
	cfg.Remote.Enabled = true
	cfg.Remote.Dir = chosenDir
	cfg.Remote.SubmitMode = strings.ToLower(strings.TrimSpace(*modeFlag))
	if err := settings.Save(p, cfg); err != nil {
		return err
	}
	if err := remote.Sync(context.Background(), p, cfg); err != nil {
		return err
	}
	resolved, err := cfg.Remote.ResolvedDir()
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Remote sync enabled: %s (mode=%s)\n\n", resolved, cfg.Remote.EffectiveSubmitMode())
	fmt.Fprintln(out, remote.MobileGuide(providerID, resolved, cfg.Language))
	if *noTest {
		return nil
	}
	return runRemoteCheckLoop(resolved, cfg.ViewStyle, cfg.Language, out)
}

func pickRemoteDir(dirFlag, lang string, in io.Reader, out io.Writer) (dir, providerID string, err error) {
	if trimmed := strings.TrimSpace(dirFlag); trimmed != "" {
		return trimmed, "custom", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	providers := remote.DetectProviders(home, runtime.GOOS)
	scanner := bufio.NewScanner(in)
	if len(providers) == 0 {
		val, err := askOptional(scanner, out, promptText(lang, "Sync folder path", "请输入云盘同步目录路径"), "")
		if err != nil {
			return "", "", err
		}
		return strings.TrimSpace(val), "custom", nil
	}
	fmt.Fprintln(out, promptText(lang, "Detected cloud sync folders:", "检测到本机可用云盘目录："))
	for i, prov := range providers {
		fmt.Fprintf(out, "  %d. %s -> %s\n", i+1, prov.Label, prov.SuggestedDir)
	}
	fmt.Fprintf(out, "  %d. %s\n", len(providers)+1, promptText(lang, "Custom path", "自定义路径"))
	choice, err := ask(scanner, out, promptText(lang, "Choose", "选择序号"), "1")
	if err != nil {
		return "", "", err
	}
	idx, convErr := strconv.Atoi(choice)
	if convErr == nil && idx >= 1 && idx <= len(providers) {
		picked := providers[idx-1]
		return shortenHome(home, picked.SuggestedDir), picked.ID, nil
	}
	if convErr == nil && idx == len(providers)+1 {
		val, err := askOptional(scanner, out, promptText(lang, "Custom folder path", "输入自定义目录路径"), "")
		if err != nil {
			return "", "", err
		}
		return strings.TrimSpace(val), "custom", nil
	}
	return strings.TrimSpace(choice), "custom", nil
}

func runRemoteCheckLoop(remoteDir, viewStyle, lang string, out io.Writer) error {
	checkPath, err := remote.WriteCheckFile(remoteDir, viewStyle, lang)
	if err != nil {
		return err
	}
	defer remote.RemoveCheckFile(checkPath)
	fmt.Fprintf(out, "\n%s\n", promptText(lang,
		"Waiting for phone confirmation (tap [ ] confirm in action/_remote-check.md; Ctrl+C to finish now)...",
		"等待手机确认（请在手机打开 action/_remote-check.md 勾选 [ ] confirm；按 Ctrl+C 可跳过并完成配置）..."))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	started := time.Now()
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	deadline := time.NewTimer(90 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case <-ctx.Done():
			fmt.Fprintln(out, promptText(lang, "Skipped connection wait; remote sync is ready.", "已跳过等待，远程同步配置已生效。"))
			return nil
		case <-deadline.C:
			fmt.Fprintln(out, promptText(lang, "Connection check timed out; remote sync stays enabled (run `inbox remote status` anytime).", "等待超时，远程同步保持启用（可随时运行 `inbox remote status` 检查）。"))
			return nil
		case <-ticker.C:
			if remote.CheckConfirmed(checkPath) {
				fmt.Fprintf(out, "✓ %s (%.1fs)\n", promptText(lang, "Phone sync confirmed!", "手机双向同步已联通！"), time.Since(started).Seconds())
				return nil
			}
		}
	}
}

func remoteNotifyCommand(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("remote notify", flag.ContinueOnError)
	fs.SetOutput(out)
	testOnly := fs.Bool("test", false, "send a test push notification")
	disable := fs.Bool("off", false, "disable remote push notifications")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	if *disable {
		cfg.Remote.NotifyURL = ""
		if err := settings.Save(p, cfg); err != nil {
			return err
		}
		fmt.Fprintln(out, promptText(cfg.Language, "Remote push notifications disabled.", "已关闭手机推送通知。"))
		return nil
	}
	if fs.NArg() == 1 {
		cfg.Remote.NotifyURL = strings.TrimSpace(fs.Arg(0))
		if err := settings.Save(p, cfg); err != nil {
			return err
		}
		fmt.Fprintln(out, promptText(cfg.Language, "Saved remote notify_url.", "已保存手机推送地址。"))
		*testOnly = true
	} else if fs.NArg() > 1 || (!*testOnly && fs.NArg() == 0) {
		return errors.New("remote notify <BARK_OR_NTFY_URL> | --test | --off")
	}
	if strings.TrimSpace(cfg.Remote.NotifyURL) == "" {
		return errors.New("remote notify_url is not configured (run `inbox remote notify <URL>`)")
	}
	remoteDir, _ := cfg.Remote.ResolvedDir()
	payload := remote.PushPayload{
		Event:    "test",
		Title:    promptText(cfg.Language, "Inbox · Test Notification", "Inbox · 推送连通测试"),
		Body:     promptText(cfg.Language, "Tap to jump straight into Obsidian new.md", "点一下直接跳进 Obsidian 的 new.md"),
		DeepLink: remote.BuildObsidianDeepLink(remoteDir, "new.md"),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := remote.SendPush(ctx, cfg.Remote.NotifyURL, payload); err != nil {
		return err
	}
	fmt.Fprintln(out, promptText(cfg.Language, "✓ Test push notification sent.", "✓ 测试推送已发送，请查看手机通知。"))
	return nil
}

func remoteStatusCommand(p workspace.Paths, out io.Writer) error {
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	return printJSON(out, remote.Status(p, cfg))
}

func remoteSyncCommand(p workspace.Paths, out io.Writer) error {
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	if !cfg.Remote.Enabled {
		return errors.New("remote sync is disabled (run `inbox remote init` first)")
	}
	if err := remote.Sync(context.Background(), p, cfg); err != nil {
		return err
	}
	return printJSON(out, remote.Status(p, cfg))
}

func remoteOffCommand(p workspace.Paths, out io.Writer) error {
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	cfg.Remote.Enabled = false
	if err := settings.Save(p, cfg); err != nil {
		return err
	}
	fmt.Fprintln(out, promptText(cfg.Language, "Remote sync disabled (existing cloud files were kept).", "已关闭远程同步（云端已有文件未删除）。"))
	return nil
}

func shortenHome(home, path string) string {
	cleanHome := filepath.Clean(home)
	cleanPath := filepath.Clean(path)
	if strings.HasPrefix(cleanPath, cleanHome+string(filepath.Separator)) {
		return "~/" + filepath.ToSlash(strings.TrimPrefix(cleanPath, cleanHome+string(filepath.Separator)))
	}
	return cleanPath
}

func promptText(lang, en, zh string) string {
	if strings.HasPrefix(strings.ToLower(lang), "zh") {
		return zh
	}
	return en
}
