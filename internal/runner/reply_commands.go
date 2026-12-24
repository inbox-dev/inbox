package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const maxObjectiveRunes = 140

func summarizeObjective(request []byte, answer string) string {
	raw := strings.TrimSpace(answer)
	if raw == "" {
		_, body := workspace.ReadDocument(string(request))
		raw = body
	}
	text := strings.TrimLeft(compactOneLine(raw), "#>- ")
	return truncateRunes(strings.TrimSpace(text), maxObjectiveRunes)
}

func buildInitialRunningConclusion(lang, objective string, queued []string, retry *workspace.AgyStartRetry) string {
	notice := i18n.T(lang, "runner.status.running")
	if retry != nil {
		reason := retry.Reason
		if reason == "" {
			reason = "EOF"
		}
		notice = i18n.Tf(lang, "runner.status.startup_retry", reason, retry.Attempt, len(agyStartRetryDelays))
	}
	return renderRunningConclusion(lang, notice, objective, queued)
}

func renderRunningConclusion(lang, baseNotice, objective string, queued []string) string {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(baseNotice))
	if obj := strings.TrimSpace(objective); obj != "" {
		b.WriteString("\n\n> " + i18n.Tf(lang, "runner.progress.objective", obj))
	}
	if len(queued) > 0 {
		b.WriteString("\n\n### " + i18n.T(lang, "runner.progress.queued_heading") + "\n")
		for i, item := range queued {
			fmt.Fprintf(&b, "%d. %s\n", i+1, truncateRunes(compactOneLine(item), maxObjectiveRunes))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

type replyCommand string

const (
	cmdNone    replyCommand = ""
	cmdStop    replyCommand = "stop"
	cmdClose   replyCommand = "close"
	cmdKeep    replyCommand = "keep"
	cmdPin     replyCommand = "pin"
	cmdLater   replyCommand = "later"
	cmdNow     replyCommand = "now"
	cmdRestore replyCommand = "restore"
	cmdQueue   replyCommand = "queue"
	cmdCompact replyCommand = "compact"
	cmdModel   replyCommand = "model"
	cmdEffort  replyCommand = "effort"
)

var queueReplyPrefixes = []string{
	"next:", "next：",
	"queue:", "queue：",
}

var keepReplyPrefixes = []string{
	"keep:", "keep：",
	"idea:", "idea：",
}

func parseReplyCommand(raw string) replyCommand {
	trimmed := strings.TrimSpace(raw)
	switch strings.ToLower(trimmed) {
	case "stop", "/stop":
		return cmdStop
	case "close", "closed", "archive", "archived", "/close", "/closed", "/archive", "/archived":
		return cmdClose
	case "keep", "idea", "/keep", "/idea":
		return cmdKeep
	case "pin", "/pin":
		return cmdPin
	case "later", "/later":
		return cmdLater
	case "now", "/now":
		return cmdNow
	case "restore", "/restore":
		return cmdRestore
	case "/compact":
		return cmdCompact
	}
	if name, args, ok := parseLeadingSlashCommand(trimmed); ok {
		switch name {
		case "keep", "idea":
			return cmdKeep
		case "pin":
			return cmdPin
		case "compact":
			if args == "" {
				return cmdCompact
			}
		case "model":
			if args == "" || isValidModelSlashArg(args) {
				return cmdModel
			}
		case "effort":
			if args == "" || isValidEffortSlashArg(args) {
				return cmdEffort
			}
		}
	}
	if _, ok := extractKeepReply(raw); ok {
		return cmdKeep
	}
	if _, ok := extractPinReply(raw); ok {
		return cmdPin
	}
	if _, ok := extractQueuedReply(raw); ok {
		return cmdQueue
	}
	return cmdNone
}

func extractKeepReply(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	for _, prefix := range keepReplyPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(trimmed[len(prefix):]), true
		}
	}
	if name, args, ok := parseLeadingSlashCommand(trimmed); ok && (name == "keep" || name == "idea") && args != "" {
		return args, true
	}
	return "", false
}

func extractQueuedReply(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	for _, prefix := range queueReplyPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return strings.TrimSpace(trimmed[len(prefix):]), true
		}
	}
	return "", false
}

func joinQueuedReplies(lang string, items []string) string {
	if len(items) == 0 {
		return ""
	}
	var out string
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if out == "" {
			out = item
		} else {
			out += "\n\n" + i18n.T(lang, "runner.reply.next_prefix") + item
		}
	}
	return out
}

func prependQueuedToPending(lang string, queued []string, pending string) string {
	prefix := joinQueuedReplies(lang, queued)
	if prefix == "" {
		return pending
	}
	if strings.TrimSpace(pending) == "" {
		return prefix
	}
	return prefix + "\n\n" + i18n.T(lang, "runner.reply.next_prefix") + pending
}

func appendPreservedQueuedNote(lang, reason string, queued []string) string {
	if len(queued) == 0 {
		return reason
	}
	lines := make([]string, 0, len(queued))
	for i, item := range queued {
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, truncateRunes(compactOneLine(item), maxObjectiveRunes)))
	}
	return reason + i18n.Tf(lang, "runner.fault.queued_preserved", strings.Join(lines, "\n"))
}

