package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
		meta.Fault = "Process ownership lost after restart; inspect prior run before resuming."
		if meta.HandedBack {
			meta.Fault = local(cfg.Language,
				"Process ownership was lost after the receipt was handed back; verify the delivered result before continuing.",
				"回执交回后失去进程管理状态；继续前请核对已交付结果。")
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
	if !isOne(t.Status, "running", "needs-you", "your-todo", "review", "later", "closed") {
		if active != nil {
			s.interrupt(t.ID)
		}
		return s.setStatus(taskPath, cfg, "needs-you", local(cfg.Language, "Invalid status; choose needs-you, later or closed.", "状态无效；请选择 needs-you、later 或 closed。"))
	}
	if handled, err := s.syncTaskModel(cfg, t, taskPath, &meta, string(data), active); err != nil || handled {
		return err
	}
	if active != nil && t.Status != "running" && (!meta.HandedBack || t.Status != meta.HandoffStatus) {
		s.interrupt(t.ID)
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
	if active == nil && t.Status == "running" && !meta.Queued && meta.AgyStartRetry == nil {
		return s.setStatus(taskPath, cfg, "needs-you", local(cfg.Language, "No round is running. Reply to continue.", "当前没有执行中的轮次；请回复以继续。"))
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
		command := strings.ToLower(strings.TrimSpace(answer))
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
			meta.Pending = meta.Pending + "\n\n" + local(cfg.Language, "Next reply:\n", "下一条答复：\n") + answer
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
		if err := appendChat(taskPath, "user", answer); err != nil {
			return err
		}
		meta.LastAnswer = rawAnswer
		if err := workspace.WriteMeta(taskPath, meta); err != nil {
			return err
		}
		if active != nil {
			if isOne(command, "stop", "停", "停止") {
				meta.Pending = ""
				_ = workspace.WriteMeta(taskPath, meta)
				s.interrupt(t.ID)
				return s.setStatus(taskPath, cfg, "needs-you", local(cfg.Language, "Stopped.", "已停止。"))
			}
			if isOne(command, "close", "closed", "archive", "archived", "关", "关掉", "关闭", "归档") {
				meta.Pending = priorPending
				if err := workspace.WriteMeta(taskPath, meta); err != nil {
					return err
				}
				s.interrupt(t.ID)
				return s.setStatus(taskPath, cfg, "closed", local(cfg.Language, "Closed.", "已归档。"))
			}
			if isOne(command, "later", "稍后", "晚点", "搁着", "先搁着", "先不做", "以后再说") {
				s.interrupt(t.ID)
				meta.Pending = priorPending
				meta.PreviousStatus = "needs-you"
				if err := workspace.WriteMeta(taskPath, meta); err != nil {
					return err
				}
				return s.setStatus(taskPath, cfg, "later", local(cfg.Language, "Paused.", "已搁置。"))
			}
			s.interrupt(t.ID)
			// The canceled process's completion handler starts the pending continuation.
			return s.setStatus(taskPath, cfg, "running", local(cfg.Language, "Interrupting current round to handle your reply.", "正在中断当前轮并处理你的答复。"))
		}
		if isOne(command, "close", "closed", "archive", "archived", "关", "关掉", "关闭", "归档") {
			meta.Pending = priorPending
			if err := workspace.WriteMeta(taskPath, meta); err != nil {
				return err
			}
			return s.setStatus(taskPath, cfg, "closed", local(cfg.Language, "Closed.", "已归档。"))
		}
		if isOne(command, "later", "稍后", "晚点", "搁着", "先搁着", "先不做", "以后再说") {
			meta.Pending = priorPending
			if t.Status != "later" {
				meta.PreviousStatus = t.Status
			}
			if err := workspace.WriteMeta(taskPath, meta); err != nil {
				return err
			}
			return s.setStatus(taskPath, cfg, "later", local(cfg.Language, "Paused.", "已搁置。"))
		}
		if t.Status == "later" && isOne(command, "now", "回来", "拿回来", "现在做") {
			meta.Pending = priorPending
			if err := workspace.WriteMeta(taskPath, meta); err != nil {
				return err
			}
			nextStatus := meta.PreviousStatus
			if !isOne(nextStatus, "needs-you", "your-todo", "review", "closed") {
				nextStatus = "needs-you"
			}
			return s.setStatus(taskPath, cfg, nextStatus, local(cfg.Language, "Resumed.", "已恢复。"))
		}
		if t.Status == "closed" && isOne(command, "restore", "恢复") {
			meta.Pending = priorPending
			if err := workspace.WriteMeta(taskPath, meta); err != nil {
				return err
			}
			note := local(cfg.Language, "Restored. Reply to continue.", "已恢复，可回复继续。")
			if _, err := os.Stat(filepath.Join(taskPath, "scratch")); errors.Is(err, os.ErrNotExist) {
				note += local(cfg.Language, " Temporary scratch files were already cleaned.", " 临时过程文件此前已清理。")
			}
			return s.setStatus(taskPath, cfg, "needs-you", note)
		}
		if isOne(command, "stop", "停", "停止") {
			meta.Pending = ""
			_ = workspace.WriteMeta(taskPath, meta)
			return s.setStatus(taskPath, cfg, "needs-you", local(cfg.Language, "Stopped.", "已停止。"))
		}
		return s.start(ctx, cfg, taskPath, meta.Pending, true)
	}
	if active == nil && t.Status == "running" && meta.PID == 0 && meta.Queued {
		return s.start(ctx, cfg, taskPath, "", false)
	}
	if active == nil && t.Status == "running" && meta.PID == 0 && meta.Pending != "" {
		return s.fail(taskPath, cfg, local(cfg.Language, "Interrupted before delivering the saved reply. Reply to continue.", "已保存答复，但续跑前中断；请回复后继续。"))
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
			return s.setStatus(taskPath, cfg, "closed", local(cfg.Language, "Completed and archived.", "已完成并归档。"), true)
		}
	}
	return nil
}

