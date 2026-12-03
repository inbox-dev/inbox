package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func formatSubtasksSection(parentTaskDir, lang string) string {
	refs, err := workspace.ReadSubtasks(parentTaskDir)
	if err != nil || len(refs) == 0 {
		return ""
	}
	tasksDir := filepath.Dir(parentTaskDir)
	items := make([]string, 0, len(refs))
	var sumIn, sumCache, sumOut float64
	hasUsage := false
	for _, ref := range refs {
		childDir := filepath.Join(tasksDir, ref.ID)
		receiptPath := filepath.Join(childDir, "receipt.md")
		status := "queued"
		if raw, rerr := os.ReadFile(receiptPath); rerr == nil {
			if st := workspace.Status(string(raw)); st != "" {
				status = st
			}
		}
		meta, _ := workspace.ReadMeta(childDir)
		if addSubtaskUsage(meta.Usage, &sumIn, &sumCache, &sumOut) {
			hasUsage = true
		}
		items = append(items, formatSubtaskItem(ref.ID, receiptPath, parentTaskDir, status, meta))
	}
	var b strings.Builder
	b.WriteString("- " + i18n.Tf(lang, "receipt.session.subtasks", len(refs)) + "\n")
	for i, item := range items {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, item)
	}
	if hasUsage {
		parts := []string{"input " + formatTokenCount(sumIn)}
		if sumCache > 0 {
			parts = append(parts, "cache "+formatTokenCount(sumCache))
		}
		parts = append(parts, "output "+formatTokenCount(sumOut))
		b.WriteString("- " + i18n.Tf(lang, "receipt.session.subtasks_usage", strings.Join(parts, " · ")) + "\n")
	}
	return b.String()
}

func addSubtaskUsage(raw json.RawMessage, sumIn, sumCache, sumOut *float64) bool {
	if len(raw) == 0 {
		return false
	}
	var values map[string]json.RawMessage
	if json.Unmarshal(raw, &values) != nil {
		return false
	}
	hasUsage := false
	if v, ok := usageNumber(values, "input_tokens"); ok {
		*sumIn += v
		hasUsage = true
	}
	if v, ok := usageNumber(values, "cache_read_tokens", "cached_input_tokens"); ok {
		*sumCache += v
		hasUsage = true
	}
	if v, ok := usageNumber(values, "output_tokens"); ok {
		*sumOut += v
		hasUsage = true
	}
	return hasUsage
}

func formatSubtaskItem(id, receiptPath, parentTaskDir, status string, meta workspace.Meta) string {
	model := meta.ActiveModel
	if model == "" {
		model = meta.Model
	}
	effort := meta.ActiveEffort
	if effort == "" {
		effort = meta.Effort
	}
	badge := "`" + cleanInlineCode(status) + "`"
	if cleanModel := cleanInlineCode(model); cleanModel != "" {
		if cleanEffort := cleanInlineCode(effort); cleanEffort != "" {
			badge += " · `" + cleanModel + "/" + cleanEffort + "`"
		} else {
			badge += " · `" + cleanModel + "`"
		}
	}
	link := workspace.ReceiptFileLink(receiptPath, parentTaskDir)
	// Show the child task ID instead of generic "receipt.md" as link label.
	if idx := strings.Index(link, "]("); idx > 0 {
		link = "[" + id + link[idx:]
	}
	return fmt.Sprintf("%s (%s)", link, badge)
}
