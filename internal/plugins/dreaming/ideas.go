package dreaming

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/workspace"
)

func runIdeasTool(p workspace.Paths, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("ideas subcommand required: list|update|retire|prune")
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
		return encodeJSON(out, map[string]any{
			"ok":    true,
			"count": len(cards),
			"ideas": cards,
		})

	case "update":
		return runIdeasUpdate(p, args[1:], out)

	case "retire":
		return runIdeasRetire(p, args[1:], out)

	case "prune":
		expired, evicted, err := workspace.PruneExpiredIdeas(p, time.Now(), workspace.DefaultMaxActiveIdeas, workspace.DefaultIdeaTTLDays)
		if err != nil {
			return err
		}
		if expired == nil {
			expired = []string{}
		}
		if evicted == nil {
			evicted = []string{}
		}
		return encodeJSON(out, map[string]any{
			"ok":      true,
			"expired": expired,
			"evicted": evicted,
		})

	default:
		return fmt.Errorf("unknown ideas subcommand %q (allowed: list, update, retire, prune)", args[0])
	}
}

func runIdeasUpdate(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ideas update", flag.ContinueOnError)
	id := fs.String("id", "", "active idea card id")
	project := fs.String("project", "", "updated project key")
	when := fs.String("when", "", "updated trigger condition")
	what := fs.String("what", "", "updated progress or summary")
	source := fs.String("source", "", "updated source link")
	if err := fs.Parse(args); err != nil {
		return err
	}
	targetID := strings.TrimSpace(strings.ToLower(*id))
	if targetID == "" {
		return errors.New("--id is required")
	}
	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })
	var patch workspace.IdeaPatch
	if setFlags["project"] {
		patch.Project = project
	}
	if setFlags["when"] {
		patch.When = when
	}
	if setFlags["what"] {
		patch.What = what
	}
	if setFlags["source"] {
		patch.Source = source
	}
	if patch.Project == nil && patch.When == nil && patch.What == nil && patch.Source == nil {
		return errors.New("at least one of --when, --what, --project, or --source is required")
	}
	card, updated, err := workspace.UpdateIdea(p, targetID, patch)
	if err != nil {
		return err
	}
	if !updated {
		return fmt.Errorf("active idea %q not found", targetID)
	}
	return encodeJSON(out, map[string]any{
		"ok":   true,
		"card": card,
	})
}

func runIdeasRetire(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ideas retire", flag.ContinueOnError)
	id := fs.String("id", "", "active idea card id")
	status := fs.String("status", "graduated", "retirement status: graduated|obsolete|merged")
	if err := fs.Parse(args); err != nil {
		return err
	}
	targetID := strings.TrimSpace(strings.ToLower(*id))
	if targetID == "" {
		return errors.New("--id is required")
	}
	st := strings.TrimSpace(strings.ToLower(*status))
	switch st {
	case "graduated", "obsolete", "merged":
	default:
		return fmt.Errorf("unsupported retire status %q (allowed: graduated, obsolete, merged)", st)
	}
	retired, err := workspace.RetireIdea(p, targetID, st, time.Now())
	if err != nil {
		return err
	}
	if !retired {
		return fmt.Errorf("active idea %q not found", targetID)
	}
	return encodeJSON(out, map[string]any{
		"ok":      true,
		"id":      targetID,
		"status":  st,
		"retired": true,
	})
}
