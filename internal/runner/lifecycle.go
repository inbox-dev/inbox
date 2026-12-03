package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type replyCommand string

const (
	cmdNone    replyCommand = ""
	cmdStop    replyCommand = "stop"
	cmdClose   replyCommand = "close"
	cmdLater   replyCommand = "later"
	cmdNow     replyCommand = "now"
	cmdRestore replyCommand = "restore"
)

func parseReplyCommand(raw string) replyCommand {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "stop", "停", "停止":
		return cmdStop
	case "close", "closed", "archive", "archived", "关", "关掉", "关闭", "归档":
		return cmdClose
	case "later", "稍后", "晚点", "搁着", "先搁着", "先不做", "以后再说":
		return cmdLater
	case "now", "回来", "拿回来", "现在做":
		return cmdNow
	case "restore", "恢复":
		return cmdRestore
	default:
		return cmdNone
	}
}

func (s *Service) handleReply(ctx context.Context, cfg settings.Config, t workspace.Task, meta *workspace.Meta, active *process, cmd replyCommand, priorPending string) error {
	switch cmd {
	case cmdStop:
		meta.Pending = ""
		_ = workspace.WriteMeta(t.Path, *meta)
		if active != nil {
			s.interrupt(t.ID)
		}
		s.stopSubtasks(t.Path, cfg, false)
		return s.setStatus(t.Path, cfg, "needs-you", i18n.T(cfg.Language, "runner.status.stopped"))
	case cmdClose:
		meta.Pending = priorPending
		if err := workspace.WriteMeta(t.Path, *meta); err != nil {
			return err
		}
		if active != nil {
			s.interrupt(t.ID)
		}
		s.stopSubtasks(t.Path, cfg, true)
		return s.setStatus(t.Path, cfg, "closed", i18n.T(cfg.Language, "runner.status.closed"))
	case cmdLater:
		if active != nil {
			s.interrupt(t.ID)
		}
		meta.Pending = priorPending
		if active != nil {
			meta.PreviousStatus = "needs-you"
		} else if t.Status != "later" {
			meta.PreviousStatus = t.Status
		}
		if err := workspace.WriteMeta(t.Path, *meta); err != nil {
			return err
		}
		return s.setStatus(t.Path, cfg, "later", i18n.T(cfg.Language, "runner.status.paused"))
	case cmdNow:
		if active == nil && t.Status == "later" {
			meta.Pending = priorPending
			if err := workspace.WriteMeta(t.Path, *meta); err != nil {
				return err
			}
			nextStatus := meta.PreviousStatus
			if !workspace.IsStopHookStatus(nextStatus) {
				nextStatus = "needs-you"
			}
			return s.setStatus(t.Path, cfg, nextStatus, i18n.T(cfg.Language, "runner.status.resumed"))
		}
	case cmdRestore:
		if active == nil && t.Status == "closed" {
			meta.Pending = priorPending
			if err := workspace.WriteMeta(t.Path, *meta); err != nil {
				return err
			}
			note := i18n.T(cfg.Language, "runner.status.restored")
			if _, err := os.Stat(filepath.Join(t.Path, "scratch")); errors.Is(err, os.ErrNotExist) {
				note = i18n.T(cfg.Language, "runner.status.restored_scratch_cleaned")
			}
			return s.setStatus(t.Path, cfg, "needs-you", note)
		}
	}
	if active != nil {
		s.interrupt(t.ID)
		// The canceled process's completion handler starts the pending continuation.
		return s.setStatus(t.Path, cfg, "running", i18n.T(cfg.Language, "runner.status.interrupting"))
	}
	if meta.IsSubtask() && !s.canStartSubtask(cfg) {
		meta.Queued = true
		if err := workspace.WriteMeta(t.Path, *meta); err != nil {
			return err
		}
		return s.setStatus(t.Path, cfg, "running", i18n.T(cfg.Language, "runner.status.queued"), true)
	}
	return s.start(ctx, cfg, t.Path, meta.Pending, true)
}

