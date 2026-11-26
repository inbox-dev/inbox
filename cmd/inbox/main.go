package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/inbox-dev/inbox/internal/api"
	"github.com/inbox-dev/inbox/internal/capabilities"
	"github.com/inbox-dev/inbox/internal/runner"
	"github.com/inbox-dev/inbox/internal/service"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/templates"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var version = "0.1.0-dev"

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "inbox:", err)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out, errOut io.Writer) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	root := os.Getenv("INBOX_HOME")
	if root == "" {
		root = filepath.Join(home, "inbox")
	}
	globals := flag.NewFlagSet("inbox", flag.ContinueOnError)
	globals.SetOutput(errOut)
	globals.StringVar(&root, "workspace", root, "workspace directory")
	var showHelp bool
	globals.BoolVar(&showHelp, "help", false, "show command help")
	globals.BoolVar(&showHelp, "h", false, "show command help")
	if err = globals.Parse(args); err != nil {
		return err
	}
	args = globals.Args()
	root, err = filepath.Abs(root)
	if err != nil {
		return err
	}
	p := workspace.New(root)
	if showHelp || len(args) == 0 {
		help(out, language(p))
		return nil
	}
	switch args[0] {
	case "help", "--help", "-h":
		help(out, language(p))
		return nil
	case "version":
		fmt.Fprintln(out, version)
		return nil
	case "init":
		return initialize(p, args[1:], in, out)
	case "config":
		return configuration(p, args[1:], in, out)
	case "doctor":
		return doctor(p, out)
	case "run":
		return runCommand(p, args[1:], errOut)
	case "api":
		return apiCommand(p, args[1:], in, out)
	case "list":
		return listCommand(p, args[1:], out)
	case "projects":
		return projectsCommand(p, args[1:], out)
	case "archive":
		return archiveCommand(p, args[1:], out)
	case "search":
		return searchCommand(p, args[1:], out)
	case "status":
		return statusCommand(p, out)
	case "plugin":
		return pluginCommand(p, args[1:], in, out)
	case "hook":
		if len(args) != 2 {
			return errors.New("hook session-start|stop")
		}
		return runner.HandleHook(p, args[1], in, out)
	case "submit":
		return submit(p, args[1:], in, out)
	case "show":
		return showCommand(p, args[1:], out)
	case "reply":
		return reply(p, args[1:], in, out)
	case "close":
		return closeCommand(p, args[1:], out)
	case "service":
		return serviceCommand(p, args[1:], out)
	default:
		return fmt.Errorf(localized(p, "Unknown command %q", "未知命令 %q"), args[0])
	}
}

