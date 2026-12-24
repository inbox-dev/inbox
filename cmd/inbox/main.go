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
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/runner"
	"github.com/inbox-dev/inbox/internal/service"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/templates"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var version = "0.1.0-dev"

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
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
	return dispatchCommand(p, args, in, out, errOut)
}

func dispatchCommand(p workspace.Paths, args []string, in io.Reader, out, errOut io.Writer) error {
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
		return doctorCommand(p, args[1:], out)
	case "run":
		return runCommand(p, args[1:], errOut)
	case "api":
		return apiCommand(p, args[1:], in, out)
	case "list":
		return listCommand(p, args[1:], out)
	case "projects":
		return projectsCommand(p, args[1:], in, out)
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
			return errors.New("hook session-start|stop|pre-tool-use")
		}
		return runner.HandleHook(p, args[1], in, out)
	case "subtask":
		return subtaskCommand(p, args[1:], in, out)
	case "submit":
		return submit(p, args[1:], in, out)
	case "show":
		return showCommand(p, args[1:], out)
	case "reply":
		return reply(p, args[1:], in, out)
	case "close":
		return closeCommand(p, args[1:], out)
	case "pin":
		return pinCommand(p, args[1:], out)
	case "idea":
		return ideaCommand(p, args[1:], out)
	case "service":
		return serviceCommand(p, args[1:], out)
	case "update":
		return updateCommand(p, args[1:], out)
	case "models":
		return modelsCommand(p, args[1:], out)
	case "client":
		return clientCommand(p, args[1:], out)
	case "remote":
		return remoteCommand(p, args[1:], in, out)
	default:
		return errors.New(i18n.Tf(language(p), "cli.unknown_command", args[0]))
	}
}

func runCommand(p workspace.Paths, args []string, errOut io.Writer) error {
	lang := language(p)
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	once := fs.Bool("once", false, i18n.T(lang, "cli.run.flag.once"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(fs.Args()) > 0 {
		return errors.New(i18n.T(lang, "cli.run.unexpected_args"))
	}
	if _, err := settings.Load(p); err != nil {
		return err
	}
	if _, err := os.Stat(p.Config()); err != nil {
		return errors.New(i18n.T(lang, "cli.init_required"))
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
	lang := language(p)
	var notice settings.ConfigStatus
	if raw, err := os.ReadFile(filepath.Join(p.State(), "config-status.json")); err == nil {
		if err := json.Unmarshal(raw, &notice); err != nil {
			return err
		}
		values["config"], values["config_state"], values["config_updated"] = notice.Message, notice.State, notice.Updated
		if settings.ConfigSourceHash(p.Config()) != notice.SourceHash {
			values["config_state"] = "pending"
			values["config"] = i18n.T(lang, "cli.status.config_pending")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if status == "stopped" {
		values["config_state"] = "stopped"
		values["config"] = i18n.T(lang, "cli.status.config_stopped")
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
		return i18n.Normalize(cfg.Language)
	}
	// Keep the last chosen language even when another config field is malformed.
	var choice struct {
		Language string `json:"language"`
	}
	if data, err := os.ReadFile(p.Config()); err == nil && json.Unmarshal(data, &choice) == nil && i18n.IsSupported(choice.Language) {
		return choice.Language
	}
	return i18n.DefaultLocale
}

func help(out io.Writer, lang string) {
	printBanner(out, lang)
	fmt.Fprint(out, i18n.Template(lang, "help.txt"))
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
