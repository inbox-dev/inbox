package runner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func sessionReceipt(text, task string, cfg settings.Config, meta workspace.Meta) string {
	fm, body := workspace.ReadDocument(text)
	head, legacyCmd, reply := workspace.SplitAnswerParts(body)
	// Replace only our own block; same-named user sections are ordinary content.
	head = workspace.StripSessionSection(head)
	if _, hasCmd := fm["command"]; !hasCmd {
		fm["command"] = ""
	}
	if strings.TrimSpace(fm["command"]) == "" && legacyCmd != "" {
		fm["command"] = legacyCmd
	}
	if fmEngine, fmModel, fmEffort := receiptModelFields(cfg, meta); fmEngine != "" {
		fm["engine"] = fmEngine
		if fmModel != "" {
			fm["model"] = fmModel
		}
		fm["effort"] = fmEffort
	}
	fm["project"] = activeProjectKey(meta.Project)
	model := meta.ActiveModel
	if model == "" {
		model = meta.Model
	}
	isRunning := fm["status"] == "running"
	var bullets []string
	if quota := formatQuotaText(meta.Engine, meta.Quota, model, cfg.Language); quota != "" {
		bullets = append(bullets, "- "+i18n.Tf(cfg.Language, "receipt.session.quota", quota)+"\n")
	}
	if ctxWindow := formatContextWindowLine(meta); ctxWindow != "" {
		bullets = append(bullets, "- "+i18n.Tf(cfg.Language, "receipt.session.context_window", ctxWindow)+"\n")
	}
	if parentLine := formatParentTaskLine(task, meta.Parent, cfg.Language); parentLine != "" {
		bullets = append(bullets, parentLine)
	}
	if ideasLine := formatMatchedIdeasLine(task, meta.MatchedIdeas, cfg.Language); ideasLine != "" {
		bullets = append(bullets, ideasLine)
	}
	if subtasks := formatSubtasksSection(task, cfg.Language); subtasks != "" {
		bullets = append(bullets, subtasks)
	}
	if slashBlock := formatSlashModeSection(task, cfg, meta); slashBlock != "" {
		bullets = append(bullets, slashBlock)
	}
	section := "## " + i18n.T(cfg.Language, "receipt.heading.session") + "\n\n"
	if len(bullets) > 0 {
		section += strings.Join(bullets, "") + "\n"
	}
	section += i18n.Tf(cfg.Language, "receipt.session.progress", workspace.ReceiptFileLink(filepath.Join(task, ".run", "progress.log"), task)) +
		" · " + i18n.Tf(cfg.Language, "receipt.session.conversation", workspace.ReceiptFileLink(filepath.Join(task, ".run", "chat.md"), task)) + "\n"
	if !isRunning && meta.SessionID != "" && (meta.ActiveProject == "" || meta.ActiveProject == activeProjectKey(meta.Project)) {
		command := cfg.Engines[meta.Engine].Command
		if command == "" {
			command = meta.Engine
		}
		workspaceRoot := filepath.Dir(filepath.Dir(filepath.Dir(task)))
		resumeProject := meta.ActiveProject
		if resumeProject == "" {
			resumeProject = meta.Project
		}
		if project := resolveProjectDisplayDir(workspaceRoot, cfg, resumeProject); project != "" {
			if adapter, ok := executors.Get(meta.Engine); ok {
				if resumeCmd := strings.TrimSpace(adapter.ResumeHint(cleanInlineCode(command), cleanInlineCode(project), cleanInlineCode(meta.SessionID))); resumeCmd != "" {
					section += "\n" + i18n.T(cfg.Language, "receipt.session.terminal_resume") + "\n\n```sh\n" + resumeCmd + "\n```\n"
				}
			}
		}
	}
	activeEngine := strings.TrimSpace(meta.Engine)
	if activeEngine == "" {
		activeEngine = strings.TrimSpace(fm["engine"])
	}
	if activeEngine == "" {
		activeEngine = strings.TrimSpace(cfg.DefaultExecutor)
	}
	body = strings.TrimRight(head, "\n") + "\n\n" + section + "\n" + commandsSection(fm["status"], activeEngine, cfg.Language) + "\n" + workspace.ReplyFormTail(cfg.Language, reply)
	return workspace.Document(fm, body)
}

// Refresh only the generated session block for explicit user-triggered metadata
// sync (such as frontmatter model/effort edits), retaining the reply verbatim.
func refreshSessionReceipt(task string, cfg settings.Config, meta workspace.Meta) error {
	path := filepath.Join(task, "receipt.md")
	for attempt := 0; attempt < 4; attempt++ {
		before, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		next := sessionReceipt(string(before), task, cfg, meta)
		if next == string(before) {
			return nil
		}
		latest, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(before, latest) {
			continue
		}
		return workspace.WriteReceipt(path, []byte(next), 0644)
	}
	return fmt.Errorf("receipt changed while refreshing session metadata")
}

