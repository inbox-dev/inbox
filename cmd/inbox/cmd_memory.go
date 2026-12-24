package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func pinCommand(p workspace.Paths, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("pin list|upsert|remove")
	}
	switch args[0] {
	case "list":
		cards, err := workspace.ReadPins(p.PinsFile())
		if err != nil {
			return err
		}
		if cards == nil {
			cards = []workspace.PinCard{}
		}
		return printJSON(out, map[string]any{"ok": true, "count": len(cards), "pins": cards})
	case "upsert":
		return pinUpsertCommand(p, args[1:], out)
	case "remove", "rm", "delete":
		return pinRemoveCommand(p, args[1:], out)
	default:
		return fmt.Errorf("unknown pin subcommand %q (allowed: list, upsert, remove)", args[0])
	}
}

func pinUpsertCommand(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("pin upsert", flag.ContinueOnError)
	id := fs.String("id", "", "pin id (2-5 lowercase words separated by hyphens)")
	scopeRaw := fs.String("scope", "", "comma-separated registered project keys (empty = global)")
	when := fs.String("when", "", "alignment/trigger situations")
	what := fs.String("what", "", "concise standing anchor summary")
	source := fs.String("source", "", "workspace-relative source path (e.g. /projects/<proj>/artifacts/<file>.md)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	scope, err := validateRegisteredScope(p, *scopeRaw)
	if err != nil {
		return err
	}
	whatClean := strings.TrimSpace(*what)
	if whatClean == "" {
		return errors.New("--what is required")
	}
	whenClean := strings.TrimSpace(*when)
	if whenClean == "" {
		whenClean = whatClean
	}
	card, updated, err := workspace.UpsertPin(p, workspace.PinCard{
		ID:     strings.TrimSpace(*id),
		Scope:  scope,
		When:   whenClean,
		What:   whatClean,
		Source: strings.TrimSpace(*source),
	}, time.Now())
	if err != nil {
		return err
	}
	return printJSON(out, map[string]any{"ok": true, "updated": updated, "pin": card})
}

func pinRemoveCommand(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("pin remove", flag.ContinueOnError)
	id := fs.String("id", "", "standing pin id")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := strings.TrimSpace(strings.ToLower(*id))
	if target == "" && fs.NArg() == 1 {
		target = strings.TrimSpace(strings.ToLower(fs.Arg(0)))
	}
	if target == "" {
		return errors.New("--id is required")
	}
	removed, err := workspace.RemovePin(p, target)
	if err != nil {
		return err
	}
	if !removed {
		return fmt.Errorf("standing pin %q not found", target)
	}
	return printJSON(out, map[string]any{"ok": true, "id": target, "removed": true})
}

func ideaCommand(p workspace.Paths, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("idea list|upsert|retire")
	}
	switch args[0] {
	case "list":
		cards, err := workspace.ReadIdeas(p.IdeasFile())
		if err != nil {
			return err
		}
		if cards == nil {
			cards = []workspace.IdeaCard{}
		}
		return printJSON(out, map[string]any{"ok": true, "count": len(cards), "ideas": cards})
	case "upsert":
		return ideaUpsertCommand(p, args[1:], out)
	case "retire":
		return ideaRetireCommand(p, args[1:], out)
	default:
		return fmt.Errorf("unknown idea subcommand %q (allowed: list, upsert, retire)", args[0])
	}
}

func ideaUpsertCommand(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("idea upsert", flag.ContinueOnError)
	id := fs.String("id", "", "idea id (2-5 lowercase words separated by hyphens)")
	project := fs.String("project", "", "optional registered project key")
	when := fs.String("when", "", "semantic recall situations")
	what := fs.String("what", "", "concise deferred idea summary")
	source := fs.String("source", "", "workspace-relative source path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	proj, err := validateRegisteredProject(p, *project)
	if err != nil {
		return err
	}
	res, err := workspace.UpsertIdea(p, workspace.IdeaCard{
		ID:      strings.TrimSpace(*id),
		Project: proj,
		When:    strings.TrimSpace(*when),
		What:    strings.TrimSpace(*what),
		Source:  strings.TrimSpace(*source),
	}, time.Now(), workspace.DefaultMaxActiveIdeas, workspace.DefaultIdeaTTLDays)
	if err != nil {
		return err
	}
	return printJSON(out, map[string]any{
		"ok":      true,
		"updated": res.Updated,
		"idea":    res.Card,
		"expired": res.Expired,
		"evicted": res.Evicted,
	})
}

func ideaRetireCommand(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("idea retire", flag.ContinueOnError)
	id := fs.String("id", "", "active idea id")
	status := fs.String("status", "graduated", "retirement status: graduated|obsolete|merged")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := strings.TrimSpace(strings.ToLower(*id))
	if target == "" && fs.NArg() == 1 {
		target = strings.TrimSpace(strings.ToLower(fs.Arg(0)))
	}
	if target == "" {
		return errors.New("--id is required")
	}
	st := strings.TrimSpace(strings.ToLower(*status))
	if st != "graduated" && st != "obsolete" && st != "merged" {
		return fmt.Errorf("unsupported retire status %q (allowed: graduated, obsolete, merged)", st)
	}
	retired, err := workspace.RetireIdea(p, target, st, time.Now())
	if err != nil {
		return err
	}
	if !retired {
		return fmt.Errorf("active idea %q not found", target)
	}
	return printJSON(out, map[string]any{"ok": true, "id": target, "status": st, "retired": true})
}

func validateRegisteredScope(p workspace.Paths, raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	cfg, cfgErr := settings.Load(p)
	var out []string
	seen := map[string]bool{}
	for _, token := range strings.Split(trimmed, ",") {
		proj := strings.TrimSpace(token)
		if proj == "" || strings.EqualFold(proj, "global") || strings.EqualFold(proj, "all") || strings.EqualFold(proj, "*") {
			continue
		}
		if !workspace.SafeProjectName(proj) {
			return nil, fmt.Errorf("invalid project name in --scope: %q", proj)
		}
		if cfgErr == nil && len(cfg.Projects) > 0 && cfg.Projects[proj] == "" {
			return nil, fmt.Errorf("unknown project %q in --scope (must be configured in settings/config.json)", proj)
		}
		if !seen[proj] {
			seen[proj] = true
			out = append(out, proj)
		}
	}
	return out, nil
}

func validateRegisteredProject(p workspace.Paths, raw string) (string, error) {
	proj := strings.TrimSpace(raw)
	if proj == "" {
		return "", nil
	}
	if !workspace.SafeProjectName(proj) {
		return "", fmt.Errorf("invalid project name %q", proj)
	}
	if cfg, err := settings.Load(p); err == nil && len(cfg.Projects) > 0 && cfg.Projects[proj] == "" {
		return "", fmt.Errorf("unknown project %q (must be configured in settings/config.json)", proj)
	}
	return proj, nil
}