func (s *Service) processTaskReply(ctx context.Context, cfg settings.Config, t workspace.Task, meta *workspace.Meta, active *process, answer string, fromMailbox bool, mailbox string) error {
	cmd := parseReplyCommand(answer)
	if !fromMailbox && answer == meta.LastAnswer {
		return nil
	}
	rawAnswer := answer
	if cmd == cmdQueue {
		payload, _ := extractQueuedReply(answer)
		if payload == "" {
			return nil
		}
		if active != nil && t.Status == "running" {
			return s.handleQueuedReply(cfg, t, meta, payload, rawAnswer, fromMailbox, mailbox)
		}
		answer = payload
		cmd = cmdNone
	}
	receiptPath := filepath.Join(t.Path, "receipt.md")
	var copiedSources []string
	var err error
	answer, copiedSources, err = copyAttachmentsWithCleanup(s.paths.Root, receiptPath, t.Path, answer)
	if err != nil {
		return err
	}
	priorPending := meta.Pending
	if cmd == cmdNone && len(meta.QueuedReplies) > 0 {
		meta.Pending = prependQueuedToPending(cfg.Language, meta.QueuedReplies, meta.Pending)
		meta.QueuedReplies = nil
	}
	if meta.Pending != "" {
		meta.Pending = meta.Pending + "\n\n" + i18n.T(cfg.Language, "runner.reply.next_prefix") + answer
	} else {
		meta.Pending = answer
	}
	if err := workspace.WriteMeta(t.Path, *meta); err != nil {
		return err
	}
	cleanupAttachments(copiedSources)
	if fromMailbox {
		if err := archiveReply(t.Path, mailbox); err != nil {
			return err
		}
	}
	if err := appendReply(t.Path, answer); err != nil {
		return err
	}
	if err := writeChatEntry(t.Path, "user", answer); err != nil {
		return err
	}
	meta.LastAnswer = rawAnswer
	if err := workspace.WriteMeta(t.Path, *meta); err != nil {
		return err
	}
	if handled, err := s.handleSlashReply(ctx, cfg, t, meta, active, cmd, priorPending); handled {
		return err
	}
	return s.handleReply(ctx, cfg, t, meta, active, cmd, priorPending)
}

func (s *Service) handleQueuedReply(cfg settings.Config, t workspace.Task, meta *workspace.Meta, payload, rawAnswer string, fromMailbox bool, mailbox string) error {
	receiptPath := filepath.Join(t.Path, "receipt.md")
	payload, copiedSources, err := copyAttachmentsWithCleanup(s.paths.Root, receiptPath, t.Path, payload)
	if err != nil {
		return err
	}
	meta.QueuedReplies = append(meta.QueuedReplies, payload)
	if err := workspace.WriteMeta(t.Path, *meta); err != nil {
		return err
	}
	cleanupAttachments(copiedSources)
	if fromMailbox {
		if err := archiveReply(t.Path, mailbox); err != nil {
			return err
		}
	}
	if err := appendReply(t.Path, payload); err != nil {
		return err
	}
	if err := writeChatEntry(t.Path, "user", payload); err != nil {
		return err
	}
	meta.LastAnswer = rawAnswer
	if err := workspace.WriteMeta(t.Path, *meta); err != nil {
		return err
	}
	conclusion := renderRunningConclusion(cfg.Language, i18n.T(cfg.Language, "runner.status.running"), meta.RoundObjective, meta.QueuedReplies)
	if err := s.writeRunningReceiptConclusion(t.Path, cfg, *meta, conclusion); err != nil {
		return err
	}
	slog.Info("reply queued for next round", "task", t.ID, "queued_count", len(meta.QueuedReplies))
	return nil
}

func readFinalReplyText(task string, state *eventState) string {
	var final string
	if state != nil {
		state.mu.RLock()
		final = state.final
		state.mu.RUnlock()
	}
	if content, err := os.ReadFile(filepath.Join(task, ".run", "last-message.md")); err == nil && strings.TrimSpace(string(content)) != "" {
		final = string(content)
	}
	return strings.TrimSpace(final)
}

func (s *Service) loadCompletedReceiptDraft(task string, cfg settings.Config, meta *workspace.Meta, state *eventState, draft, classifiedStatus string) ([]byte, bool) {
	next, err := os.ReadFile(draft)
	if errors.Is(err, os.ErrNotExist) {
		final := readFinalReplyText(task, state)
		if final == "" {
			_ = s.fail(task, cfg, "no receipt or final message")
			return nil, false
		}
		return buildReceiptFromFinalReply(task, s.paths.Root, cfg, meta, final, classifiedStatus), true
	}
	if err != nil {
		_ = s.fail(task, cfg, err.Error())
		return nil, false
	}
	return next, true
}

func (s *Service) dispatchQueuedContinuation(parent context.Context, cfg settings.Config, task string, meta workspace.Meta) {
	if len(meta.QueuedReplies) == 0 || parent.Err() != nil || !plugins.TaskAllowed(cfg, task) {
		return
	}
	current, err := os.ReadFile(filepath.Join(task, "receipt.md"))
	if err != nil || workspace.Status(string(current)) != "running" {
		return
	}
	queued := joinQueuedReplies(cfg.Language, meta.QueuedReplies)
	meta.QueuedReplies = nil
	if err := workspace.WriteMeta(task, meta); err != nil {
		_ = s.fail(task, cfg, err.Error())
		return
	}
	if queued == "" {
		return
	}
	if err := s.start(parent, cfg, task, queued, true); err != nil {
		_ = s.fail(task, cfg, err.Error())
	}
}
