package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const (
	childRequestExcerptMaxRunes = 60
	maxFlatReceiptSubtasks      = 6
)

func formatParentTaskLine(taskDir, parentID, lang string) string {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return ""
	}
	parentReceipt := filepath.Join(filepath.Dir(taskDir), parentID, "receipt.md")
	link := labeledTaskLink(parentID, parentReceipt, taskDir)
	return "- " + i18n.Tf(lang, "receipt.session.parent_task", link) + "\n"
}

func formatSubtasksSection(parentTaskDir, lang string) string {
	refs, err := workspace.ReadSubtasks(parentTaskDir)
	if err != nil || len(refs) == 0 {
		return ""
	}
	tasksDir := filepath.Dir(parentTaskDir)
	items := make([]string, 0, len(refs))
	var sumIn, sumCache, sumOut float64
	hasUsage := false
	for i := len(refs) - 1; i >= 0; i-- {
		ref := refs[i]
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
		items = append(items, formatSubtaskItem(ref.ID, childDir, receiptPath, parentTaskDir, status, meta))
	}
	visible := items
	var folded []string
	if len(items) > maxFlatReceiptSubtasks {
		visible = items[:maxFlatReceiptSubtasks]
		folded = items[maxFlatReceiptSubtasks:]
	}
	var b strings.Builder
	b.WriteString("- " + i18n.Tf(lang, "receipt.session.subtasks", len(refs)) + "\n")
	for i, item := range visible {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, item)
	}
	if len(folded) > 0 {
		b.WriteString("\n  <details>\n  <summary>")
		b.WriteString(i18n.Tf(lang, "receipt.session.subtasks_earlier_summary", len(folded)))
		b.WriteString("</summary>\n\n")
		for i, item := range folded {
			fmt.Fprintf(&b, "  %d. %s\n", len(visible)+i+1, item)
		}
		b.WriteString("\n  </details>\n")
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

func formatSubtaskItem(id, childDir, receiptPath, parentTaskDir, status string, meta workspace.Meta) string {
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
	link := labeledTaskLink(id, receiptPath, parentTaskDir)
	item := fmt.Sprintf("%s (%s)", link, badge)
	chatPath := filepath.Join(childDir, ".run", "chat.md")
	if info, err := os.Stat(chatPath); err == nil && info.Mode().IsRegular() {
		item += " · " + workspace.ReceiptFileLink(chatPath, parentTaskDir)
	}
	if excerpt := childRequestExcerpt(childDir); excerpt != "" {
		item += " — " + excerpt
	}
	return item
}

func labeledTaskLink(label, targetPath, fromTaskDir string) string {
	link := workspace.ReceiptFileLink(targetPath, fromTaskDir)
	if idx := strings.Index(link, "]("); idx > 0 {
		return "[" + label + link[idx:]
	}
	return link
}

func childRequestExcerpt(childDir string) string {
	raw, err := os.ReadFile(filepath.Join(childDir, "request.md"))
	if err != nil {
		return ""
	}
	_, body := workspace.ReadDocument(string(raw))
	for _, line := range strings.Split(body, "\n") {
		text := strings.Join(strings.Fields(strings.TrimLeft(strings.TrimSpace(line), "#>-* ")), " ")
		if text == "" {
			continue
		}
		if utf8.RuneCountInString(text) > childRequestExcerptMaxRunes {
			runes := []rune(text)
			return string(runes[:childRequestExcerptMaxRunes]) + "…"
		}
		return text
	}
	return ""
}
