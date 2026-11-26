package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func doctor(p workspace.Paths, out io.Writer) error {
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	failures := 0
	if _, err = os.Stat(p.Config()); err != nil {
		fmt.Fprintln(out, localized(p, "FAIL: initialize this workspace", "失败：请先初始化工作区"))
		failures++
	}
	e, ok := cfg.Engines[cfg.DefaultExecutor]
	if !ok {
		return errors.New("default agent config missing")
	}
	binary := e.Command
	if binary == "" {
		binary = cfg.DefaultExecutor
	}
	found, err := exec.LookPath(binary)
	if err != nil {
		fmt.Fprintf(out, localized(p, "FAIL: install and sign in to %s\n", "失败：请安装并登录 %s\n"), cfg.DefaultExecutor)
		failures++
	} else {
		fmt.Fprintf(out, localized(p, "OK: %s command %s (sign-in not verified)\n", "正常：%s 命令 %s（尚未核实登录）\n"), cfg.DefaultExecutor, found)
	}
	for name, dir := range cfg.Projects {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			fmt.Fprintf(out, "FAIL: project %s directory unavailable\n", name)
			failures++
		}
	}
	if !cfg.Unattended {
		fmt.Fprintln(out, localized(p, "INFO: unattended execution is off (run 'inbox config set unattended true' to enable background dispatch)", "提示：无人值守执行已关闭（运行 'inbox config set unattended true' 开启后台派发）"))
	}
	if runtime.GOOS == "windows" {
		fmt.Fprintln(out, localized(p, "INFO: Windows runs in no-symlink mode (no Admin/Developer Mode required); browse tasks with 'inbox list', 'inbox show', or projects/INDEX.md", "提示：Windows 默认免符号链接运行（无需管理员/开发者模式），请使用 'inbox list'、'inbox show' 或 projects/INDEX.md 浏览任务"))
	}
	if cfg.CodexImport {
		if _, err := exec.LookPath("sqlite3"); err != nil {
			fmt.Fprintln(out, localized(p, "FAIL: codex import needs sqlite3", "失败：Codex 导入需要 sqlite3"))
			failures++
		}
	}
	if cfg.Phone.Enabled && runtime.GOOS != "darwin" {
		fmt.Fprintln(out, localized(p, "FAIL: Apple Notes sync needs macOS", "失败：Apple Notes 同步需要 macOS"))
		failures++
	}
	fmt.Fprintf(out, localized(p, "Platform: %s/%s; workspace: %s\n", "系统：%s/%s；工作区：%s\n"), runtime.GOOS, runtime.GOARCH, p.Root)
	if failures > 0 {
		return fmt.Errorf(localized(p, "%d check(s) need attention", "%d 项检查需要处理"), failures)
	}
	return nil
}
