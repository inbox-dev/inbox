package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/templates"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func initialize(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	yes := fs.Bool("yes", false, localized(p, "use supplied values", "使用指定值"))
	lang := fs.String("language", "zh", "zh or en")
	project := fs.String("project", "", "default project directory")
	engine := fs.String("engine", "codex", "codex, agy, grok or pi")
	model := fs.String("model", "", "agent model")
	knowledge := fs.Bool("knowledge", false, "alias for --dreaming")
	dreaming := fs.Bool("dreaming", false, "enable the bundled Dreaming plugin")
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
		if err = os.MkdirAll(filepath.Join(p.Root, "library", "knowledge"), 0700); err != nil {
			return err
		}
	}
	if err = settings.Save(p, cfg); err != nil {
		return err
	}
	if err = templates.Install(p, cfg.Language, cfg); err != nil {
		return err
	}
	if cfg.Language == "en" {
		fmt.Fprintf(out, "Workspace ready: %s\nSign in to %s, then run inbox doctor and inbox run.\n", p.Root, cfg.DefaultExecutor)
	} else {
		fmt.Fprintf(out, "工作区已建立：%s\n请先登录 %s，再运行 inbox doctor 和 inbox run。\n", p.Root, cfg.DefaultExecutor)
	}
	return nil
}
