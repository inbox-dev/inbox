package dreaming

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/inbox-dev/inbox/internal/workspace"
)

func runMemoryTool(p workspace.Paths, kind string, args []string, out io.Writer) error {
	if kind == "pins" {
		return runPinsTool(p, args, out)
	}
	return runIdeasTool(p, args, out)
}

// runPinsTool exposes read and in-place progress update operations for projects/pins.md.
// Standing pins are deliberately excluded from automatic retirement or TTL pruning.
func runPinsTool(p workspace.Paths, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("pins subcommand required: list|update")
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
		return encodeJSON(out, map[string]any{
			"ok":    true,
			"count": len(cards),
			"pins":  cards,
		})

	case "update":
		return runPinsUpdate(p, args[1:], out)

	default:
		return fmt.Errorf("unknown pins subcommand %q (allowed: list, update; pins never auto-retire or prune)", args[0])
	}
}

func runPinsUpdate(p workspace.Paths, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("pins update", flag.ContinueOnError)
	id := fs.String("id", "", "standing pin id")
	scope := fs.String("scope", "", "comma-separated project scope (empty = global)")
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
	var patch workspace.PinPatch
	if setFlags["scope"] {
		parsed := workspace.ParsePinScope(*scope)
		patch.Scope = &parsed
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
	if patch.Scope == nil && patch.When == nil && patch.What == nil && patch.Source == nil {
		return errors.New("at least one of --scope, --when, --what, or --source is required")
	}
	card, updated, err := workspace.UpdatePin(p, targetID, patch)
	if err != nil {
		return err
	}
	if !updated {
		return fmt.Errorf("standing pin %q not found", targetID)
	}
	return encodeJSON(out, map[string]any{
		"ok":  true,
		"pin": card,
	})
}
