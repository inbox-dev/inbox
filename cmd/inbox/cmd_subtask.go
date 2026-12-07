package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var subtaskSessionBlockRE = regexp.MustCompile(`(?s)<!-- inbox-session:start -->.*?<!-- inbox-session:end -->\n?`)

type subtaskSpawnResult struct {
	ID          string `json:"id"`
	Parent      string `json:"parent"`
	Project     string `json:"project,omitempty"`
	Engine      string `json:"engine,omitempty"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	QueuePath   string `json:"queue_path"`
	ReceiptPath string `json:"receipt_path"`
}

type subtaskWaitResult struct {
	ID          string          `json:"id"`
	Parent      string          `json:"parent,omitempty"`
	Status      string          `json:"status"`
	Fault       string          `json:"fault,omitempty"`
	Engine      string          `json:"engine,omitempty"`
	Model       string          `json:"model,omitempty"`
	Effort      string          `json:"effort,omitempty"`
	Archived    bool            `json:"archived"`
	ReceiptPath string          `json:"receipt_path"`
	Conclusion  string          `json:"conclusion,omitempty"`
	Usage       json.RawMessage `json:"usage,omitempty"`
}

func subtaskCommand(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(out, `inbox subtask — explicit Inbox subtask orchestration

  subtask spawn [--id NAME] [--parent ID] [--project NAME] [--engine NAME] [--model NAME] [--effort LEVEL] [--file PATH] [--json] [TEXT]
  subtask wait  [--parent ID] [--archive=true] [--timeout 30m] [--poll 500ms] [--json] [ID ...]
  subtask list  [--parent ID] [--json]
`)
		return nil
	}
	switch args[0] {
	case "spawn":
		return subtaskSpawnCommand(p, args[1:], in, out)
	case "wait":
		return subtaskWaitCommand(p, args[1:], out)
	case "list":
		return subtaskListCommand(p, args[1:], out)
	default:
		return fmt.Errorf("unknown subtask subcommand %q (expected spawn, wait, or list)", args[0])
	}
}

func resolveParentTaskID(explicit string) string {
	if id := strings.TrimSpace(explicit); id != "" {
		return id
	}
	if id := strings.TrimSpace(os.Getenv("INBOX_TASK_ID")); id != "" {
		return id
	}
	if dir := strings.TrimSpace(os.Getenv("INBOX_TASK_DIR")); dir != "" {
		return filepath.Base(filepath.Clean(dir))
	}
	return ""
}

func uniqueSubtaskID(p workspace.Paths, requested, text string) (string, error) {
	base := strings.TrimSpace(requested)
	if base != "" {
		if !workspace.SafeID(base) {
			return "", errors.New("invalid subtask id")
		}
		if _, err := os.Stat(p.Task(base)); errors.Is(err, os.ErrNotExist) {
			if _, qerr := os.Stat(filepath.Join(p.Queue(), base+".md")); errors.Is(qerr, os.ErrNotExist) {
				return base, nil
			}
		}
	} else {
		base = workspace.NewID(text)
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	maxBase := 55 - len(suffix) - 1
	if maxBase > 0 && len(base) > maxBase {
		base = strings.TrimRight(base[:maxBase], "-")
		if base == "" {
			base = "subtask"
		}
	}
	id := base + "-" + suffix
	if !workspace.SafeID(id) {
		return "", errors.New("invalid generated subtask id")
	}
	return id, nil
}

func subtaskSpawnCommand(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	lang := language(p)
	fs := flag.NewFlagSet("subtask spawn", flag.ContinueOnError)
	idFlag := fs.String("id", "", i18n.T(lang, "cli.task.flag.id"))
	parentFlag := fs.String("parent", "", "parent task ID (defaults to INBOX_TASK_ID)")
	projectFlag := fs.String("project", "", i18n.T(lang, "cli.task.flag.submit_project"))
	engineFlag := fs.String("engine", "", "harness override")
	modelFlag := fs.String("model", "", i18n.T(lang, "cli.task.flag.model"))
	effortFlag := fs.String("effort", "", "reasoning effort override")
	fileFlag := fs.String("file", "", "read request body from file")
	jsonOut := fs.Bool("json", false, i18n.T(lang, "cli.task.flag.json"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	parent := resolveParentTaskID(*parentFlag)
	if parent == "" || !workspace.SafeID(parent) {
		return errors.New("parent task ID is required (pass --parent ID or run inside an Inbox task)")
	}
	text, err := readSubtaskBody(*fileFlag, fs.Args(), in)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		return errors.New(i18n.T(lang, "cli.task.submit.empty"))
	}
	if err := p.Ensure(); err != nil {
		return err
	}
	project := strings.TrimSpace(*projectFlag)
	if project == "" {
		if pmeta, rerr := workspace.ReadMeta(p.Task(parent)); rerr == nil && strings.TrimSpace(pmeta.Project) != "" {
			project = strings.TrimSpace(pmeta.Project)
		}
	}
	id, err := uniqueSubtaskID(p, *idFlag, text)
	if err != nil {
		return err
	}
	if id == parent {
		return fmt.Errorf("subtask id %q cannot match parent task id", id)
	}
	target, err := enqueueSubtaskFile(p, id, parent, project, *engineFlag, *modelFlag, *effortFlag, text)
	if err != nil {
		return err
	}
	// Record early on parent so `subtask list/wait --parent` can track it even before intake ticks.
	_ = workspace.RecordSubtask(p.Task(parent), id)

	cfg, err := settings.Load(p)
	if err != nil {
		cfg = settings.Defaults()
	}
	effEngine, effModel, effEffort := cfg.ResolveTaskModel(*engineFlag, *modelFlag, *effortFlag, true)
	if *jsonOut {
		return printJSON(out, subtaskSpawnResult{
			ID: id, Parent: parent, Project: project,
			Engine: effEngine, Model: effModel, Effort: effEffort,
			QueuePath: target, ReceiptPath: filepath.Join(p.Task(id), "receipt.md"),
		})
	}
	fmt.Fprintln(out, id)
	return nil
}

func readSubtaskBody(fileFlag string, args []string, in io.Reader) (string, error) {
	if p := strings.TrimSpace(fileFlag); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(raw)), nil
	}
	return readText(args, in)
}

func enqueueSubtaskFile(p workspace.Paths, id, parent, project, engine, model, effort, text string) (string, error) {
	target := filepath.Join(p.Queue(), id+".md")
	f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fields := map[string]string{"id": id, "parent": parent}
	if project != "" {
		fields["project"] = project
	}
	if v := strings.TrimSpace(engine); v != "" {
		fields["engine"] = v
	}
	if v := strings.TrimSpace(model); v != "" {
		fields["model"] = v
	}
	if v := strings.TrimSpace(effort); v != "" {
		fields["effort"] = v
	}
	if _, err := f.WriteString(workspace.Document(fields, text+"\n")); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	return target, nil
}

func subtaskWaitCommand(p workspace.Paths, args []string, out io.Writer) error {
	lang := language(p)
	fs := flag.NewFlagSet("subtask wait", flag.ContinueOnError)
	parentFlag := fs.String("parent", "", "wait for subtasks of this parent when no IDs are passed")
	archive := fs.Bool("archive", true, "automatically archive completed (review) subtasks after collecting results")
	timeout := fs.Duration("timeout", 30*time.Minute, "maximum time to wait (0 for no timeout)")
	poll := fs.Duration("poll", 500*time.Millisecond, "polling interval")
	jsonOut := fs.Bool("json", false, i18n.T(lang, "cli.task.flag.json"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	ids := fs.Args()
	if len(ids) == 0 {
		parent := resolveParentTaskID(*parentFlag)
		if parent == "" || !workspace.SafeID(parent) {
			return errors.New("provide subtask IDs or --parent ID")
		}
		refs, err := workspace.ReadSubtasks(p.Task(parent))
		if err != nil {
			return err
		}
		for _, ref := range refs {
			receiptPath := filepath.Join(p.Task(ref.ID), "receipt.md")
			if raw, rerr := os.ReadFile(receiptPath); rerr == nil && workspace.Status(string(raw)) == "closed" {
				continue
			}
			ids = append(ids, ref.ID)
		}
		if len(ids) == 0 {
			if *jsonOut {
				return printJSON(out, []subtaskWaitResult{})
			}
			fmt.Fprintln(out, "No pending subtasks.")
			return nil
		}
	}
	for _, id := range ids {
		if !workspace.SafeID(id) {
			return fmt.Errorf("invalid subtask id %q", id)
		}
	}
	results, err := waitForSubtasks(p, ids, *archive, *timeout, *poll)
	if err != nil {
		return err
	}

	ordered := make([]subtaskWaitResult, 0, len(ids))
	for _, id := range ids {
		ordered = append(ordered, results[id])
	}
	if *jsonOut {
		return printJSON(out, ordered)
	}
	for _, r := range ordered {
		state := r.Status
		if r.Archived && r.Status != "closed" {
			state += " -> archiving"
		}
		fmt.Fprintf(out, "=== Subtask %s [%s] ===\n", r.ID, state)
		if r.Model != "" || r.Effort != "" {
			fmt.Fprintf(out, "Model: %s/%s (%s)\n", r.Engine, r.Model, r.Effort)
		}
		fmt.Fprintf(out, "Receipt: %s\n", r.ReceiptPath)
		if r.Fault != "" {
			fmt.Fprintf(out, "Fault: %s\n", r.Fault)
		}
		if r.Conclusion != "" {
			fmt.Fprintf(out, "\n%s\n", r.Conclusion)
		}
		fmt.Fprintln(out)
	}
	return nil
}

func queueSubtaskClose(taskDir string) (bool, error) {
	entries, err := os.ReadDir(filepath.Join(taskDir, ".run", "reply-inbox"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if len(entries) > 0 {
		return false, nil
	}
	if err := workspace.QueueReply(taskDir, "close"); err != nil {
		return false, err
	}
	return true, nil
}

func buildSubtaskResult(id, receiptPath, status, raw string, meta workspace.Meta) subtaskWaitResult {
	_, body := workspace.ReadDocument(raw)
	head, _ := workspace.SplitAnswer(body)
	head = subtaskSessionBlockRE.ReplaceAllString(head, "")
	model := meta.ActiveModel
	if model == "" {
		model = meta.Model
	}
	effort := meta.ActiveEffort
	if effort == "" {
		effort = meta.Effort
	}
	return subtaskWaitResult{
		ID:          id,
		Parent:      meta.Parent,
		Status:      status,
		Fault:       meta.Fault,
		Engine:      meta.Engine,
		Model:       model,
		Effort:      effort,
		ReceiptPath: receiptPath,
		Conclusion:  strings.TrimSpace(head),
		Usage:       meta.Usage,
	}
}

func subtaskListCommand(p workspace.Paths, args []string, out io.Writer) error {
	lang := language(p)
	fs := flag.NewFlagSet("subtask list", flag.ContinueOnError)
	parentFlag := fs.String("parent", "", "parent task ID (defaults to INBOX_TASK_ID)")
	jsonOut := fs.Bool("json", false, i18n.T(lang, "cli.task.flag.json"))
	if err := fs.Parse(args); err != nil {
		return err
	}
	parent := resolveParentTaskID(*parentFlag)
	if parent == "" || !workspace.SafeID(parent) {
		return errors.New("parent task ID is required (pass --parent ID or run inside an Inbox task)")
	}
	refs, err := workspace.ReadSubtasks(p.Task(parent))
	if err != nil {
		return err
	}
	type item struct {
		ID          string `json:"id"`
		Status      string `json:"status"`
		Engine      string `json:"engine,omitempty"`
		Model       string `json:"model,omitempty"`
		Effort      string `json:"effort,omitempty"`
		Round       int    `json:"round"`
		Fault       string `json:"fault,omitempty"`
		ReceiptPath string `json:"receipt_path"`
	}
	items := make([]item, 0, len(refs))
	for _, ref := range refs {
		taskDir := p.Task(ref.ID)
		receiptPath := filepath.Join(taskDir, "receipt.md")
		status := "queued"
		if raw, rerr := os.ReadFile(receiptPath); rerr == nil {
			if st := workspace.Status(string(raw)); st != "" {
				status = st
			}
		}
		meta, _ := workspace.ReadMeta(taskDir)
		model := meta.ActiveModel
		if model == "" {
			model = meta.Model
		}
		effort := meta.ActiveEffort
		if effort == "" {
			effort = meta.Effort
		}
		items = append(items, item{
			ID:          ref.ID,
			Status:      status,
			Engine:      meta.Engine,
			Model:       model,
			Effort:      effort,
			Round:       meta.Round,
			Fault:       meta.Fault,
			ReceiptPath: receiptPath,
		})
	}
	if *jsonOut {
		return printJSON(out, items)
	}
	if len(items) == 0 {
		fmt.Fprintln(out, "No subtasks.")
		return nil
	}
	for _, it := range items {
		fmt.Fprintf(out, "%-10s  %-32s  %s/%s (%s)  %s\n", it.Status, it.ID, it.Engine, it.Model, it.Effort, it.ReceiptPath)
	}
	return nil
}
