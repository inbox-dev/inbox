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
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/inbox-dev/inbox/internal/api"
	"github.com/inbox-dev/inbox/internal/capabilities"
	"github.com/inbox-dev/inbox/internal/lock"
	"github.com/inbox-dev/inbox/internal/plugins"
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
		fs := flag.NewFlagSet("run", flag.ContinueOnError)
		once := fs.Bool("once", false, localized(p, "scan once", "只扫描一次"))
		if err = fs.Parse(args[1:]); err != nil {
			return err
		}
		if len(fs.Args()) > 0 {
			return errors.New("unexpected run arguments")
		}
		if _, err = settings.Load(p); err != nil {
			return err
		}
		if _, err = os.Stat(p.Config()); err != nil {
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
	case "api":
		return apiCommand(p, args[1:], in, out)
	case "list":
		if len(args) > 2 || len(args) == 2 && args[1] != "--json" {
			return errors.New("list [--json]")
		}
		tasks, err := workspace.List(p)
		if err != nil {
			return err
		}
		if len(args) == 2 {
			return printJSON(out, tasks)
		}
		for _, task := range tasks {
			name := task.ID
			if task.Meta.Title != "" {
				name = task.Meta.Title + " (" + task.ID + ")"
			}
			fmt.Fprintf(out, "%-12s %-36s %s\n", task.Status, name, workspace.FileLink(filepath.Join(task.Path, "receipt.md")))
		}
		return nil
	case "search":
		fs := flag.NewFlagSet("search", flag.ContinueOnError)
		jsonOutput := fs.Bool("json", false, "return matches as JSON")
		project := fs.String("project", "", "limit to a project")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		matches, err := workspace.Search(p, strings.Join(fs.Args(), " "), *project)
		if err != nil {
			return err
		}
		if *jsonOutput {
			return printJSON(out, matches)
		}
		for _, match := range matches {
			fmt.Fprintf(out, "%s  [%s]  %s\n%s\n%s\n\n", match.ID, match.Status, match.Title, match.Excerpt, workspace.FileLink(filepath.Join(match.Path, "receipt.md")))
		}
		if len(matches) == 0 {
			fmt.Fprintln(out, localized(p, "No matching tasks, including archived history.", "没有匹配的任务（已包含归档历史）。"))
		}
		return nil
	case "status":
		status, err := watcherStatus(p)
		if err != nil {
			return err
		}
		values := map[string]any{"service": status}
		if raw, err := os.ReadFile(filepath.Join(p.Root, ".state", "intake-status.txt")); err == nil {
			values["intake"] = strings.TrimSpace(string(raw))
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		var notice settings.ConfigStatus
		if raw, err := os.ReadFile(filepath.Join(p.Root, ".state", "config-status.json")); err == nil {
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
	case "plugin":
		return pluginCommand(p, args[1:], in, out)
	case "hook":
		if len(args) != 2 {
			return errors.New("hook session-start|stop")
		}
		return runner.HandleHook(p, args[1], in, out)
	case "submit":
		return submit(p, args[1:], in, out)
	case "reply":
		return reply(p, args[1:], in, out)
	case "service":
		if len(args) < 2 {
			return errors.New("service plan|install|uninstall")
		}
		if args[1] == "plan" {
			plan, err := service.Current(p)
			if err != nil {
				return err
			}
			return printJSON(out, plan)
		}
		if args[1] != "install" && args[1] != "uninstall" {
			return errors.New("service plan|install|uninstall")
		}
		if args[1] == "install" {
			if err = doctor(p, out); err != nil {
				return err
			}
		}
		return service.Execute(p, args[1] == "install")

	default:
		return fmt.Errorf(localized(p, "Unknown command %q", "未知命令 %q"), args[0])
	}
}
func language(p workspace.Paths) string {
	if cfg, err := settings.Load(p); err == nil {
		return cfg.Language
	}
	// Keep the last chosen language even when another config field is malformed.
	var choice struct {
		Language string `json:"language"`
	}
	if data, err := os.ReadFile(p.Config()); err == nil && json.Unmarshal(data, &choice) == nil && choice.Language == "en" {
		return "en"
	}
	return "zh"
}
func localized(p workspace.Paths, en, zh string) string {
	if language(p) == "en" {
		return en
	}
	return zh
}
func help(out io.Writer, lang string) {
	if lang == "en" {
		fmt.Fprint(out, `Inbox — delegate in files and continue where you left off.

inbox [--workspace PATH] COMMAND
  init [--yes] [--language zh|en] [--project PATH] [--engine codex|agy|grok|pi] [--model NAME] [--knowledge]
  config [get KEY|set KEY VALUE|show|check|edit]
  doctor                         Check dependencies and workspace
  status                         Show actual watcher state as JSON
  run [--once]                   Watch this workspace
  list [--json]                  List stable task receipts
  search [--json] [--project NAME] WORDS  Find previous tasks, including archived tasks
  submit [--id NAME] [--plugin knowledge] [TEXT]
  reply ID [TEXT]                Continue a task or change its status
  plugin list|enable|disable|recall|update|maintenance
  service plan|install|uninstall  Background service
  api <subcommand>               Client Interface v1 JSON commands
  version

Default workspace: ~/inbox (or INBOX_HOME).
Install and sign in to your agent CLI separately.
`)
		return
	}
	fmt.Fprint(out, `Inbox — 用文件委托任务，在同一处继续。

inbox [--workspace PATH] COMMAND
  init [--yes] [--language zh|en] [--project PATH] [--engine codex|agy|grok|pi] [--model NAME] [--knowledge]
  config [get KEY|set KEY VALUE|show|check|edit]
  doctor                         检查执行器和工作区
  status                         以 JSON 查看监视进程状态
  run [--once]                   运行工作区监视进程
  list [--json]                  列出任务回执
  search [--json] [--project NAME] 关键词  搜索任务及归档历史
  submit [--id NAME] [--plugin knowledge] [TEXT]
  reply ID [TEXT]                继续任务或改变状态
  plugin list|enable|disable|recall|update|maintenance
  service plan|install|uninstall  后台服务
  api <subcommand>               Client Interface v1 JSON 接口命令
  version

默认工作区：~/inbox，也可用 INBOX_HOME 覆盖。
请另行安装并登录所选执行器。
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
func initialize(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	yes := fs.Bool("yes", false, localized(p, "use supplied values", "使用指定值"))
	lang := fs.String("language", "zh", "zh or en")
	project := fs.String("project", "", "default project directory")
	engine := fs.String("engine", "codex", "codex, agy, grok or pi")
	model := fs.String("model", "", "agent model")
	knowledge := fs.Bool("knowledge", false, "enable the optional Knowledge plugin")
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
	cfg := settings.Defaults()
	cfg.Language = *lang
	cfg.Plugins[plugins.Knowledge] = settings.PluginConfig{Enabled: *knowledge}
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
	if *knowledge {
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
func configuration(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	var values map[string]any
	if err = json.Unmarshal(raw, &values); err != nil {
		return err
	}
	if len(args) == 0 {
		scanner := bufio.NewScanner(in)
		key, err := ask(scanner, out, localized(p, "Setting path (language, engines.codex.model, ...)", "配置项（language、engines.codex.model 等）"), "language")
		if err != nil {
			return err
		}
		value, err := ask(scanner, out, localized(p, "Value (JSON or text)", "新值（JSON 或文字）"), "")
		if err != nil {
			return err
		}
		return setConfig(p, cfg, values, key, value, out)
	}
	switch args[0] {
	case "show":
		if len(args) > 2 || len(args) == 2 && args[1] != "--effective" {
			return errors.New("config show [--effective]")
		}
		source := "defaults"
		if _, err = os.Stat(p.Config()); err == nil {
			source = p.Config()
		}
		if len(args) == 2 {
			return printJSON(out, map[string]any{"source": source, "values": values, "precedence": []string{"defaults", "settings/config.json", "task override (existing session binding preserved)"}})
		}
		return printJSON(out, values)
	case "get":
		if len(args) != 2 {
			return errors.New("config get KEY")
		}
		v, err := lookup(values, args[1])
		if err != nil {
			return err
		}
		return printJSON(out, v)
	case "set":
		if len(args) != 3 {
			return errors.New("config set KEY VALUE")
		}
		return setConfig(p, cfg, values, args[1], args[2], out)
	case "check":
		if err = settings.Validate(cfg); err != nil {
			return err
		}
		fmt.Fprintln(out, localized(p, "Configuration valid", "配置有效"))
		return nil
	case "edit":
		editor := os.Getenv("VISUAL")
		if editor == "" {
			editor = os.Getenv("EDITOR")
		}
		if editor == "" {
			fmt.Fprintln(out, workspace.FileLink(p.Config()))
			return nil
		}
		if strings.ContainsAny(editor, "\r\n") {
			return errors.New("invalid editor")
		}
		cmd := exec.Command(editor, p.Config())
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		return cmd.Run()
	default:
		return errors.New("config get|set|show|check|edit")
	}
}
func lookup(values map[string]any, key string) (any, error) {
	parts := strings.Split(key, ".")
	var cur any = values
	for _, part := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("not an object: %s", key)
		}
		cur, ok = m[part]
		if !ok {
			return nil, fmt.Errorf("unknown setting: %s", key)
		}
	}
	return cur, nil
}
func setConfig(p workspace.Paths, old settings.Config, values map[string]any, key, raw string, out io.Writer) error {
	if key == "plugins.knowledge.enabled" || key == "plugins.knowledge.maintenance" {
		var enabled, maintenance = old.Plugins[plugins.Knowledge].Enabled, old.Plugins[plugins.Knowledge].Maintenance
		var value bool
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			return errors.New(localized(p, "Expected true or false", "请输入 true 或 false"))
		}
		if key == "plugins.knowledge.enabled" {
			enabled = value
			if !enabled {
				maintenance = false
			}
		} else {
			maintenance = value
		}
		if err := plugins.SetKnowledge(p, enabled, maintenance); err != nil {
			return err
		}
		return configSaved(p, key, out)
	}
	parts := strings.Split(key, ".")
	cur := values
	for _, part := range parts[:len(parts)-1] {
		if part == "" {
			return errors.New("empty setting path")
		}
		if cur[part] == nil {
			cur[part] = map[string]any{}
		}
		next, ok := cur[part].(map[string]any)
		if !ok {
			return fmt.Errorf("not an object: %s", part)
		}
		cur = next
	}
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		value = raw
	}
	cur[parts[len(parts)-1]] = value
	data, err := json.Marshal(values)
	if err != nil {
		return err
	}
	var cfg settings.Config
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&cfg); err != nil {
		return err
	}
	if err = settings.Validate(cfg); err != nil {
		return err
	}
	before, after := old.Plugins[plugins.Knowledge], cfg.Plugins[plugins.Knowledge]
	if before != after {
		if err := plugins.SetKnowledge(p, after.Enabled, after.Maintenance); err != nil {
			return err
		}
		return configSaved(p, key, out)
	}
	if old.Language != cfg.Language {
		if err = templates.CheckLanguageChange(p); err != nil {
			return err
		}
	}
	if err = settings.Save(p, cfg); err != nil {
		return err
	}
	if old.Language != cfg.Language {
		if err = templates.Language(p, cfg.Language); err != nil {
			if restoreErr := settings.Save(p, old); restoreErr != nil {
				return fmt.Errorf("language template: %v; restore settings: %w", err, restoreErr)
			}
			return err
		}
	}
	return configSaved(p, key, out)
}

func watcherStatus(p workspace.Paths) (string, error) {
	guard, err := lock.Acquire(filepath.Join(p.Root, ".state", "watcher.lock"))
	if err == nil {
		guard.Close()
		return "stopped", nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.Errno(33)) {
		return "running", nil
	}
	return "", err
}

func configSaved(p workspace.Paths, key string, out io.Writer) error {
	fmt.Fprintf(out, localized(p, "Saved: %s\n%s\n", "已保存：%s\n%s\n"), key, settings.ChangeMessage(language(p), key))
	status, err := watcherStatus(p)
	if err != nil {
		return err
	}
	if status == "running" {
		fmt.Fprintln(out, localized(p, "Watcher running; it will validate this change on its next scan. See inbox status for acknowledgement.", "监视进程正在运行，下次扫描会校验这次改动；可用 inbox status 查看读取结果。"))
	} else {
		fmt.Fprintln(out, localized(p, "Watcher stopped; this takes effect after it starts.", "监视进程未运行，启动后才会采用这次改动。"))
	}
	return nil
}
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
		fmt.Fprintln(out, localized(p, "INFO: unattended execution is off", "提示：无人值守执行已关闭"))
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
func readText(args []string, in io.Reader) (string, error) {
	if len(args) > 0 {
		return strings.Join(args, " "), nil
	}
	data, err := io.ReadAll(io.LimitReader(in, 8<<20))
	return strings.TrimSpace(string(data)), err
}
func submit(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("submit", flag.ContinueOnError)
	id := fs.String("id", "", "task name")
	project := fs.String("project", "", "project name")
	model := fs.String("model", "", "agent/model override")
	plugin := fs.String("plugin", "", "built-in plugin ID")
	if err := fs.Parse(args); err != nil {
		return err
	}
	text, err := readText(fs.Args(), in)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return errors.New(localized(p, "Request is empty", "委托为空"))
	}
	if *plugin != "" {
		cfg, err := settings.Load(p)
		if err != nil {
			return err
		}
		if !plugins.Enabled(cfg, *plugin) {
			return fmt.Errorf(localized(p, "Plugin %s is unavailable", "插件 %s 不可用"), *plugin)
		}
	}
	if *id == "" {
		*id = workspace.NewID(text) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	if !workspace.SafeID(*id) {
		return errors.New(localized(p, "Invalid task name", "任务名无效"))
	}
	if err = p.Ensure(); err != nil {
		return err
	}
	// An exclusive inbox create prevents concurrent submissions from silently replacing one another.
	target := filepath.Join(p.Root, "inbox", *id+".md")
	f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	fields := map[string]string{"project": *project, "model": *model}
	if *plugin != "" {
		fields["plugin"] = *plugin
	}
	_, err = f.WriteString(workspace.Document(fields, text+"\n"))
	if err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	fmt.Fprintln(out, *id)
	return nil
}
func reply(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	if len(args) < 1 || !workspace.SafeID(args[0]) {
		return errors.New("reply ID TEXT")
	}
	text, err := readText(args[1:], in)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return errors.New(localized(p, "Reply is empty", "答复为空"))
	}
	path := filepath.Join(p.Task(args[0]), "receipt.md")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	head, answer := workspace.SplitAnswer(string(data))
	if head == string(data) {
		return errors.New(localized(p, "Receipt has no reply section", "回执没有答复区"))
	}
	if strings.TrimSpace(answer) != "" {
		return errors.New(localized(p, "A saved reply is still pending", "已存答复仍待收取"))
	}
	entries, err := os.ReadDir(filepath.Join(p.Task(args[0]), ".run", "reply-inbox"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(entries) > 0 {
		return errors.New(localized(p, "A queued reply is still pending", "已有排队答复，请稍后"))
	}
	if err = workspace.QueueReply(p.Task(args[0]), text); err != nil {
		return err
	}
	fmt.Fprintln(out, localized(p, "Reply queued", "答复已排队"))
	return nil
}

func pluginCommand(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "list" {
		return printJSON(out, plugins.Entries(cfg))
	}
	switch args[0] {
	case "enable", "disable":
		if len(args) != 2 || args[1] != plugins.Knowledge {
			return errors.New("plugin enable|disable knowledge")
		}
		enabled := args[0] == "enable"
		if err := plugins.SetKnowledge(p, enabled, enabled && cfg.Plugins[plugins.Knowledge].Maintenance); err != nil {
			return err
		}
		fmt.Fprintln(out, localized(p, "Knowledge setting saved", "知识插件设置已保存"))
		return nil
	case "maintenance":
		if len(args) != 2 || args[1] != "on" && args[1] != "off" {
			return errors.New("plugin maintenance on|off")
		}
		if err := plugins.SetKnowledge(p, true, args[1] == "on"); err != nil {
			return err
		}
		fmt.Fprintln(out, localized(p, "Maintenance setting saved", "自动整理设置已保存"))
		return nil
	case "recall", "update":
		if args[0] == "update" && len(args) != 1 {
			return errors.New("plugin update")
		}
		query := strings.Join(args[1:], " ")
		if args[0] == "recall" && query == "" {
			data, err := io.ReadAll(io.LimitReader(in, 8<<20))
			if err != nil {
				return err
			}
			query = strings.TrimSpace(string(data))
		}
		title, body, err := plugins.Request(p, cfg, args[0], query)
		if err != nil {
			return err
		}
		id := workspace.NewID(title) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		return submit(p, []string{"--plugin", plugins.Knowledge, "--id", id, body}, strings.NewReader(""), out)
	default:
		return errors.New("plugin list|enable|disable|recall|update|maintenance")
	}
}
