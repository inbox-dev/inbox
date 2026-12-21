package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/inbox-dev/inbox/internal/runner"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func modelsCommand(p workspace.Paths, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "check" {
		rest := args
		if len(args) > 0 && args[0] == "check" {
			rest = args[1:]
		}
		return modelsCheckCommand(p, rest, out)
	}
	switch args[0] {
	case "replace":
		return modelsReplaceCommand(p, args[1:], out)
	default:
		return errors.New("models check|replace <old> <new> [--engine <name>]")
	}
}

func modelsCheckCommand(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("models check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "output JSON")
	save := fs.Bool("save", false, "update saved model snapshot")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := settings.Load(p)
	if err != nil {
		return err
	}
	report, err := runner.CheckModels(context.Background(), p, cfg, *save)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(out, report)
	}
	printModelCheckReport(out, report)
	return nil
}

func printModelCheckReport(out io.Writer, report runner.ModelCheckReport) {
	if len(report.Engines) == 0 {
		fmt.Fprintln(out, "No configured engines support model listing.")
		return
	}
	for _, e := range report.Engines {
		if e.ProbeError != "" {
			fmt.Fprintf(out, "WARN %s: probe failed (%s)\n", e.Engine, e.ProbeError)
			continue
		}
		fmt.Fprintf(out, "OK   %s: %d models (%s)\n", e.Engine, len(e.Available), strings.Join(e.Available, ", "))
		if len(e.Added) > 0 {
			fmt.Fprintf(out, "     added: %s\n", strings.Join(e.Added, ", "))
		}
		if len(e.Removed) > 0 {
			fmt.Fprintf(out, "     removed: %s\n", strings.Join(e.Removed, ", "))
		}
		for _, inv := range e.Invalid {
			fmt.Fprintf(out, "WARN invalid configured model %q in %s (%s)\n", inv.Model, inv.Source, inv.Field)
		}
	}
}

func modelsReplaceCommand(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("models replace", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	engine := fs.String("engine", "", "limit replacement to one engine")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos := fs.Args()
	if len(pos) != 2 {
		return errors.New("usage: inbox models replace <old> <new> [--engine <name>]")
	}
	report, err := runner.ReplaceModel(p, pos[0], pos[1], *engine)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(out, report)
	}
	if report.Total == 0 {
		fmt.Fprintf(out, "No references to %q found.\n", report.OldModel)
		return nil
	}
	for _, ch := range report.Changes {
		fmt.Fprintf(out, "UPDATED %s (%d)\n", ch.Path, ch.Count)
	}
	fmt.Fprintf(out, "Replaced %q -> %q (%d total).\n", report.OldModel, report.NewModel, report.Total)
	return nil
}
