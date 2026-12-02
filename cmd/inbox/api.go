package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/inbox-dev/inbox/internal/api"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func apiCommand(p workspace.Paths, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(out, `inbox api — Client Interface v1 JSON commands

  api workspace
  api projects
  api list [--status STATUS]
  api get TASK_ID
  api receipt TASK_ID
  api progress TASK_ID [--tail N]
  api submit [--id NAME] [--project NAME] [--goal NAME] [--parent ID] [--engine NAME] [--model NAME] [--effort LEVEL] [--plugin NAME] [TEXT]
  api reply TASK_ID [--expected-version SHA256] [TEXT]
  api action TASK_ID [--expected-version SHA256] stop|later|now|close|restore
  api attach [--task TASK_ID] [--name FILENAME] [--file PATH]
  api resolve-link --href HREF [--source PATH]
  api search [--project NAME] QUERY
  api events
`)
		return nil
	}
	svc := api.NewService(p, nil)
	switch args[0] {
	case "workspace":
		info, err := svc.Workspace()
		if err != nil {
			return err
		}
		return printJSON(out, info)
	case "projects":
		projects, err := svc.ListProjects()
		if err != nil {
			return err
		}
		return printJSON(out, map[string]any{"projects": projects})
	case "list":
		fs := flag.NewFlagSet("api list", flag.ContinueOnError)
		status := fs.String("status", "", "filter by task status")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		tasks, err := svc.ListTasks(*status)
		if err != nil {
			return err
		}
		return printJSON(out, map[string]any{"tasks": tasks})
	case "get":
		if len(args) != 2 {
			return errors.New("api get TASK_ID")
		}
		detail, err := svc.GetTask(args[1])
		if err != nil {
			return err
		}
		return printJSON(out, detail)
	case "receipt":
		if len(args) != 2 {
			return errors.New("api receipt TASK_ID")
		}
		view, err := svc.GetReceipt(args[1])
		if err != nil {
			return err
		}
		return printJSON(out, view)
	case "progress":
		fs := flag.NewFlagSet("api progress", flag.ContinueOnError)
		tail := fs.Int("tail", 200, "maximum lines to return")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("api progress [--tail N] TASK_ID")
		}
		view, err := svc.GetProgress(fs.Arg(0), *tail)
		if err != nil {
			return err
		}
		return printJSON(out, view)
	case "submit":
		fs := flag.NewFlagSet("api submit", flag.ContinueOnError)
		id := fs.String("id", "", "optional task ID")
		project := fs.String("project", "", "project name")
		goal := fs.String("goal", "", "goal name")
		parent := fs.String("parent", "", "parent task ID")
		engine := fs.String("engine", "", "harness name")
		model := fs.String("model", "", "model name")
		effort := fs.String("effort", "", "reasoning effort")
		pluginID := fs.String("plugin", "", "plugin id")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		text := strings.Join(fs.Args(), " ")
		if strings.TrimSpace(text) == "" {
			raw, err := io.ReadAll(in)
			if err != nil {
				return err
			}
			text = string(raw)
		}
		res, err := svc.SubmitTask(api.SubmitTaskRequest{
			ID:      *id,
			Text:    text,
			Project: *project,
			Goal:    *goal,
			Parent:  *parent,
			Engine:  *engine,
			Model:   *model,
			Effort:  *effort,
			Plugin:  *pluginID,
		})
		if err != nil {
			return err
		}
		return printJSON(out, res)
	case "reply":
		if len(args) < 2 {
			return errors.New("api reply TASK_ID [--expected-version SHA256] [TEXT]")
		}
		taskID := args[1]
		fs := flag.NewFlagSet("api reply", flag.ContinueOnError)
		expected := fs.String("expected-version", "", "expected receipt SHA-256")
		if err := fs.Parse(args[2:]); err != nil {
			return err
		}
		text := strings.Join(fs.Args(), " ")
		if strings.TrimSpace(text) == "" {
			raw, err := io.ReadAll(in)
			if err != nil {
				return err
			}
			text = string(raw)
		}
		res, err := svc.SubmitReply(taskID, api.SubmitReplyRequest{
			Text:            text,
			ExpectedVersion: *expected,
		})
		if err != nil {
			return err
		}
		return printJSON(out, res)
	case "action":
		if len(args) < 3 {
			return errors.New("api action TASK_ID [--expected-version SHA256] stop|later|now|close|restore")
		}
		taskID := args[1]
		fs := flag.NewFlagSet("api action", flag.ContinueOnError)
		expected := fs.String("expected-version", "", "expected receipt SHA-256")
		if err := fs.Parse(args[2:]); err != nil {
			return err
		}
		if fs.NArg() != 1 {
			return errors.New("api action TASK_ID [--expected-version SHA256] stop|later|now|close|restore")
		}
		res, err := svc.PerformAction(taskID, api.ActionRequest{
			Action:          fs.Arg(0),
			ExpectedVersion: *expected,
		})
		if err != nil {
			return err
		}
		return printJSON(out, res)
	case "attach":
		fs := flag.NewFlagSet("api attach", flag.ContinueOnError)
		taskID := fs.String("task", "new", "task ID or 'new'")
		name := fs.String("name", "", "attachment filename")
		filePath := fs.String("file", "", "local file path to copy")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		req := api.AttachmentInput{Name: *name}
		if *filePath != "" {
			abs, err := filepath.Abs(*filePath)
			if err != nil {
				return err
			}
			req.SourcePath = abs
		} else {
			data, err := io.ReadAll(in)
			if err != nil {
				return err
			}
			req.ContentBase64 = base64.StdEncoding.EncodeToString(data)
		}
		res, err := svc.CreateAttachment(*taskID, req)
		if err != nil {
			return err
		}
		return printJSON(out, res)
	case "resolve-link":
		fs := flag.NewFlagSet("api resolve-link", flag.ContinueOnError)
		href := fs.String("href", "", "link href to resolve")
		source := fs.String("source", "", "source file path for relative links")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		res, err := svc.ResolveLink(api.ResolveLinkRequest{Href: *href, Source: *source})
		if err != nil {
			return err
		}
		return printJSON(out, res)
	case "search":
		fs := flag.NewFlagSet("api search", flag.ContinueOnError)
		project := fs.String("project", "", "filter by project")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		matches, err := svc.Search(strings.Join(fs.Args(), " "), *project)
		if err != nil {
			return err
		}
		return printJSON(out, map[string]any{"matches": matches})
	case "events":
		info, err := api.Discover(p)
		if err != nil {
			return errors.New(i18n.Tf(language(p), "cli.api.unavailable", err))
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		return api.NewClient(info).StreamEvents(ctx, out)
	default:
		return errors.New(i18n.Tf(language(p), "cli.api.unknown_subcommand", args[0]))
	}
}
