package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func useColor(out io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := out.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func statusBadge(status, fault string, color bool) string {
	symbol, code := "·", ""
	switch {
	case fault != "":
		symbol, code = "✕", "31"
	case status == "needs-you" || status == "your-todo":
		symbol, code = "●", "33"
	case status == "review":
		symbol, code = "✓", "32"
	case status == "running":
		symbol, code = "◐", "36"
	case status == "later":
		symbol, code = "○", "90"
	case status == "closed":
		symbol, code = "·", "90"
	}
	label := fmt.Sprintf("%s %-9s", symbol, status)
	if color && code != "" {
		return "\x1b[" + code + "m" + label + "\x1b[0m"
	}
	return label
}

func statusRank(status, fault string) int {
	if fault != "" {
		return 0
	}
	switch status {
	case "needs-you", "your-todo":
		return 1
	case "review":
		return 2
	case "running":
		return 3
	case "later":
		return 4
	case "closed":
		return 5
	default:
		return 6
	}
}

func listCommand(p workspace.Paths, args []string, out io.Writer) error {
	lang := language(p)
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	jsonOutput := fs.Bool("json", false, i18n.T(lang, "cli.task.flag.json"))
	showAll := fs.Bool("all", false, i18n.T(lang, "cli.task.flag.all"))
	project := fs.String("project", "", i18n.T(lang, "cli.task.flag.project"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("list [--all] [--project NAME] [--json]")
	}
	tasks, err := workspace.List(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New(i18n.T(lang, "cli.init_required"))
		}
		return err
	}
	filtered := make([]workspace.Task, 0, len(tasks))
	for _, task := range tasks {
		if !*showAll && !*jsonOutput && task.Status == "closed" {
			continue
		}
		if *project != "" && workspace.NormalizeProject(task.Meta.Project) != *project && task.Meta.Project != *project {
			continue
		}
		filtered = append(filtered, task)
	}
	if *jsonOutput {
		return printJSON(out, filtered)
	}
	sort.Slice(filtered, func(i, j int) bool {
		ri, rj := statusRank(filtered[i].Status, filtered[i].Meta.Fault), statusRank(filtered[j].Status, filtered[j].Meta.Fault)
		if ri != rj {
			return ri < rj
		}
		if cmp := workspace.CompareTimestamps(filtered[i].Meta.Updated, filtered[j].Meta.Updated); cmp != 0 {
			return cmp > 0
		}
		return filtered[i].ID < filtered[j].ID
	})
	if len(filtered) == 0 {
		fmt.Fprintln(out, i18n.T(lang, "cli.task.list.empty"))
		return nil
	}
	color := useColor(out)
	cfg, _ := settings.Load(p)
	for _, task := range filtered {
		name := task.ID
		if task.Meta.Title != "" && task.Meta.Title != task.ID {
			name = task.Meta.Title + " (" + task.ID + ")"
		}
		proj := workspace.NormalizeProject(task.Meta.Project)
		target := workspace.ViewTarget(p, cfg.ViewStyle, task.ID, task.Status, task.Meta)
		fmt.Fprintf(out, "%s  %-14s  %-34s  %s\n", statusBadge(task.Status, task.Meta.Fault, color), proj, name, workspace.FileLink(target))
	}
	return nil
}

func projectsCommand(p workspace.Paths, args []string, out io.Writer) error {
	lang := language(p)
	fs := flag.NewFlagSet("projects", flag.ContinueOnError)
	jsonOutput := fs.Bool("json", false, i18n.T(lang, "cli.task.flag.json"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("projects [--json]")
	}
	projects, err := workspace.ListProjects(p)
	if err != nil {
		return err
	}
	if *jsonOutput {
		return printJSON(out, projects)
	}
	if len(projects) == 0 {
		fmt.Fprintln(out, i18n.T(lang, "cli.task.projects.empty"))
		return nil
	}
	fmt.Fprintf(out, "%-18s %6s %8s %9s %9s  %s\n", "PROJECT", "ACTIVE", "ARCHIVED", "ARTIFACTS", "KNOWLEDGE", "INDEX")
	for _, proj := range projects {
		fmt.Fprintf(out, "%-18s %6d %8d %9d %9d  %s\n",
			proj.Name, proj.ActiveCount, proj.ArchivedCount, proj.ArtifactCount, proj.KnowledgeCount,
			workspace.FileLink(proj.IndexPath))
	}
	return nil
}

func archiveCommand(p workspace.Paths, args []string, out io.Writer) error {
	lang := language(p)
	fs := flag.NewFlagSet("archive", flag.ContinueOnError)
	jsonOutput := fs.Bool("json", false, i18n.T(lang, "cli.task.flag.json"))
	project := fs.String("project", "", i18n.T(lang, "cli.task.flag.project"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return errors.New("archive [--project NAME] [--json]")
	}
	tasks, err := workspace.List(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New(i18n.T(lang, "cli.init_required"))
		}
		return err
	}
	archived := make([]workspace.Task, 0)
	for _, task := range tasks {
		if task.Status != "closed" || task.Meta.IsSubtask() {
			continue
		}
		if *project != "" && workspace.NormalizeProject(task.Meta.Project) != *project && task.Meta.Project != *project {
			continue
		}
		archived = append(archived, task)
	}
	sort.Slice(archived, func(i, j int) bool {
		if cmp := workspace.CompareTimestamps(archived[i].Meta.Updated, archived[j].Meta.Updated); cmp != 0 {
			return cmp > 0
		}
		return archived[i].ID < archived[j].ID
	})
	if *jsonOutput {
		return printJSON(out, archived)
	}
	if len(archived) == 0 {
		fmt.Fprintln(out, i18n.T(lang, "cli.task.archive.empty"))
		return nil
	}
	cfg, _ := settings.Load(p)
	for _, task := range archived {
		date := task.Meta.Updated
		if len(date) >= 10 {
			date = date[:10]
		} else if info, err := os.Stat(filepath.Join(task.Path, "receipt.md")); err == nil {
			date = info.ModTime().Format("2006-01-02")
		}
		name := task.ID
		if task.Meta.Title != "" {
			name = task.Meta.Title
		}
		proj := workspace.NormalizeProject(task.Meta.Project)
		target := workspace.ViewTarget(p, cfg.ViewStyle, task.ID, task.Status, task.Meta)
		fmt.Fprintf(out, "%-10s  %-14s  %-34s  %s\n", date, proj, name, workspace.FileLink(target))
	}
	return nil
}

func searchCommand(p workspace.Paths, args []string, out io.Writer) error {
	lang := language(p)
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	jsonOutput := fs.Bool("json", false, i18n.T(lang, "cli.task.flag.json"))
	project := fs.String("project", "", i18n.T(lang, "cli.task.flag.project"))
	if err := fs.Parse(args); err != nil {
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
		proj := workspace.NormalizeProject(match.Project)
		fmt.Fprintf(out, "%s  [%s]  (%s)  %s\n%s\n%s\n\n", match.ID, match.Status, proj, match.Title, match.Excerpt, workspace.FileLink(filepath.Join(match.Path, "receipt.md")))
	}
	if len(matches) == 0 {
		fmt.Fprintln(out, i18n.T(lang, "cli.task.search.empty"))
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
	lang := language(p)
	fs := flag.NewFlagSet("submit", flag.ContinueOnError)
	id := fs.String("id", "", i18n.T(lang, "cli.task.flag.id"))
	project := fs.String("project", "", i18n.T(lang, "cli.task.flag.submit_project"))
	engine := fs.String("engine", "", "harness name")
	model := fs.String("model", "", i18n.T(lang, "cli.task.flag.model"))
	effort := fs.String("effort", "", "reasoning effort")
	parent := fs.String("parent", "", "parent task ID")
	plugin := fs.String("plugin", "", i18n.T(lang, "cli.task.flag.plugin"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	text, err := readText(fs.Args(), in)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return errors.New(i18n.T(lang, "cli.task.submit.empty"))
	}
	if *parent != "" && !workspace.SafeID(*parent) {
		return errors.New(i18n.T(lang, "cli.task.submit.invalid_name"))
	}
	if *plugin != "" {
		cfg, err := settings.Load(p)
		if err != nil {
			return err
		}
		if !plugins.EnabledInWorkspace(p, cfg, *plugin) {
			return errors.New(i18n.Tf(lang, "cli.task.submit.plugin_unavailable", *plugin))
		}
	}
	if *id == "" {
		suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
		base := workspace.NewID(text)
		maxBase := 55 - len(suffix) - 1
		if maxBase > 0 && len(base) > maxBase {
			base = strings.TrimRight(base[:maxBase], "-")
			if base == "" {
				base = "task"
			}
		}
		*id = base + "-" + suffix
	}
	if !workspace.SafeID(*id) {
		return errors.New(i18n.T(lang, "cli.task.submit.invalid_name"))
	}
	if err = p.Ensure(); err != nil {
		return err
	}
	// An exclusive queue create prevents concurrent submissions from silently replacing one another.
	target := filepath.Join(p.Queue(), *id+".md")
	f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	fields := map[string]string{"id": *id, "project": *project, "model": *model}
	if strings.TrimSpace(*engine) != "" {
		fields["engine"] = strings.TrimSpace(*engine)
	}
	if strings.TrimSpace(*effort) != "" {
		fields["effort"] = strings.TrimSpace(*effort)
	}
	if strings.TrimSpace(*parent) != "" {
		fields["parent"] = strings.TrimSpace(*parent)
	}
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
	lang := language(p)
	if len(args) < 1 || !workspace.SafeID(args[0]) {
		return errors.New("reply ID TEXT")
	}
	text, err := readText(args[1:], in)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return errors.New(i18n.T(lang, "cli.task.reply.empty"))
	}
	path := filepath.Join(p.Task(args[0]), "receipt.md")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	head, answer := workspace.SplitAnswer(string(data))
	if head == string(data) {
		return errors.New(i18n.T(lang, "cli.task.reply.no_section"))
	}
	if strings.TrimSpace(answer) != "" {
		return errors.New(i18n.T(lang, "cli.task.reply.saved_pending"))
	}
	entries, err := os.ReadDir(filepath.Join(p.Task(args[0]), ".run", "reply-inbox"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(entries) > 0 {
		return errors.New(i18n.T(lang, "cli.task.reply.queued_pending"))
	}
	if err = workspace.QueueReply(p.Task(args[0]), text); err != nil {
		return err
	}
	fmt.Fprintln(out, i18n.T(lang, "cli.task.reply.queued"))
	return nil
}

func showCommand(p workspace.Paths, args []string, out io.Writer) error {
	lang := language(p)
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	pathOnly := fs.Bool("path", false, i18n.T(lang, "cli.task.flag.path"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || !workspace.SafeID(fs.Arg(0)) {
		return errors.New("show [--path] ID")
	}
	id := fs.Arg(0)
	receiptPath := filepath.Join(p.Task(id), "receipt.md")
	data, err := os.ReadFile(receiptPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New(i18n.Tf(lang, "cli.task.not_found", id))
		}
		return err
	}
	if *pathOnly {
		cfg, _ := settings.Load(p)
		meta, _ := workspace.ReadMeta(p.Task(id))
		target := workspace.ViewTarget(p, cfg.ViewStyle, id, workspace.Status(string(data)), meta)
		fmt.Fprintln(out, target)
		return nil
	}
	_, err = out.Write(data)
	if err == nil && len(data) > 0 && data[len(data)-1] != '\n' {
		_, err = fmt.Fprintln(out)
	}
	return err
}

func closeCommand(p workspace.Paths, args []string, out io.Writer) error {
	lang := language(p)
	if len(args) != 1 || !workspace.SafeID(args[0]) {
		return errors.New("close ID")
	}
	id := args[0]
	path := filepath.Join(p.Task(id), "receipt.md")
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New(i18n.Tf(lang, "cli.task.not_found", id))
		}
		return err
	}
	head, answer := workspace.SplitAnswer(string(data))
	if head == string(data) {
		return errors.New(i18n.T(lang, "cli.task.reply.no_section"))
	}
	if strings.TrimSpace(answer) != "" {
		return errors.New(i18n.T(lang, "cli.task.reply.saved_pending"))
	}
	entries, err := os.ReadDir(filepath.Join(p.Task(id), ".run", "reply-inbox"))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(entries) > 0 {
		return errors.New(i18n.T(lang, "cli.task.reply.queued_pending"))
	}
	if err = workspace.QueueReply(p.Task(id), "close"); err != nil {
		return err
	}
	fmt.Fprintln(out, i18n.T(lang, "cli.task.close.queued"))
	return nil
}