func (s *Service) task(ctx context.Context, cfg settings.Config, t workspace.Task) error {
	taskPath := t.Path
	meta, err := workspace.ReadMeta(taskPath)
	if err != nil {
		return err
	}
	// Observe stream progress from the runner goroutine; never replay a lost PID as a fresh request.
	s.mu.Lock()
	active := s.active[t.ID]
	s.mu.Unlock()
	if active == nil && meta.PID != 0 && (t.Status == "running" || meta.HandedBack) {
		if meta.ProcessIdentity != "" {
			return s.adoptProcess(ctx, cfg, t, meta)
		}
		meta.PID = 0
		meta.ProcessIdentity = ""
		meta.Fault = i18n.T(cfg.Language, "runner.fault.ownership_lost")
		if meta.HandedBack {
			meta.Fault = i18n.T(cfg.Language, "runner.fault.ownership_lost_after_handoff")
		}
		if err := workspace.WriteMeta(taskPath, meta); err != nil {
			return err
		}
		return s.fail(taskPath, cfg, meta.Fault)
	}
	receiptPath := filepath.Join(taskPath, "receipt.md")
	data, err := os.ReadFile(receiptPath)
	if err != nil {
		return err
	}
	request, err := os.ReadFile(filepath.Join(taskPath, "request.md"))
	if err != nil {
		return err
	}
	requestFields, _ := workspace.ReadDocument(string(request))
	if !plugins.AllowTask(cfg, requestFields["plugin"], taskPath) {
		if active != nil {
			s.interrupt(t.ID)
		}
		return s.holdDisabledPlugin(taskPath, cfg, string(data), t.Status)
	}
	if !workspace.IsValidStatus(t.Status) {
		if active != nil {
			s.interrupt(t.ID)
		}
		return s.setStatus(taskPath, cfg, "needs-you", i18n.T(cfg.Language, "runner.status.invalid"))
	}
	if handled, err := s.syncTaskModel(cfg, t, taskPath, &meta, string(data), active); err != nil || handled {
		return err
	}
	if active != nil && t.Status != "running" && (!meta.HandedBack || t.Status != meta.HandoffStatus) {
		s.interrupt(t.ID)
		if t.Status == "closed" || t.Status == "needs-you" || t.Status == "your-todo" {
			s.stopSubtasks(taskPath, cfg, t.Status == "closed")
		}
		if err := saveDirectDraft(taskPath, cfg, &meta, string(data)); err != nil {
			return err
		}
		if t.Status == "later" {
			meta.PreviousStatus = "needs-you"
			if err := workspace.WriteMeta(taskPath, meta); err != nil {
				return err
			}
		}
		slog.Info("direct status stopped round", "task", t.ID, "status", t.Status)
		return nil
	}
	if active == nil && t.Status == "closed" {
		s.stopSubtasks(taskPath, cfg, true)
	}
	if active == nil && t.Status == "running" && !meta.Queued && meta.AgyStartRetry == nil {
		return s.setStatus(taskPath, cfg, "needs-you", i18n.T(cfg.Language, "runner.status.no_running_round"))
	}
	if active == nil && t.Status == "running" && meta.AgyStartRetry != nil {
		if !time.Now().Before(meta.AgyStartRetry.RetryAt) {
			retry := *meta.AgyStartRetry
			return s.startWithOptions(ctx, cfg, taskPath, retry.Answer, retry.Resume, &retry)
		}
		// Still waiting for backoff; allow user replies below to preempt cleanly.
	}
	_, directAnswer := workspace.SplitAnswer(string(data))
	directAnswer = cleanAnswer(directAnswer)
	mailbox, queued, err := oldestReply(taskPath)
	if err != nil {
		return err
	}
	answer := queued
	fromMailbox := mailbox != ""
	if !fromMailbox {
		answer = directAnswer
	}
	if answer != "" && (fromMailbox || quiet(receiptPath, cfg.QuietSeconds)) {
		cmd := parseReplyCommand(answer)
		if !fromMailbox && answer == meta.LastAnswer {
			return nil
		}
		rawAnswer := answer
		var copiedSources []string
		answer, copiedSources, err = copyAttachmentsWithCleanup(s.paths.Root, receiptPath, taskPath, answer)
		if err != nil {
			return err
		}

		priorPending := meta.Pending
		if meta.Pending != "" {
			meta.Pending = meta.Pending + "\n\n" + i18n.T(cfg.Language, "runner.reply.next_prefix") + answer
		} else {
			meta.Pending = answer
		}
		// Persist the outbox before acknowledging either direct editor text or
		// the durable mailbox entry. A failed dispatch needs an explicit reply.
		if err := workspace.WriteMeta(taskPath, meta); err != nil {
			return err
		}
		cleanupAttachments(copiedSources)
		if fromMailbox {
			if err := archiveReply(taskPath, mailbox); err != nil {
				return err
			}
		}
		if err := appendReply(taskPath, answer); err != nil {
			return err
		}
		if err := writeChatEntry(taskPath, "user", answer); err != nil {
			return err
		}
		meta.LastAnswer = rawAnswer
		if err := workspace.WriteMeta(taskPath, meta); err != nil {
			return err
		}
		return s.handleReply(ctx, cfg, t, &meta, active, cmd, priorPending)
	}
	if active == nil && t.Status == "running" && meta.PID == 0 && meta.Queued {
		if meta.IsSubtask() && !s.canStartSubtask(cfg) {
			return nil
		}
		if meta.Pending != "" {
			return s.start(ctx, cfg, taskPath, meta.Pending, meta.SessionID != "")
		}
		return s.start(ctx, cfg, taskPath, "", false)
	}
	if active == nil && t.Status == "running" && meta.PID == 0 && meta.Pending != "" {
		return s.fail(taskPath, cfg, i18n.T(cfg.Language, "runner.fault.interrupted_before_reply"))
	}
	if active == nil && t.Status == "closed" {
		if err := s.sweepScratch(taskPath, cfg, meta); err != nil {
			return err
		}
		if err := s.sweepClosedStreams(taskPath, cfg, meta); err != nil {
			return err
		}
	}
	if active == nil && t.Status == "review" && cfg.ReviewSeconds > 0 && meta.Updated != "" {
		if when, ok := workspace.ParseTimestamp(meta.Updated); ok && time.Since(when) > time.Duration(cfg.ReviewSeconds)*time.Second {
			return s.setStatus(taskPath, cfg, "closed", i18n.T(cfg.Language, "runner.status.auto_archived"), true)
		}
	}
	return nil
}

