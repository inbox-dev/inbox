package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var pinReplyPrefixes = []string{
	"pin:", "pin：",
}

func extractPinReply(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	for _, prefix := range pinReplyPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(trimmed[len(prefix):]), true
		}
	}
	if name, args, ok := parseLeadingSlashCommand(trimmed); ok && name == "pin" && args != "" {
		return args, true
	}
	return "", false
}

type pinExtraction struct {
	ID     string   `json:"id"`
	Scope  []string `json:"scope,omitempty"`
	When   string   `json:"when"`
	What   string   `json:"what"`
	Source string   `json:"source,omitempty"`
}

func extractPinOnce(parent context.Context, paths workspace.Paths, cfg settings.Config, taskPath string, meta workspace.Meta) (workspace.PinCard, error) {
	existing, _ := workspace.ReadPins(paths.PinsFile())
	prompt := buildPinExtractionPrompt(paths, cfg, taskPath, meta, existing)
	output, err := runClassifierPrompt(parent, paths, cfg, prompt)
	if err != nil {
		return workspace.PinCard{}, err
	}
	parsed, err := parsePinExtraction(output)
	if err != nil {
		return workspace.PinCard{}, err
	}
	return finalizePinCard(taskPath, cfg, meta, parsed), nil
}

func buildPinExtractionPrompt(paths workspace.Paths, cfg settings.Config, taskPath string, meta workspace.Meta, existing []workspace.PinCard) string {
	projects := sortedProjectNames(cfg.Projects)
	summary := readTaskSummaryExcerpt(taskPath)
	reqExcerpt := readTaskRequestExcerpt(taskPath)
	var b strings.Builder
	b.WriteString("Distill this task into ONE standing long-term pinned anchor for projects/pins.md.\n")
	b.WriteString("Return ONLY one JSON object with keys: id, scope, when, what, source. Do not call tools or read files.\n")
	b.WriteString("- id: 2 to 5 lowercase English words separated by hyphens. If an existing pin covers the same goal/principle, REUSE its exact id to update it in place.\n")
	fmt.Fprintf(&b, "- scope: JSON array of project keys from %q that belong to this domain (so scoped anchors auto-attach inside that domain and NEVER leak into unrelated projects). Use [] ONLY for universal/personal principles that apply across domains.\n", projects)
	b.WriteString("- when: broad decision/planning/alignment situations when this anchor should guide or course-correct the user. Match the task's language.\n")
	b.WriteString("- what: one concise high-signal sentence capturing the core long-term goal, deadline, or principle. Match the task's language.\n")
	b.WriteString("- source: optional workspace-relative path (e.g. /projects/<proj>/artifacts/<file>.md) if this task produced or references a durable master document; otherwise empty string.\n")
	if len(projects) > 0 {
		b.WriteString("\nRegistered projects:\n" + buildProjectCatalog(paths, cfg, projects) + "\n")
	}
	if len(existing) > 0 {
		b.WriteString("\nExisting standing pins (reuse id if same topic):\n")
		for _, c := range existing {
			fmt.Fprintf(&b, "- %s | scope: %s | what: %s\n", c.ID, strings.Join(c.Scope, ", "), c.What)
		}
	}
	if meta.Keep != nil && strings.TrimSpace(meta.Keep.Note) != "" {
		b.WriteString("\nUser focus note: " + strings.TrimSpace(meta.Keep.Note) + "\n")
	}
	if len(meta.Artifacts) > 0 {
		b.WriteString("\nTask artifacts: " + strings.Join(meta.Artifacts, ", ") + "\n")
	}
	fmt.Fprintf(&b, "\nTask title: %s (current project: %s)\n", taskTitleOrID(taskPath, meta), activeProjectKey(meta.Project))
	if reqExcerpt != "" {
		b.WriteString("Original request excerpt:\n<<<\n" + reqExcerpt + "\n>>>\n")
	}
	b.WriteString("Latest receipt summary:\n<<<\n" + summary + "\n>>>")
	return b.String()
}

func parsePinExtraction(output []byte) (pinExtraction, error) {
	var lastErr error
	for i, b := range output {
		if b != '{' {
			continue
		}
		var raw pinExtraction
		if err := json.NewDecoder(bytes.NewReader(output[i:])).Decode(&raw); err == nil {
			raw.ID = strings.TrimSpace(strings.ToLower(raw.ID))
			raw.When = strings.TrimSpace(raw.When)
			raw.What = strings.TrimSpace(raw.What)
			raw.Source = strings.TrimSpace(raw.Source)
			if raw.What != "" {
				return raw, nil
			}
			lastErr = errors.New("pin extraction JSON missing what")
		}
	}
	if lastErr != nil {
		return pinExtraction{}, lastErr
	}
	return pinExtraction{}, errors.New("pin extraction response has no usable JSON object")
}

func finalizePinCard(taskPath string, cfg settings.Config, meta workspace.Meta, parsed pinExtraction) workspace.PinCard {
	id := parsed.ID
	if !workspace.SafeID(id) {
		id = workspace.NewID(id)
	}
	if id == "" || id == "task" {
		id = workspace.NewID(taskTitleOrID(taskPath, meta))
	}
	var validScope []string
	for _, proj := range workspace.NormalizePinScope(parsed.Scope) {
		if cfg.Projects[proj] != "" {
			validScope = append(validScope, proj)
		}
	}
	source := strings.TrimSpace(parsed.Source)
	if source == "" || (!strings.HasPrefix(source, "/projects/") && !strings.HasPrefix(source, "/.inbox/")) {
		source = "/.inbox/tasks/" + filepath.Base(taskPath) + "/receipt.md"
	}
	when := parsed.When
	if when == "" {
		when = parsed.What
	}
	return workspace.PinCard{
		ID:     id,
		Scope:  validScope,
		When:   when,
		What:   parsed.What,
		Source: source,
	}
}

func buildFallbackPinCard(taskPath string, cfg settings.Config, meta workspace.Meta) workspace.PinCard {
	id := workspace.NewID(taskTitleOrID(taskPath, meta))
	what := ""
	if meta.Keep != nil {
		what = strings.TrimSpace(meta.Keep.Note)
	}
	if what == "" {
		what = firstNonEmptySummaryLine(readTaskSummaryExcerpt(taskPath))
	}
	if what == "" {
		what = id
	}
	var scope []string
	if proj := strings.TrimSpace(meta.Project); proj != "" && cfg.Projects[proj] != "" {
		scope = []string{proj}
	}
	return workspace.PinCard{
		ID:     id,
		Scope:  scope,
		When:   truncateRunes(what, 180),
		What:   truncateRunes(what, 240),
		Source: "/.inbox/tasks/" + filepath.Base(taskPath) + "/receipt.md",
	}
}
