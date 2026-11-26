package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

func initialize(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	yes := fs.Bool("yes", false, localized(p, "use supplied values", "使用指定值"))
	lang := fs.String("language", "zh", "zh or en")
	project := fs.String("project", "", "default project directory")
	engine := fs.String("engine", "codex", "codex, agy, grok or pi")
	model := fs.String("model", "", "agent model")
	knowledge := fs.Bool("knowledge", false, "alias for --dreaming")
	dreaming := fs.Bool("dreaming", false, "enable the bundled Dreaming plugin")
	noWelcome := fs.Bool("no-welcome", false, "skip creating the welcome onboarding task")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := os.Stat(p.Config()); err == nil {
		return errors.New(localized(p, "Workspace is configured. Use Settings.", "工作区已配置，请通过设置修改。"))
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
		if *lang == "en" {
			return en
		}
		return zh
	}
	if !*yes {
		printBanner(out, *lang)
		if *lang, err = ask(scanner, out, "Choose your language (zh/en)", *lang); err != nil {
			return err
		}
		if *engine, err = ask(scanner, out, choose("Agent", "执行器"), *engine); err != nil {
			return err
		}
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
			return errors.New(localized(p, "Unknown agent", "执行器无效"))
		}
		e.Model = *model
		cfg.Engines[*engine] = e
	}
	if !*yes {
		e, ok := cfg.Engines[*engine]
		if !ok {
			return errors.New(choose("Unknown agent", "执行器无效"))
		}
		if e.Model, err = ask(scanner, out, choose("Model", "模型"), e.Model); err != nil {
			return err
		}
		cfg.Engines[*engine] = e
		permission, err := ask(scanner, out, choose("Unattended execution (yes/no)", "无人值守执行（yes/no）"), "no")
		if err != nil {
			return err
		}
		if permission != "yes" && permission != "no" {
			return errors.New("enter yes or no")
		}
		cfg.Unattended = permission == "yes"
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
	if cfg.Language == "en" {
		fmt.Fprintf(out, "Workspace ready: %s\nOpen action/welcome.md to try Inbox, sign in to %s, then run `inbox doctor` and `inbox run`.\n", p.Root, cfg.DefaultExecutor)
	} else {
		fmt.Fprintf(out, "工作区已建立：%s\n打开 action/welcome.md 即可快速上手；请先登录 %s，再运行 `inbox doctor` 和 `inbox run`。\n", p.Root, cfg.DefaultExecutor)
	}
	return nil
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
	if cfg.Language == "en" {
		requestBody = "Welcome to Inbox! How does this workspace work?\n"
		conclusion = `Welcome to **Inbox** — *Maildir for AI Agents*.

This workspace separates daily execution from long-term project history:
- **Work View** (` + "`new.md`" + `, ` + "`action/`" + `, ` + "`doing/`" + `, ` + "`done/`" + `, and ` + "`later/`" + ` when needed): write freely in ` + "`new.md`" + ` without picking a project first.
- **Projects View** (` + "`projects/`" + `): closed tasks, deliverables (` + "`artifacts/`" + `), and knowledge (` + "`knowledge/`" + `) are organized automatically by project with ` + "`INDEX.md`" + ` timelines.
- **Hidden Store** (` + "`.inbox/`" + `): canonical task records and daemon state stay out of your way.

**Try it now**:
1. Type a message under ` + "`## Your reply`" + ` below and save (while ` + "`inbox run`" + ` is active) to continue this conversation.
2. Or type ` + "`close`" + ` and save — watch this task disappear from ` + "`action/`" + ` and appear under ` + "`projects/" + cfg.DefaultProject + "/archive/`" + ` and ` + "`INDEX.md`" + `.`
	} else {
		requestBody = "欢迎使用 Inbox！这个工作区是怎么运转的？\n"
		conclusion = `欢迎来到 **Inbox** —— *AI Agent 的纯文本收件箱（Maildir for AI Agents）*。

工作区把**每日工作台**与**长期项目沉淀**自然分开：
- **工作视图**（` + "`new.md`" + `、` + "`action/`" + `、` + "`doing/`" + `、` + "`done/`" + `，有暂缓项时自动出现 ` + "`later/`" + `）：在 ` + "`new.md`" + ` 写下需求保存即可，不必提前选项目。
- **项目回顾视图**（` + "`projects/`" + `）：任务关闭后自动按项目与月份归档进 ` + "`projects/<project>/archive/`" + `，并刷新 ` + "`INDEX.md`" + ` 总览，产出物（` + "`artifacts/`" + `）与知识（` + "`knowledge/`" + `）也聚在同一处。
- **隐藏底座**（` + "`.inbox/`" + `）：原始任务目录与守护状态藏在后台，不打扰日常视野。

**30 秒上手**：
1. 启动 ` + "`inbox run`" + ` 后，在下方 ` + "`## 你的答复`" + ` 里随便写一句话保存，体验原位续聊。
2. 或者直接写 ` + "`close`" + ` 保存——看它立刻离开 ` + "`action/`" + `，并自动归档到 ` + "`projects/" + cfg.DefaultProject + "/archive/`" + ` 与 ` + "`INDEX.md`" + `。`
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte(workspace.Document(map[string]string{"project": cfg.DefaultProject}, requestBody)), 0644); err != nil {
		return err
	}
	receipt := workspace.Receipt("needs-you", cfg.Language, conclusion)
	return workspace.AtomicWrite(filepath.Join(taskDir, "receipt.md"), []byte(receipt), 0644)
}