func saveDirectDraft(task string, cfg settings.Config, meta *workspace.Meta, receipt string) error {
	_, draft := workspace.SplitAnswer(receipt)
	draft = cleanAnswer(draft)
	cmd := parseReplyCommand(draft)
	if draft == "" || draft == meta.LastAnswer || cmd == cmdLater || cmd == cmdClose || cmd == cmdStop {
		return nil
	}
	saved, copiedSources, err := copyAttachmentsWithCleanup(filepath.Dir(filepath.Dir(task)), filepath.Join(task, "receipt.md"), task, draft)
	if err != nil {
		return err // The receipt still contains the draft for repair.
	}
	if meta.Pending != "" {
		meta.Pending += "\n\n" + i18n.T(cfg.Language, "runner.reply.next_prefix") + saved
	} else {
		meta.Pending = saved
	}
	if err := workspace.WriteMeta(task, *meta); err != nil {
		return err
	}
	cleanupAttachments(copiedSources)
	if err := appendReply(task, saved); err != nil {
		return err
	}
	if err := writeChatEntry(task, "user", saved); err != nil {
		return err
	}
	meta.LastAnswer = draft
	return workspace.WriteMeta(task, *meta)
}

func (s *Service) holdDisabledPlugin(task string, cfg settings.Config, receipt, status string) error {
	held, err := holdQueuedReplies(task)
	if err != nil {
		return err
	}
	if status == "running" {
		note := disabledPluginMessage(cfg, plugins.TaskPlugin(task))
		if len(held) > 0 {
			note += " " + workspace.FileLink(held[0])
		}
		if err := s.setStatus(task, cfg, "needs-you", note); err != nil {
			return err
		}
	}
	meta, err := workspace.ReadMeta(task)
	if err != nil {
		return err
	}
	_, draft := workspace.SplitAnswer(receipt)
	if draft = cleanAnswer(draft); draft != "" {
		meta.LastAnswer = draft
	}
	meta.Queued = false
	if err := workspace.WriteMeta(task, meta); err != nil {
		return err
	}
	if len(held) > 0 {
		slog.Info("plugin replies held", "task", filepath.Base(task), "plugin", plugins.TaskPlugin(task), "count", len(held))
	}
	return nil
}

func disabledPluginMessage(cfg settings.Config, id string) string {
	if p, ok := plugins.DefaultRegistry().Get(id); ok {
		name := p.Descriptor(cfg.Language, cfg.Plugins[id]).Name
		return i18n.Tf(cfg.Language, "runner.plugin.disabled", name)
	}
	return i18n.Tf(cfg.Language, "runner.plugin.unavailable", id)
}

