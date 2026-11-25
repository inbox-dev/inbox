package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func listCommand(p workspace.Paths, args []string, out io.Writer) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "--json" {
		return errors.New("list [--json]")
	}
	tasks, err := workspace.List(p)
	if err != nil {
		return err
	}
	if len(args) == 1 {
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
}

func searchCommand(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	jsonOutput := fs.Bool("json", false, "return matches as JSON")
	project := fs.String("project", "", "limit to a project")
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
		fmt.Fprintf(out, "%s  [%s]  %s\n%s\n%s\n\n", match.ID, match.Status, match.Title, match.Excerpt, workspace.FileLink(filepath.Join(match.Path, "receipt.md")))
	}
	if len(matches) == 0 {
		fmt.Fprintln(out, localized(p, "No matching tasks, including archived history.", "没有匹配的任务（已包含归档历史）。"))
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
		if !plugins.EnabledInWorkspace(p, cfg, *plugin) {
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
