package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/templates"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const vscodeWorkspaceSettings = `{
  "[markdown]": {
    "editor.formatOnSave": false
  },
  "explorer.sortOrder": "filesFirst",
  "markdown.links.openLocation": "beside",
  "markdown.copyFiles.destination": {
    "**/new.md": "${documentDirName}/attach/${unixTime}-${fileName}",
    "**/action/*.md": "${documentDirName}/../attach/${unixTime}-${fileName}",
    "**/doing/*.md": "${documentDirName}/../attach/${unixTime}-${fileName}",
    "**/done/*.md": "${documentDirName}/../attach/${unixTime}-${fileName}",
    "**/later/*.md": "${documentDirName}/../attach/${unixTime}-${fileName}",
    "**/0-action/*.md": "${documentDirName}/../attach/${unixTime}-${fileName}",
    "**/1-doing/*.md": "${documentDirName}/../attach/${unixTime}-${fileName}",
    "**/2-done/*.md": "${documentDirName}/../attach/${unixTime}-${fileName}",
    "**/3-later/*.md": "${documentDirName}/../attach/${unixTime}-${fileName}",
    "**/.inbox/tasks/*/receipt.md": "${documentDirName}/../../../attach/${unixTime}-${fileName}"
  },
  "files.exclude": {
    "**/.inbox": true,
    "**/.agents": true,
    "**/.obsidian": true,
    "**/.vscode": true,
    "AGENTS.md": true,
    "attach": true
  },
  "explorer.autoRevealExclude": {
    "**/.inbox/**": true,
    "**/projects/**": true
  }
}
`

var (
	supportedInitCLIs = []string{"codex", "agy", "grok", "pi"}
	lookPath          = exec.LookPath
)

type detectedCLI struct {
	ID   string
	Path string
}

func detectInstalledCLIs() []detectedCLI {
	found := make([]detectedCLI, 0, len(supportedInitCLIs))
	for _, id := range supportedInitCLIs {
		if bin, err := lookPath(id); err == nil && bin != "" {
			found = append(found, detectedCLI{ID: id, Path: bin})
		}
	}
	return found
}

func formatDetectedCLIs(found []detectedCLI, lang string) string {
	if len(found) == 0 {
		if lang == "zh" {
			return "未在 PATH 中检测到已安装的 Harness（codex / agy / grok / pi），默认设为 codex（稍后安装登录即可）。"
		}
		return "No supported harness found in PATH (codex / agy / grok / pi); defaulting to codex."
	}
	parts := make([]string, 0, len(found))
	for _, item := range found {
		parts = append(parts, fmt.Sprintf("%s (%s)", item.ID, item.Path))
	}
	if lang == "zh" {
		return "检测到本机 Harness：" + strings.Join(parts, "、")
	}
	return "Detected harnesses: " + strings.Join(parts, ", ")
}

func parseYesNo(raw string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "y", "yes":
		return true, true
	case "n", "no":
		return false, true
	default:
		return false, false
	}
}

func displayCLICommandPrefix(root string) string {
	home, err := os.UserHomeDir()
	defaultRoot := os.Getenv("INBOX_HOME")
	if defaultRoot == "" && err == nil {
		defaultRoot = filepath.Join(home, "inbox")
	}
	if defaultRoot != "" {
		if absDefault, absErr := filepath.Abs(defaultRoot); absErr == nil && absDefault == root {
			return "inbox"
		}
	}
	if strings.ContainsAny(root, " \t'\"") {
		return fmt.Sprintf("inbox --workspace %q", root)
	}
	return "inbox --workspace " + root
}

func initialize(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	yes := fs.Bool("yes", false, localized(p, "use supplied values", "使用指定值"))
	lang := fs.String("language", "en", "en or zh")
	project := fs.String("project", "", "default project directory")
	engine := fs.String("engine", "", "codex, agy, grok or pi (auto-detected if omitted)")
	model := fs.String("model", "", "agent model (leave blank for CLI default)")
	unattended := fs.Bool("unattended", false, "allow unattended background execution when using --yes")
	knowledge := fs.Bool("knowledge", false, "alias for --dreaming")
	dreaming := fs.Bool("dreaming", false, "enable the bundled Dreaming plugin")
	noWelcome := fs.Bool("no-welcome", false, "skip creating the welcome onboarding task")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := os.Stat(p.Config()); err == nil {
		return errors.New(localized(p, "Workspace is configured. Use Settings.", "工作区已配置，请通过设置修改。"))
	}
	explicitEngine := false
	explicitUnattended := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "engine":
			explicitEngine = true
		case "unattended":
			explicitUnattended = true
		}
	})
	detected := detectInstalledCLIs()
	defaultEngine := "codex"
	if len(detected) > 0 {
		defaultEngine = detected[0].ID
	}
	if !explicitEngine || strings.TrimSpace(*engine) == "" {
		*engine = defaultEngine
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	if *project == "" {
		*project = cwd
	}
	scanner := bufio.NewScanner(in)
	choose := func(en, zh string) string {
		if *lang == "zh" {
			return zh
		}
		return en
	}
	if !*yes {
		printBanner(out, *lang)
		if *lang, err = ask(scanner, out, "Language / 语言 (en/zh)", *lang); err != nil {
			return err
		}
		*lang = strings.ToLower(strings.TrimSpace(*lang))
		fmt.Fprintln(out, formatDetectedCLIs(detected, *lang))
		if *engine, err = ask(scanner, out, "Harness (codex/agy/grok/pi)", *engine); err != nil {
			return err
		}
		*engine = strings.ToLower(strings.TrimSpace(*engine))
		if *project, err = ask(scanner, out, choose("Project directory", "项目目录"), *project); err != nil {
			return err
		}
	}
	enableDreaming := *knowledge || *dreaming
	cfg := settings.Defaults()
	cfg.Language = *lang
	cfg.Plugins[plugins.Dreaming] = settings.PluginConfig{Enabled: enableDreaming}
	cfg.DefaultExecutor = *engine
	cfg.DefaultProject = "default"
	absolute, err := filepath.Abs(*project)
	if err != nil {
		return err
	}
	cfg.Projects = map[string]string{"default": absolute}
	if *model != "" {
		e, ok := cfg.Engines[*engine]
		if !ok {
			return errors.New(choose("Unknown harness", "Harness 无效"))
		}
		e.Model = *model
		cfg.Engines[*engine] = e
	}
	if !*yes {
		e, ok := cfg.Engines[*engine]
		if !ok {
			return errors.New(choose("Unknown harness", "Harness 无效"))
		}
		if e.Model, err = askOptional(scanner, out, choose("Model (Enter for default)", "模型（留空直接回车走默认）"), e.Model); err != nil {
			return err
		}
		cfg.Engines[*engine] = e
		defaultUnattended := "yes"
		if explicitUnattended && !*unattended {
			defaultUnattended = "no"
		}
		permission, err := ask(scanner, out, choose("Allow unattended background runs (yes/no)", "允许后台无人值守执行（yes/no）"), defaultUnattended)
		if err != nil {
			return err
		}
		allowed, ok := parseYesNo(permission)
		if !ok {
			return errors.New(choose("enter yes or no", "请输入 yes 或 no"))
		}
		cfg.Unattended = allowed
	} else if explicitUnattended {
		cfg.Unattended = *unattended
	}
	if err = settings.Validate(cfg); err != nil {
		return err
	}
	if err = p.Ensure(); err != nil {
		return err
	}
	if enableDreaming {
		if err = os.MkdirAll(p.ProjectKnowledge(cfg.DefaultProject), 0700); err != nil {
			return err
		}
	}
	if err = settings.Save(p, cfg); err != nil {
		return err
	}
	if err = templates.Install(p, cfg.Language, cfg); err != nil {
		return err
	}
	vscodeFile := filepath.Join(p.Root, ".vscode", "settings.json")
	if _, statErr := os.Lstat(vscodeFile); errors.Is(statErr, os.ErrNotExist) {
		if err = workspace.AtomicWrite(vscodeFile, []byte(vscodeWorkspaceSettings), 0644); err != nil {
			return err
		}
	}
	if !*noWelcome {
		if err = installWelcomeTask(p, cfg); err != nil {
			return err
		}
	}
	if err = workspace.SyncViews(p, cfg.ViewStyle); err != nil {
		return err
	}
	printInitSummary(out, p, cfg, detected)
	return nil
}

func printInitSummary(out io.Writer, p workspace.Paths, cfg settings.Config, detected []detectedCLI) {
	prefix := displayCLICommandPrefix(p.Root)
	selectedInstalled := false
	for _, item := range detected {
		if item.ID == cfg.DefaultExecutor {
			selectedInstalled = true
			break
		}
	}
	if cfg.Language != "zh" {
		fmt.Fprintf(out, "\nWorkspace ready: %s\n", p.Root)
		if runtime.GOOS == "windows" {
			fmt.Fprintln(out, "Note: Windows skips symlink folders (action/doing/done) so no Admin/Developer Mode is required; use `inbox list`, `inbox show`, or `projects/INDEX.md`.")
		}
		fmt.Fprintln(out, "\nNext steps:")
		step := 1
		if !selectedInstalled {
			fmt.Fprintf(out, "  %d. Install and sign in to %s\n", step, cfg.DefaultExecutor)
			step++
		}
		if !cfg.Unattended {
			fmt.Fprintf(out, "  %d. %s config set unattended true\n", step, prefix)
			step++
		}
		fmt.Fprintf(out, "  %d. %s doctor\n", step, prefix)
		step++
		fmt.Fprintf(out, "  %d. %s run\n", step, prefix)
		step++
		if runtime.GOOS == "windows" {
			fmt.Fprintf(out, "  %d. %s show welcome   (or submit a task: %s submit \"Explain this project\")\n", step, prefix, prefix)
		} else {
			fmt.Fprintf(out, "  %d. Open action/welcome.md or run: %s show welcome\n", step, prefix)
		}
		return
	}
	fmt.Fprintf(out, "\n工作区已建立：%s\n", p.Root)
	if runtime.GOOS == "windows" {
		fmt.Fprintln(out, "提示：Windows 默认免符号链接运行（无需管理员/开发者模式），请使用 `inbox list`、`inbox show` 或 `projects/INDEX.md`。")
	}
	fmt.Fprintln(out, "\n下一步（可直接复制）：")
	step := 1
	if !selectedInstalled {
		fmt.Fprintf(out, "  %d. 先安装并登录 %s\n", step, cfg.DefaultExecutor)
		step++
	}
	if !cfg.Unattended {
		fmt.Fprintf(out, "  %d. %s config set unattended true\n", step, prefix)
		step++
	}
	fmt.Fprintf(out, "  %d. %s doctor\n", step, prefix)
	step++
	fmt.Fprintf(out, "  %d. %s run\n", step, prefix)
	step++
	if runtime.GOOS == "windows" {
		fmt.Fprintf(out, "  %d. %s show welcome   （或提交任务：%s submit \"概述这个项目\"）\n", step, prefix, prefix)
	} else {
		fmt.Fprintf(out, "  %d. 打开 action/welcome.md 或运行：%s show welcome\n", step, prefix)
	}
}

func installWelcomeTask(p workspace.Paths, cfg settings.Config) error {
	taskDir := p.Task("welcome")
	if _, err := os.Stat(taskDir); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		return err
	}
	now := time.Now().Format(time.RFC3339)
	meta := workspace.Meta{
		Title:   "welcome",
		Project: cfg.DefaultProject,
		Engine:  cfg.DefaultExecutor,
		Started: now,
		Updated: now,
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		return err
	}
	var requestBody, conclusion string
	if cfg.Language != "zh" {
		requestBody = "Welcome to Inbox! How does this workspace work?\n"
		conclusion = `Welcome to **Inbox** — *Maildir for AI Agents*.