func holdQueuedReplies(task string) ([]string, error) {
	source := filepath.Join(task, ".run", "reply-inbox")
	entries, err := os.ReadDir(source)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var held []string
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		from := filepath.Join(source, entry.Name())
		info, err := os.Lstat(from)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return held, err
		}
		if !info.Mode().IsRegular() {
			return held, fmt.Errorf("reply mailbox must be a regular file")
		}
		folder := filepath.Join(task, ".run", "held-replies")
		if err := os.MkdirAll(folder, 0700); err != nil {
			return held, err
		}
		to := filepath.Join(folder, strconv.FormatInt(time.Now().UnixNano(), 10)+"-"+entry.Name())
		if err := os.Rename(from, to); err != nil {
			return held, err
		}
		held = append(held, to)
	}
	return held, nil
}
func cleanAnswer(s string) string {
	s = strings.ReplaceAll(s, "&nbsp;", "")
	for {
		a := strings.Index(s, "<!--")
		if a < 0 {
			break
		}
		b := strings.Index(s[a+4:], "-->")
		if b < 0 {
			break
		}
		s = s[:a] + s[a+4+b+3:]
	}
	return strings.TrimSpace(s)
}
func isOne(s string, words ...string) bool {
	for _, w := range words {
		if s == w {
			return true
		}
	}
	return false
}
func oldestReply(task string) (path, text string, err error) {
	dir := filepath.Join(task, ".run", "reply-inbox")
	entries, e := os.ReadDir(dir)
	if errors.Is(e, os.ErrNotExist) {
		return "", "", nil
	}
	if e != nil {
		return "", "", e
	}
	type candidate struct {
		path     string
		modified time.Time
	}
	files := []candidate{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		target := filepath.Join(dir, entry.Name())
		info, e := os.Lstat(target)
		if e != nil {
			return "", "", e
		}
		if !info.Mode().IsRegular() {
			return "", "", fmt.Errorf("reply mailbox must be a regular file")
		}
		files = append(files, candidate{target, info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].modified.Equal(files[j].modified) {
			return files[i].path < files[j].path
		}
		return files[i].modified.Before(files[j].modified)
	})
	if len(files) == 0 {
		return "", "", nil
	}
	data, e := os.ReadFile(files[0].path)
	if e != nil {
		return "", "", e
	}
	return files[0].path, strings.TrimSpace(string(data)), nil
}
func archiveReply(task, path string) error {
	dir := filepath.Join(task, ".run", "reply-archive")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return os.Rename(path, filepath.Join(dir, strconv.FormatInt(time.Now().UnixNano(), 10)+"-"+filepath.Base(path)))
}

func appendReply(task, text string) error {
	f, err := os.OpenFile(filepath.Join(task, "replies.md"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "## %s\n%s\n\n", time.Now().Format("2006-01-02 15:04"), text)
	return err
}
func (s *Service) setStatus(task string, cfg settings.Config, status, conclusion string, silent ...bool) error {
	if status == "" {
		status = "needs-you"
	}
	meta, err := workspace.ReadMeta(task)
	if err != nil {
		return err
	}
	path := filepath.Join(task, "receipt.md")
	previous := filepath.Join(task, ".run", "prev-receipt.md")
	replyHeading := "## " + i18n.T(cfg.Language, "receipt.heading.reply")
	for attempt := 0; attempt < 4; attempt++ {
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		source := current
		if status == "running" && workspace.Status(string(current)) != "running" {
			head, _ := workspace.SplitAnswer(string(current))
			if err := workspace.AtomicWrite(previous, []byte(head+replyHeading+"\n"), 0600); err != nil {
				return err
			}
		}
		if status != "running" && workspace.Status(string(current)) == "running" {
			if old, err := os.ReadFile(previous); err == nil {
				source = old
			}
		}
		_, pending := workspace.SplitAnswer(string(current))
		if cleanAnswer(pending) == meta.LastAnswer {
			pending = ""
		}
		now := time.Now()
		var next string
		if status == "running" {
			next = workspace.Receipt(status, cfg.Language, conclusion)
		} else {
			head, _ := workspace.SplitAnswer(string(source))
			fields, body := workspace.ReadDocument(head)
			if fields == nil {
				fields = map[string]string{}
			}
			fields["status"] = status
			fields["updated"] = workspace.FormatTimestamp(now)
			if strings.TrimSpace(body) == "" {
				body = "## " + i18n.T(cfg.Language, "receipt.heading.conclusion") + "\n"
			}
			note := i18n.T(cfg.Language, "receipt.status_prefix") + conclusion
			for _, prefix := range i18n.AllValues("receipt.status_prefix") {
				if idx := strings.Index(body, "\n"+prefix); idx >= 0 {
					if end := strings.Index(body[idx+1:], "\n"); end >= 0 {
						body = body[:idx+1] + body[idx+1+end+1:]
					}
				}
			}
			inserted := false
			for _, heading := range i18n.AllValues("receipt.heading.conclusion") {
				marker := "## " + heading + "\n"
				if strings.HasPrefix(body, marker) {
					body = strings.Replace(body, marker, marker+note+"\n", 1)
					inserted = true
					break
				}
			}
			if !inserted {
				body = note + "\n" + body
			}
			body = strings.TrimRight(body, "\n") + "\n\n" + replyHeading + "\n"
			next = workspace.Document(fields, body)
		}
		next = sessionReceipt(next, task, cfg, meta)
		meta.ReceiptEngine, meta.ReceiptModel, meta.ReceiptEffort = receiptModelFields(cfg, meta)
		if strings.TrimSpace(pending) != "" {
			next = strings.TrimRight(next, "\n") + "\n" + pending + "\n"
		}
		latest, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, latest) {
			continue
		}
		if err := workspace.AtomicWrite(path, []byte(next), 0644); err != nil {
			return err
		}
		meta.Updated = now.Format(time.RFC3339)
		if status != "running" {
			meta.AgyStartRetry = nil
		}
		if err := workspace.WriteMeta(task, meta); err != nil {
			return err
		}
		slog.Info("status change", "task", filepath.Base(task), "status", status)
		if workspace.Status(string(current)) != status {
			if len(silent) == 0 || !silent[0] {
				if err := workspace.SyncViews(s.paths, cfg.ViewStyle); err != nil {
					slog.Warn("navigation sync failed", "error", err)
				}
				if shouldNotifyTask(meta, status) {
					notify(cfg, s.paths.Root, filepath.Base(task), status)
				}
			}
		}
		return nil
	}
	return fmt.Errorf("receipt changed while updating status; retry")
}