func formatTokenCount(n float64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", n/1_000_000)
	case n >= 10_000:
		return fmt.Sprintf("%.0fK", n/1_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", n/1_000)
	default:
		return fmt.Sprintf("%.0f", n)
	}
}

func usageNumber(values map[string]json.RawMessage, keys ...string) (float64, bool) {
	for _, k := range keys {
		var v float64
		if raw, ok := values[k]; ok && json.Unmarshal(raw, &v) == nil && v >= 0 {
			return v, true
		}
	}
	return 0, false
}

func formatContextWindowLine(meta workspace.Meta) string {
	if meta.ContextTokens <= 0 {
		return ""
	}
	used := formatTokenCount(float64(meta.ContextTokens))
	if meta.ContextWindow > 0 {
		pct := math.Round(float64(meta.ContextTokens) * 100 / float64(meta.ContextWindow))
		return fmt.Sprintf("%s / %s (%.0f%%)", used, formatTokenCount(float64(meta.ContextWindow)), pct)
	}
	return used
}

func cleanInlineCode(v string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' || r == '`' {
			return -1
		}
		return r
	}, v)
}

func formatQuotaText(engine string, raw json.RawMessage, model, lang string) string {
	if len(raw) == 0 {
		return ""
	}
	if adapter, ok := executors.Get(engine); ok {
		if formatter, ok := adapter.(executor.QuotaFormatter); ok {
			if text := formatter.FormatQuota(raw, model, lang); text != "" {
				return text
			}
		}
	}
	return quotaText(raw, lang)
}

func quotaText(raw json.RawMessage, lang string) string {
	var snapshot struct {
		Primary   *quotaWindow `json:"primary"`
		Secondary *quotaWindow `json:"secondary"`
		Credits   struct {
			Unlimited bool            `json:"unlimited"`
			Balance   json.RawMessage `json:"balance"`
		} `json:"credits"`
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		return ""
	}
	var parts []string
	for _, w := range []*quotaWindow{snapshot.Primary, snapshot.Secondary} {
		if w == nil || w.Used == nil || w.Minutes <= 0 {
			continue
		}
		label := fmt.Sprintf("%gmin", w.Minutes)
		if math.Mod(w.Minutes, 1440) == 0 {
			label = fmt.Sprintf("%gd", w.Minutes/1440)
		} else if math.Mod(w.Minutes, 60) == 0 {
			label = fmt.Sprintf("%gh", w.Minutes/60)
		}
		part := i18n.Tf(lang, "quota.remaining", label, fmt.Sprintf("%.0f%%", math.Max(0, math.Min(100, 100-*w.Used))))
		if w.Resets > 0 {
			part += " " + i18n.Tf(lang, "quota.reset", time.Unix(w.Resets, 0).Local().Format("01-02 15:04"))
		}
		parts = append(parts, part)
	}
	if snapshot.Credits.Unlimited {
		parts = append(parts, "credits ∞")
	} else if len(snapshot.Credits.Balance) > 0 {
		value := strings.Trim(string(snapshot.Credits.Balance), `"`)
		if n, err := strconv.ParseFloat(value, 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
			parts = append(parts, fmt.Sprintf("credits %g", n))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, " · ")
}

type quotaWindow struct {
	Used    *float64 `json:"used_percent"`
	Minutes float64  `json:"window_minutes"`
	Resets  int64    `json:"resets_at"`
}

// writeRunningReceiptConclusion updates a running task's receipt on explicit
// user-queued replies or queued-round archival while preserving any concurrent
// unconsumed user draft and never rewriting a receipt outside the running state.
func (s *Service) writeRunningReceiptConclusion(task string, cfg settings.Config, meta workspace.Meta, conclusion string) error {
	path := filepath.Join(task, "receipt.md")
	for attempt := 0; attempt < 4; attempt++ {
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if workspace.Status(string(current)) != "running" {
			return nil
		}
		next := workspace.Receipt("running", cfg.Language, conclusion)
		next = sessionReceipt(next, task, cfg, meta)
		next = preserveReceiptDraft(string(current), next, meta.LastAnswer, cfg.Language)
		if next == string(current) {
			return nil
		}
		latest, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, latest) {
			continue
		}
		return workspace.WriteReceipt(path, []byte(next), 0644)
	}
	return fmt.Errorf("receipt changed while updating running state; retry")
}