This workspace separates daily execution from long-term project history:
- **Work View** (` + "`new.md`" + `, ` + "`action/`" + `, ` + "`doing/`" + `, ` + "`done/`" + `, and ` + "`later/`" + ` when needed; on Windows use ` + "`inbox list`" + ` / ` + "`inbox show`" + `): write freely in ` + "`new.md`" + ` or run ` + "`inbox submit`" + ` without picking a project first.
- **Projects View** (` + "`projects/`" + `): closed tasks, deliverables (` + "`artifacts/`" + `), and knowledge (` + "`knowledge/`" + `) are organized automatically by project with ` + "`INDEX.md`" + ` timelines.
- **Hidden Store** (` + "`.inbox/`" + `): canonical task records and daemon state stay out of your way.

**Try it now**:
1. Type a message under ` + "`## Your reply`" + ` below and save (or run ` + "`inbox reply welcome \"hello\"`" + ` while ` + "`inbox run`" + ` is active) to continue this conversation.
2. Or type ` + "`close`" + ` and save (or run ` + "`inbox close welcome`" + `) — watch this task archive under ` + "`projects/" + cfg.DefaultProject + "/`" + ` and ` + "`INDEX.md`" + `.`
	} else {
		requestBody = "欢迎使用 Inbox！这个工作区是怎么运转的？\n"
		conclusion = `欢迎来到 **Inbox** —— *AI Agent 的纯文本收件箱（Maildir for AI Agents）*。