func runCommand(p workspace.Paths, args []string, errOut io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	once := fs.Bool("once", false, localized(p, "scan once", "只扫描一次"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) > 0 {
		return errors.New("unexpected run arguments")
	}
	if _, err := settings.Load(p); err != nil {
		return err
	}
	if _, err := os.Stat(p.Config()); err != nil {
		return errors.New(localized(p, "Run inbox init first", "请先运行 inbox init"))
	}
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	if err = templates.Install(p, cfg.Language, cfg); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	slog.SetDefault(slog.New(slog.NewJSONHandler(errOut, nil)))
	var broker *api.Broker
	var onLocked func() func()
	if !*once {
		broker = api.NewBroker()
		// Start and tear down the local Client Interface server strictly
		// inside watcher.lock ownership so a hot-reloading watcher never
		// clobbers the incoming daemon's api.sock / api.json.
		onLocked = func() func() {
			srv, apiErr := api.Start(p, broker)
			if apiErr != nil {
				slog.Warn("client api server failed to start; continuing in pure-file mode", "error", apiErr)
				return nil
			}
			return func() {
				stopCtx, stopCancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer stopCancel()
				_ = srv.Close(stopCtx)
			}
		}
	}
	return runner.RunWithOptions(ctx, p, runner.RunOptions{Once: *once, Events: broker, OnLocked: onLocked})
}

func statusCommand(p workspace.Paths, out io.Writer) error {
	status, err := watcherStatus(p)
	if err != nil {
		return err
	}
	values := map[string]any{"service": status}
	if raw, err := os.ReadFile(filepath.Join(p.State(), "intake-status.txt")); err == nil {
		values["intake"] = strings.TrimSpace(string(raw))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var notice settings.ConfigStatus
	if raw, err := os.ReadFile(filepath.Join(p.State(), "config-status.json")); err == nil {
		if err := json.Unmarshal(raw, &notice); err != nil {
			return err
		}
		values["config"], values["config_state"], values["config_updated"] = notice.Message, notice.State, notice.Updated
		if settings.ConfigSourceHash(p.Config()) != notice.SourceHash {
			values["config_state"] = "pending"
			values["config"] = localized(p, "Saved configuration awaits watcher validation.", "已保存的配置等待监视进程校验。")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if status == "stopped" {
		values["config_state"] = "stopped"
		values["config"] = localized(p, "Watcher stopped; saved settings will be read at startup.", "监视进程未运行；已保存的设置将在启动后读取。")
	}
	if cfg, err := settings.Load(p); err == nil {
		publications := map[string]capabilities.Publication{}
		for _, engine := range []string{"codex", "agy", "pi"} {
			state, err := capabilities.PublicationStatus(p, cfg, engine)
			if err != nil {
				state = capabilities.Publication{State: "pending"}
			}
			publications[engine] = state
		}
		values["capabilities"] = publications
	}
	return printJSON(out, values)
}

func serviceCommand(p workspace.Paths, args []string, out io.Writer) error {
	if len(args) < 1 {
		return errors.New("service plan|install|uninstall")
	}
	if args[0] == "plan" {
		plan, err := service.Current(p)
		if err != nil {
			return err
		}
		return printJSON(out, plan)
	}
	if args[0] != "install" && args[0] != "uninstall" {
		return errors.New("service plan|install|uninstall")
	}
	if args[0] == "install" {
		if err := doctor(p, out); err != nil {
			return err
		}
	}
	return service.Execute(p, args[0] == "install")
}

func language(p workspace.Paths) string {
	if cfg, err := settings.Load(p); err == nil {
		return cfg.Language
	}
	// Keep the last chosen language even when another config field is malformed.
	var choice struct {
		Language string `json:"language"`
	}
	if data, err := os.ReadFile(p.Config()); err == nil && json.Unmarshal(data, &choice) == nil && choice.Language == "zh" {
		return "zh"
	}
	return "en"
}

func localized(p workspace.Paths, en, zh string) string {
	if language(p) == "zh" {
		return zh
	}
	return en
}

func help(out io.Writer, lang string) {
	printBanner(out, lang)
	if lang != "zh" {
		fmt.Fprint(out, `inbox [--workspace PATH] COMMAND
  init [--yes] [--unattended] [--language en|zh] [--project PATH] [--engine codex|agy|grok|pi] [--model NAME] [--knowledge]
  config [get KEY|set KEY VALUE|show|check|edit]
  doctor                         Check harness and workspace
  status                         Show actual watcher state as JSON
  run [--once]                   Watch this workspace
  list [--all] [--project NAME] [--json]  Work view: active tasks (or all with --all)
  show [--path] ID               Print a task's current receipt (or its file path)
  projects [--json]              Review view: projects overview & asset counts
  archive [--project NAME] [--json]       Review view: archived tasks by project/date
  search [--json] [--project NAME] WORDS  Find previous tasks, including archived tasks
  submit [--id NAME] [--plugin dreaming] [TEXT]
  reply ID [TEXT]                Continue a task or change its status
  close ID                       Queue a task for closing and archiving
  plugin list|enable|disable|maintenance|recall|update|<id> <tool>
  service plan|install|uninstall  Background service
  api <subcommand>               Client Interface v1 JSON commands
  version

Default workspace: ~/inbox (or INBOX_HOME).
Install and sign in to your harness separately.
`)
		return
	}
	fmt.Fprint(out, `inbox [--workspace PATH] COMMAND
  init [--yes] [--unattended] [--language en|zh] [--project PATH] [--engine codex|agy|grok|pi] [--model NAME] [--knowledge]
  config [get KEY|set KEY VALUE|show|check|edit]
  doctor                         检查 Harness 和工作区
  status                         以 JSON 查看监视进程状态
  run [--once]                   运行工作区监视进程
  list [--all] [--project NAME] [--json]  工作视图：列出活跃任务（加 --all 含归档）
  show [--path] ID               查看指定任务的当前回执（加 --path 输出文件路径）
  projects [--json]              回顾视图：按项目查看任务与资产总览
  archive [--project NAME] [--json]       回顾视图：查看按项目归档的历史任务
  search [--json] [--project NAME] 关键词  搜索任务及归档历史
  submit [--id NAME] [--plugin dreaming] [TEXT]
  reply ID [TEXT]                继续任务或改变状态
  close ID                       排队关闭并归档指定任务
  plugin list|enable|disable|maintenance|recall|update|<id> <tool>
  service plan|install|uninstall  后台服务
  api <subcommand>               Client Interface v1 JSON 接口命令
  version

默认工作区：~/inbox，也可用 INBOX_HOME 覆盖。
请另行安装并登录所选 Harness。
`)
}

func printJSON(out io.Writer, value any) error {
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func ask(scanner *bufio.Scanner, out io.Writer, title, def string) (string, error) {
	fmt.Fprintf(out, "%s [%s]: ", title, def)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return "", err
		}
		return "", io.EOF
	}
	v := strings.TrimSpace(scanner.Text())
	if v == "" {
		v = def
	}
	return v, nil
}

func askOptional(scanner *bufio.Scanner, out io.Writer, title, def string) (string, error) {
	if def != "" {
		return ask(scanner, out, title, def)
	}
	fmt.Fprintf(out, "%s: ", title)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return "", err
		}
		return "", io.EOF
	}
	return strings.TrimSpace(scanner.Text()), nil
}