func saveDirectDraft(task string, cfg settings.Config, meta *workspace.Meta, receipt string) error {
	_, draft := workspace.SplitAnswer(receipt)
	draft = cleanAnswer(draft)
	command := strings.ToLower(draft)
	if draft == "" || draft == meta.LastAnswer || isOne(command, "later", "稍后", "晚点", "搁着", "先不做", "close", "closed", "archive", "archived", "关", "关掉", "关闭", "归档", "stop", "停", "停止") {
		return nil
	}
	saved, copiedSources, err := copyAttachmentsWithCleanup(filepath.Dir(filepath.Dir(task)), filepath.Join(task, "receipt.md"), task, draft)
	if err != nil {
		return err // The receipt still contains the draft for repair.
	}
	if meta.Pending != "" {
		meta.Pending += "\n\n" + local(cfg.Language, "Next reply:\n", "下一条答复：\n") + saved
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
	if err := appendChat(task, "user", saved); err != nil {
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
		return local(cfg.Language, name+" is disabled. Enable it, then send a new reply to continue.", name+"已停用。启用后发送新答复才能继续。")
	}
	return local(cfg.Language, "Plugin is unavailable: "+id, "插件不可用："+id)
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

func appendChat(task, role, text string) error {
	f, err := os.OpenFile(filepath.Join(task, ".run", "chat.md"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "## %s %s\n%s\n\n", time.Now().Format("2006-01-02 15:04"), role, strings.TrimSpace(text))
	return err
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
func local(lang, en, zh string) string {
	if lang == "en" {
		return en
	}
	return zh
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
	for attempt := 0; attempt < 4; attempt++ {
		current, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		source := current
		if status == "running" && workspace.Status(string(current)) != "running" {
			head, _ := workspace.SplitAnswer(string(current))
			if err := workspace.AtomicWrite(previous, []byte(head+local(cfg.Language, "## Your reply\n", "## 你的答复\n")), 0600); err != nil {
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
				body = local(cfg.Language, "## Conclusion\n", "## 结论\n")
			}
			note := local(cfg.Language, "> Status: ", "> 状态：") + conclusion
			if idx := strings.Index(body, "\n> Status: "); idx >= 0 {
				end := strings.Index(body[idx+1:], "\n")
				if end >= 0 {
					body = body[:idx+1] + body[idx+1+end+1:]
				}
			}
			if idx := strings.Index(body, "\n> 状态："); idx >= 0 {
				end := strings.Index(body[idx+1:], "\n")
				if end >= 0 {
					body = body[:idx+1] + body[idx+1+end+1:]
				}
			}
			if strings.HasPrefix(body, "## Conclusion\n") {
				body = strings.Replace(body, "## Conclusion\n", "## Conclusion\n"+note+"\n", 1)
			} else if strings.HasPrefix(body, "## 结论\n") {
				body = strings.Replace(body, "## 结论\n", "## 结论\n"+note+"\n", 1)
			} else {
				body = note + "\n" + body
			}
			body = strings.TrimRight(body, "\n") + "\n\n" + local(cfg.Language, "## Your reply", "## 你的答复") + "\n"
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
		if workspace.Status(string(current)) != status && (len(silent) == 0 || !silent[0]) {
			if err := workspace.SyncViews(s.paths, cfg.ViewStyle); err != nil {
				slog.Warn("navigation sync failed", "error", err)
			}
			notify(cfg, s.paths.Root, filepath.Base(task), status)
		}
		return nil
	}
	return fmt.Errorf("receipt changed while updating status; retry")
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
	return s.setStatus(task, cfg, "needs-you", local(cfg.Language, "Round failed: ", "本轮失败：")+reason)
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