// archiveRoundReceiptForQueue preserves a completed round's receipt in rounds/,
// prev-receipt.md, and chat.md while keeping the task in running state for queued replies.
func (s *Service) archiveRoundReceiptForQueue(task string, cfg settings.Config, meta *workspace.Meta, draft string, next []byte, removeDraft bool) bool {
	next = []byte(rewriteReceiptSelfLinks(string(next), task))
	status := workspace.Status(string(next))
	if !workspace.IsAcceptedReceiptStatus(status) {
		_ = s.fail(task, cfg, "invalid receipt status")
		return false
	}
	head, agentAnswer := workspace.SplitAnswer(string(next))
	fm, body := workspace.ReadDocument(head)
	if fm == nil {
		fm = map[string]string{}
	}
	if agentAnswer != "" {
		evidence := filepath.Join(task, ".run", "agent-filled-reply.md")
		if err := workspace.AtomicWrite(evidence, next, 0600); err != nil {
			_ = s.fail(task, cfg, err.Error())
			return false
		}
		fm["status"], status = "needs-you", "needs-you"
		body += "\n" + i18n.Tf(cfg.Language, "runner.receipt.agent_reply_withheld", workspace.FileLink(evidence)) + "\n"
	}
	now := time.Now()
	fm["command"] = ""
	fm["updated"] = workspace.FormatTimestamp(now)
	projectDir := resolveProjectDisplayDir(s.paths.Root, cfg, meta.Project)
	body = normalizeReceiptLinks(body, task, s.paths.Root, projectDir, cfg.ExternalLinkPrefix)
	replyHeading := "## " + i18n.T(cfg.Language, "receipt.heading.reply")
	archived := []byte(sessionReceipt(strings.TrimRight(workspace.Document(fm, mergePreviousReceiptArtifacts(body, task, s.paths.Root, cfg.Language)), "\n")+"\n\n"+replyHeading+"\n", task, cfg, *meta))
	prev := filepath.Join(task, ".run", "rounds", strconv.Itoa(meta.Round)+"-receipt.md")
	_ = os.MkdirAll(filepath.Dir(prev), 0755)
	_ = workspace.AtomicWrite(prev, archived, 0600)
	_ = workspace.AtomicWrite(filepath.Join(task, ".run", "prev-receipt.md"), archived, 0600)
	_ = writeChatEntry(task, "agent", string(archived))
	if removeDraft {
		_ = os.Remove(draft)
	}
	meta.Updated, meta.HandedBack, meta.HandoffStatus, meta.AgyStartRetry = now.Format(time.RFC3339), true, status, nil
	_ = workspace.WriteMeta(task, *meta)
	conclusion := renderRunningConclusion(cfg.Language, i18n.T(cfg.Language, "runner.status.queued_continuing"), meta.RoundObjective, meta.QueuedReplies)
	_ = s.writeRunningReceiptConclusion(task, cfg, *meta, conclusion)
	slog.Info("round archived for queued continuation", "task", filepath.Base(task), "round", meta.Round, "queued_count", len(meta.QueuedReplies))
	return true
}

func upsertStatusNote(body, note string) string {
	for _, prefix := range i18n.AllValues("receipt.status_prefix") {
		if idx := strings.Index(body, "\n"+prefix); idx >= 0 {
			if end := strings.Index(body[idx+1:], "\n"); end >= 0 {
				body = body[:idx+1] + body[idx+1+end+1:]
			}
		}
	}
	for _, heading := range append(i18n.AllValues("receipt.heading.conclusion"), "结论", "Conclusion") {
		marker := "## " + heading + "\n"
		if strings.HasPrefix(body, marker) {
			if rest := strings.TrimLeft(body[len(marker):], "\n"); rest != "" {
				return marker + "\n" + note + "\n\n" + rest
			}
			return marker + "\n" + note + "\n"
		}
	}
	return note + "\n\n" + strings.TrimLeft(body, "\n")
}

func (s *Service) createNeedsYouTask(cfg settings.Config, id, requestBody, conclusion string) (string, error) {
	taskDir := s.paths.Task(id)
	if err := os.MkdirAll(filepath.Join(taskDir, ".run"), 0700); err != nil {
		return "", err
	}
	now := time.Now().Format(time.RFC3339)
	meta := workspace.Meta{Engine: cfg.DefaultExecutor, Updated: now}
	if err := workspace.WriteMeta(taskDir, meta); err != nil {
		return "", err
	}
	if err := workspace.AtomicWrite(filepath.Join(taskDir, "request.md"), []byte(requestBody), 0644); err != nil {
		return "", err
	}
	doc := sessionReceipt(workspace.Receipt("needs-you", cfg.Language, conclusion), taskDir, cfg, meta)
	if err := workspace.WriteReceipt(filepath.Join(taskDir, "receipt.md"), []byte(doc), 0644); err != nil {
		return "", err
	}
	_ = workspace.SyncViews(s.paths, cfg.ViewStyle)
	notify(cfg, s.paths.Root, id, "needs-you")
	return taskDir, nil
}
