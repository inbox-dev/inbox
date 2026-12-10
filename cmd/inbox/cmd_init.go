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

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/importer"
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
		return i18n.T(lang, "cli.init.detected_none")
	}
	parts := make([]string, 0, len(found))
	for _, item := range found {
		parts = append(parts, fmt.Sprintf("%s (%s)", item.ID, item.Path))
	}
	return i18n.Tf(lang, "cli.init.detected_list", strings.Join(parts, i18n.T(lang, "cli.init.detected_sep")))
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
	initLang := language(p)
	supportedChoices := strings.Join(i18n.Supported(), "/")
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	yes := fs.Bool("yes", false, i18n.T(initLang, "cli.init.flag.yes"))
	lang := fs.String("language", i18n.DefaultLocale, i18n.Tf(initLang, "cli.init.flag.language", supportedChoices))
	project := fs.String("project", "", i18n.T(initLang, "cli.init.flag.project"))
	engine := fs.String("engine", "", i18n.T(initLang, "cli.init.flag.engine"))
	model := fs.String("model", "", i18n.T(initLang, "cli.init.flag.model"))
	unattended := fs.Bool("unattended", false, i18n.T(initLang, "cli.init.flag.unattended"))
	knowledge := fs.Bool("knowledge", false, i18n.T(initLang, "cli.init.flag.knowledge"))
	dreaming := fs.Bool("dreaming", false, i18n.T(initLang, "cli.init.flag.dreaming"))
	noWelcome := fs.Bool("no-welcome", false, i18n.T(initLang, "cli.init.flag.no_welcome"))
	client := fs.String("client", "none", i18n.T(initLang, "cli.init.flag.client"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if _, err := os.Stat(p.Config()); err == nil {
		return errors.New(i18n.T(initLang, "cli.init.already_configured"))
	}
	explicitEngine := false
	explicitUnattended := false
	explicitClient := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "engine":
			explicitEngine = true
		case "unattended":
			explicitUnattended = true
		case "client":
			explicitClient = true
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
	var err error
	scanner := bufio.NewScanner(in)
	if !*yes {
		printBanner(out, *lang)
		if *lang, err = ask(scanner, out, i18n.Tf(*lang, "cli.init.prompt.language", supportedChoices), *lang); err != nil {
			return err
		}
		*lang = strings.ToLower(strings.TrimSpace(*lang))
		fmt.Fprintln(out, formatDetectedCLIs(detected, *lang))
		if *engine, err = ask(scanner, out, i18n.T(*lang, "cli.init.prompt.harness"), *engine); err != nil {
			return err
		}
		*engine = strings.ToLower(strings.TrimSpace(*engine))
	}
	enableDreaming := *knowledge || *dreaming
	cfg := settings.Defaults()
	cfg.Language = *lang
	cfg.Plugins[plugins.Dreaming] = settings.PluginConfig{Enabled: enableDreaming}
	cfg.DefaultExecutor = *engine
	cfg.Projects = map[string]string{}
	if strings.TrimSpace(*project) != "" {
		absolute, absErr := filepath.Abs(*project)
		if absErr != nil {
			return absErr
		}
		cfg.Projects[importer.SuggestProjectName(absolute, nil)] = absolute
	}
	if *model != "" {
		e, ok := cfg.Engines[*engine]
		if !ok {
			return errors.New(i18n.T(*lang, "cli.init.err.unknown_harness"))
		}
		e.Model = *model
		cfg.Engines[*engine] = e
	}
	if !*yes {
		e, ok := cfg.Engines[*engine]
		if !ok {
			return errors.New(i18n.T(*lang, "cli.init.err.unknown_harness"))
		}
		if e.Model, err = askOptional(scanner, out, i18n.T(*lang, "cli.init.prompt.model"), e.Model); err != nil {
			return err
		}
		cfg.Engines[*engine] = e
		defaultUnattended := "yes"
		if explicitUnattended && !*unattended {
			defaultUnattended = "no"
		}
		permission, err := ask(scanner, out, i18n.T(*lang, "cli.init.prompt.unattended"), defaultUnattended)
		if err != nil {
			return err
		}
		allowed, ok := parseYesNo(permission)
		if !ok {
			return errors.New(i18n.T(*lang, "cli.init.err.yes_no"))
		}
		cfg.Unattended = allowed
	} else if explicitUnattended {
		cfg.Unattended = *unattended
	}
	selectedClient, err := resolveInitClient(scanner, out, *lang, !*yes, explicitClient, *client)
	if err != nil {
		return err
	}
	if err = writeInitWorkspace(p, cfg, enableDreaming, *noWelcome); err != nil {
		return err
	}
	installInitClient(p, selectedClient, cfg.Language, out)
	printInitSummary(out, p, cfg, detected)
	return nil
}

func writeInitWorkspace(p workspace.Paths, cfg settings.Config, enableDreaming, noWelcome bool) error {
	if err := settings.Validate(cfg); err != nil {
		return err
	}
	if err := p.Ensure(); err != nil {
		return err
	}
	if enableDreaming {
		if err := os.MkdirAll(p.ProjectKnowledge(workspace.DefaultProjectDir), 0700); err != nil {
			return err
		}
	}
	if err := settings.Save(p, cfg); err != nil {
		return err
	}
	if err := templates.Install(p, cfg.Language, cfg); err != nil {
		return err
	}
	vscodeFile := filepath.Join(p.Root, ".vscode", "settings.json")
	if _, statErr := os.Lstat(vscodeFile); errors.Is(statErr, os.ErrNotExist) {
		if err := workspace.AtomicWrite(vscodeFile, []byte(vscodeWorkspaceSettings), 0644); err != nil {
			return err
		}
	}
	if !noWelcome {
		if err := installWelcomeTask(p, cfg); err != nil {
			return err
		}
	}
	return workspace.SyncViews(p, cfg.ViewStyle)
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
	lang := cfg.Language
	fmt.Fprintf(out, "\n%s\n", i18n.Tf(lang, "cli.init.summary.ready", p.Root))
	if runtime.GOOS == "windows" {
		fmt.Fprintln(out, i18n.T(lang, "cli.init.summary.windows_note"))
	}
	fmt.Fprintf(out, "\n%s\n", i18n.T(lang, "cli.init.summary.next_steps"))
	step := 1
	if !selectedInstalled {
		fmt.Fprintf(out, "  %d. %s\n", step, i18n.Tf(lang, "cli.init.summary.step.install", cfg.DefaultExecutor))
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
		fmt.Fprintf(out, "  %d. %s\n", step, i18n.Tf(lang, "cli.init.summary.step.welcome_windows", prefix, prefix))
	} else {
		fmt.Fprintf(out, "  %d. %s\n", step, i18n.Tf(lang, "cli.init.summary.step.welcome_unix", prefix))
	}
	step++
	if len(cfg.Projects) == 0 {
		fmt.Fprintf(out, "  %d. %s projects import   (or: %s projects add <repo-path>)\n", step, prefix, prefix)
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
		Engine:  cfg.DefaultExecutor,
		Started: now,
		Updated: now,
	}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		return err
	}
	requestBody := i18n.T(cfg.Language, "cli.init.welcome.request") + "\n"
	conclusion, err := i18n.RenderTemplate(cfg.Language, "welcome.md", struct {
		DefaultProject string
	}{DefaultProject: workspace.DefaultProjectDir})
	if err != nil {
		return err
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte(workspace.Document(map[string]string{}, requestBody)), 0644); err != nil {
		return err
	}
	receipt := workspace.Receipt("needs-you", cfg.Language, conclusion)
	return workspace.AtomicWrite(filepath.Join(taskDir, "receipt.md"), []byte(receipt), 0644)
}