// shouldNotifyTask suppresses desktop notifications for routine subtask
// lifecycle transitions while still alerting when a subtask fails or needs user input.
func shouldNotifyTask(meta workspace.Meta, status string) bool {
	if !meta.IsSubtask() {
		return true
	}
	if meta.Fault != "" {
		return true
	}
	return status == "needs-you" || status == "your-todo"
}

func (s *Service) stopSubtasks(parentPath string, cfg settings.Config, closeChildren bool) {
	stoppedCount := s.stopSubtasksRecursive(parentPath, cfg, closeChildren, map[string]bool{filepath.Base(parentPath): true})
	if stoppedCount > 0 {
		slog.Info("subtasks halted with parent", "parent", filepath.Base(parentPath), "count", stoppedCount, "closed", closeChildren)
		s.signalWake()
	}
}

func (s *Service) stopSubtasksRecursive(parentPath string, cfg settings.Config, closeChildren bool, visited map[string]bool) int {
	refs, err := workspace.ReadSubtasks(parentPath)
	if err != nil || len(refs) == 0 {
		return 0
	}
	stoppedCount := 0
	for _, ref := range refs {
		if visited[ref.ID] {
			continue
		}
		visited[ref.ID] = true
		childPath := s.paths.Task(ref.ID)
		stoppedCount += s.stopSubtasksRecursive(childPath, cfg, closeChildren, visited)
		receiptRaw, readErr := os.ReadFile(filepath.Join(childPath, "receipt.md"))
		if readErr != nil {
			continue
		}
		status := workspace.Status(string(receiptRaw))
		if status == "closed" {
			continue
		}
		s.mu.Lock()
		childActive := s.active[ref.ID] != nil
		s.mu.Unlock()
		childMeta, _ := workspace.ReadMeta(childPath)
		if !childActive && !childMeta.Queued && !closeChildren {
			continue
		}
		if childActive {
			s.interrupt(ref.ID)
		}
		childMeta.Queued = false
		childMeta.Pending = ""
		_ = workspace.WriteMeta(childPath, childMeta)
		targetStatus := "needs-you"
		note := i18n.T(cfg.Language, "runner.status.stopped")
		if closeChildren {
			targetStatus = "closed"
			note = i18n.T(cfg.Language, "runner.status.closed")
		}
		_ = s.setStatus(childPath, cfg, targetStatus, note, true)
		stoppedCount++
	}
	return stoppedCount
}
func (s *Service) fail(task string, cfg settings.Config, reason string) error {
	meta, err := workspace.ReadMeta(task)
	if err != nil {
		return err
	}
	meta.Fault = reason
	meta.PID = 0
	meta.ProcessIdentity = ""
	resetTailState(task)
	_ = os.Remove(filepath.Join(task, ".run", "stdin.txt"))
	meta.AgyStartRetry = nil
	_ = workspace.WriteMeta(task, meta)
	return s.setStatus(task, cfg, "needs-you", i18n.Tf(cfg.Language, "runner.fault.round_failed", reason))
}
func (s *Service) interrupt(id string) {
	s.mu.Lock()
	job := s.active[id]
	if job != nil {
		job.interrupted = true
		job.cancel()
	}
	s.mu.Unlock()
	slog.Info("round interrupted", "task", id)
}
