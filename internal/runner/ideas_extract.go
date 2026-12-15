package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const (
	maxKeepReceiptRunes = 3000
	maxKeepRequestRunes = 600
)

type ideaExtraction struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	When    string `json:"when"`
	What    string `json:"what"`
}

func extractIdeaOnce(parent context.Context, paths workspace.Paths, cfg settings.Config, taskPath string, meta workspace.Meta) (workspace.IdeaCard, error) {
	existing, _ := workspace.ReadIdeas(paths.IdeasFile())
	prompt := buildIdeaExtractionPrompt(paths, cfg, taskPath, meta, existing)
	output, err := runClassifierPrompt(parent, paths, cfg, prompt)
	if err != nil {
		return workspace.IdeaCard{}, err
	}
	parsed, err := parseIdeaExtraction(output)
	if err != nil {
		return workspace.IdeaCard{}, err
	}
	return finalizeIdeaCard(taskPath, cfg, meta, parsed), nil
}

func buildIdeaExtractionPrompt(paths workspace.Paths, cfg settings.Config, taskPath string, meta workspace.Meta, existing []workspace.IdeaCard) string {
	projects := sortedProjectNames(cfg.Projects)
	summary := readTaskSummaryExcerpt(taskPath)
	reqExcerpt := readTaskRequestExcerpt(taskPath)
	var b strings.Builder
	b.WriteString("Distill this deferred task into ONE compact trigger-memory card for future just-in-time recall.\n")
	b.WriteString("Return ONLY one JSON object with keys: id, project, when, what. Do not call tools or read files.\n")
	b.WriteString("- id: 2 to 5 lowercase English words separated by hyphens. If an existing card covers the same topic/design, REUSE its exact id to update it in place instead of creating a duplicate.\n")
	fmt.Fprintf(&b, "- project: one of %q matching the true target project of this design/idea, or \"\" if general.\n", projects)
	b.WriteString("- when: user-level trigger situations (problem areas, goals, workflows, or failure modes as a user would phrase future tasks) when this card should resurface. Avoid hyper-specific branch names or one-off filenames, and NEVER write vague catch-alls like 'any change to project X'. Match the task's language.\n")
	b.WriteString("- what: one concise sentence capturing the core design, fallback plan, or deferred idea. Match the task's language.\n")
	if len(projects) > 0 {
		b.WriteString("\nRegistered projects:\n" + buildProjectCatalog(paths, cfg, projects) + "\n")
	}
	if len(existing) > 0 {
		b.WriteString("\nExisting active idea cards (reuse id if same topic):\n")
		for _, c := range existing {
			fmt.Fprintf(&b, "- %s | project: %s | what: %s\n", c.ID, c.Project, c.What)
		}
	}
	if meta.Keep != nil && strings.TrimSpace(meta.Keep.Note) != "" {
		b.WriteString("\nUser focus note: " + strings.TrimSpace(meta.Keep.Note) + "\n")
	}
	fmt.Fprintf(&b, "\nTask title: %s (current project: %s)\n", taskTitleOrID(taskPath, meta), activeProjectKey(meta.Project))
	if reqExcerpt != "" {
		b.WriteString("Original request excerpt:\n<<<\n" + reqExcerpt + "\n>>>\n")
	}
	b.WriteString("Latest receipt summary:\n<<<\n" + summary + "\n>>>")
	return b.String()
}

func parseIdeaExtraction(output []byte) (ideaExtraction, error) {
	var lastErr error
	for i, b := range output {
		if b != '{' {
			continue
		}
		var raw ideaExtraction
		if err := json.NewDecoder(bytes.NewReader(output[i:])).Decode(&raw); err == nil {
			raw.ID = strings.TrimSpace(strings.ToLower(raw.ID))
			raw.Project = strings.TrimSpace(raw.Project)
			raw.When = strings.TrimSpace(raw.When)
			raw.What = strings.TrimSpace(raw.What)
			if raw.When != "" && raw.What != "" {
				return raw, nil
			}
			lastErr = errors.New("idea extraction JSON missing when or what")
		}
	}
	if lastErr != nil {
		return ideaExtraction{}, lastErr
	}
	return ideaExtraction{}, errors.New("idea extraction response has no usable JSON object")
}

func finalizeIdeaCard(taskPath string, cfg settings.Config, meta workspace.Meta, parsed ideaExtraction) workspace.IdeaCard {
	id := parsed.ID
	if !workspace.SafeID(id) {
		id = workspace.NewID(id)
	}
	if id == "" || id == "task" {
		id = workspace.NewID(taskTitleOrID(taskPath, meta))
	}
	proj := parsed.Project
	if proj != "" && cfg.Projects[proj] == "" {
		proj = ""
	}
	if proj == "" && cfg.Projects[meta.Project] != "" {
		proj = meta.Project
	}
	return workspace.IdeaCard{
		ID:      id,
		Project: proj,
		When:    parsed.When,
		What:    parsed.What,
		Source:  "/.inbox/tasks/" + filepath.Base(taskPath) + "/receipt.md",
	}
}

func buildFallbackIdeaCard(taskPath string, meta workspace.Meta) workspace.IdeaCard {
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
	when := what
	if meta.Project != "" {
		when = meta.Project + ": " + what
	}
	return workspace.IdeaCard{
		ID:      id,
		Project: meta.Project,
		When:    truncateRunes(when, 180),
		What:    truncateRunes(what, 240),
		Source:  "/.inbox/tasks/" + filepath.Base(taskPath) + "/receipt.md",
	}
}

func taskTitleOrID(taskPath string, meta workspace.Meta) string {
	if strings.TrimSpace(meta.Title) != "" {
		return strings.TrimSpace(meta.Title)
	}
	return filepath.Base(taskPath)
}

func readTaskSummaryExcerpt(taskPath string) string {
	raw, err := os.ReadFile(filepath.Join(taskPath, "receipt.md"))
	if err != nil {
		return ""
	}
	_, body := workspace.ReadDocument(string(raw))
	body, _ = workspace.SplitAnswer(body)
	body = workspace.StripSessionSection(body)
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	var kept []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "> 状态：") || strings.HasPrefix(trimmed, "> Status:") {
			continue
		}
		kept = append(kept, line)
	}
	return truncateRunes(strings.TrimSpace(strings.Join(kept, "\n")), maxKeepReceiptRunes)
}

func readTaskRequestExcerpt(taskPath string) string {
	raw, err := os.ReadFile(filepath.Join(taskPath, "request.md"))
	if err != nil {
		return ""
	}
	_, body := workspace.ReadDocument(string(raw))
	body = commentsRE.ReplaceAllString(body, "")
	return truncateRunes(strings.TrimSpace(body), maxKeepRequestRunes)
}

func firstNonEmptySummaryLine(summary string) string {
	for _, line := range strings.Split(summary, "\n") {
		clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#>*- "))
		if clean != "" {
			return clean
		}
	}
	return ""
}