工作区把**每日工作台**与**长期项目沉淀**自然分开：
- **工作视图**（` + "`new.md`" + `、` + "`action/`" + `、` + "`doing/`" + `、` + "`done/`" + `，有暂缓项时自动出现 ` + "`later/`" + `；Windows 免软链可用 ` + "`inbox list`" + ` / ` + "`inbox show`" + `）：在 ` + "`new.md`" + ` 写下需求保存或运行 ` + "`inbox submit`" + ` 即可，不必提前选项目。
- **项目回顾视图**（` + "`projects/`" + `）：任务关闭后自动按项目与月份归档进 ` + "`projects/<project>/archive/`" + `，并刷新 ` + "`INDEX.md`" + ` 总览，产出物（` + "`artifacts/`" + `）与知识（` + "`knowledge/`" + `）也聚在同一处。
- **隐藏底座**（` + "`.inbox/`" + `）：原始任务目录与守护状态藏在后台，不打扰日常视野。

**30 秒上手**：
1. 启动 ` + "`inbox run`" + ` 后，在下方 ` + "`## 你的答复`" + ` 里随便写一句话保存（或运行 ` + "`inbox reply welcome \"你好\"`" + `），体验原位续聊。
2. 或者直接写 ` + "`close`" + ` 保存（或运行 ` + "`inbox close welcome`" + `）——看它立刻离开工作视图，并自动归档到 ` + "`projects/" + cfg.DefaultProject + "/`" + ` 与 ` + "`INDEX.md`" + `。`
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte(workspace.Document(map[string]string{"project": cfg.DefaultProject}, requestBody)), 0644); err != nil {
		return err
	}
	receipt := workspace.Receipt("needs-you", cfg.Language, conclusion)
	return workspace.AtomicWrite(filepath.Join(taskDir, "receipt.md"), []byte(receipt), 0644)
}
