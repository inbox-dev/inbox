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
	"regexp"
	"strconv"
	"strings"
	"time"
)

func joinRegexAlts(values []string, extra ...string) string {
	all := make([]string, 0, len(values)+len(extra))
	for _, v := range values {
		all = append(all, regexp.QuoteMeta(v))
	}
	for _, v := range extra {
		all = append(all, regexp.QuoteMeta(v))
	}
	return strings.Join(all, "|")
}

var handoffConclusion = regexp.MustCompile(`(?m)^## (?:` + joinRegexAlts(i18n.AllValues("receipt.heading.conclusion")) + `)[ \t]*\r?$`)

func completeHandoff(raw string) bool {
	status := workspace.Status(raw)
	if !workspace.IsHandoffStatus(status) {
		return false
	}
	head, answer := workspace.SplitAnswer(raw)
	if head == raw || answer != "" {
		return false
	}
	_, body := workspace.ReadDocument(head)
	marker := handoffConclusion.FindStringIndex(body)
	if marker == nil {
		return false
	}
	conclusion := body[marker[1]:]
	if next := strings.Index(conclusion, "\n## "); next >= 0 {
		conclusion = conclusion[:next]
	}
	return strings.TrimSpace(commentsRE.ReplaceAllString(conclusion, "")) != ""
}

func codexHomeDir() string {
	if home := os.Getenv("CODEX_HOME"); home != "" {
		return home
	}
	userHome, _ := os.UserHomeDir()
	return filepath.Join(userHome, ".codex")
}

func applyCodexRoundMetrics(meta *workspace.Meta, m codexRoundMetrics) {
	if len(m.Quota) > 0 {
		meta.Quota, meta.QuotaAt = m.Quota, m.QuotaAt
	}
	if m.ContextWindow > 0 {
		meta.ContextWindow = m.ContextWindow
	}
	if m.ContextTokens > 0 {
		meta.ContextTokens = m.ContextTokens
	}
}

// prefetchReadyCodexMetrics snapshots Codex rollout metrics outside s.ioMu for
// active Codex tasks whose next-receipt.md draft is already quiet on disk.
func (s *Service) prefetchReadyCodexMetrics() map[string]codexRoundMetrics {
	type candidate struct {
		id      string
		session string
	}
	s.mu.Lock()
	var candidates []candidate
	for id, job := range s.active {
		if job == nil || job.interrupted {
			continue
		}
		session := ""
		if job.state != nil {
			job.state.mu.RLock()
			session = job.state.session
			job.state.mu.RUnlock()
		}
		candidates = append(candidates, candidate{id: id, session: session})
	}
	s.mu.Unlock()
	if len(candidates) == 0 {
		return nil
	}
	var out map[string]codexRoundMetrics
	for _, c := range candidates {
		taskDir := s.paths.Task(c.id)
		info, err := os.Stat(filepath.Join(taskDir, ".run", "next-receipt.md"))
		if err != nil || !info.Mode().IsRegular() || time.Since(info.ModTime()) < 250*time.Millisecond {
			continue
		}
		meta, err := workspace.ReadMeta(taskDir)
		if err != nil || meta.HandedBack || meta.Engine != "codex" {
			continue
		}
		if c.session != "" {
			meta.SessionID = c.session
		}
		if meta.SessionID == "" {
			continue
		}
		metrics, err := readRoundCodexMetrics(codexHomeDir(), meta)
		if err != nil {
			slog.Warn("pre-handoff codex metrics snapshot failed", "task", c.id, "error", err)
		}
		if out == nil {
			out = make(map[string]codexRoundMetrics)
		}
		out[c.id] = metrics
	}
	return out
}

// A finished handoff file is authoritative even while the CLI is shutting down.
// The active process remains owned so a reply can interrupt it and resume the session.
func (s *Service) publishReadyReceipt(cfg settings.Config, t workspace.Task) error {
	return s.publishReadyReceiptWithMetrics(cfg, t, nil)
}

func (s *Service) publishReadyReceiptWithMetrics(cfg settings.Config, t workspace.Task, preloaded map[string]codexRoundMetrics) error {
	if t.Status != "running" {
		return nil
	}
	s.mu.Lock()
	job := s.active[t.ID]
	interrupted := job != nil && job.interrupted
	s.mu.Unlock()
	if job == nil || interrupted || !plugins.TaskAllowed(cfg, t.Path) {
		return nil
	}
	meta, err := workspace.ReadMeta(t.Path)
	if err != nil || meta.HandedBack {
		return err
	}
	if job.state != nil {
		job.state.mu.RLock()
		if (job.state.failed != "" && meta.Engine != "agy") || (meta.Engine == "grok" && !job.state.completed) {
			job.state.mu.RUnlock()
			return nil
		}
		if job.state.session != "" {
			meta.SessionID = job.state.session
		}
		if len(job.state.usage) > 0 {
			meta.Usage = job.state.usage
		}
		if job.state.contextTokens > 0 {
			meta.ContextTokens = job.state.contextTokens
		}
		if job.state.contextWindow > 0 {
			meta.ContextWindow = job.state.contextWindow
		}
		if job.state.steps > meta.Steps {
			meta.Steps = job.state.steps
		}
		job.state.mu.RUnlock()
	}
	draft := filepath.Join(t.Path, ".run", "next-receipt.md")
	info, err := os.Stat(draft)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	quietFor := 250 * time.Millisecond
	if meta.Engine == "agy" {
		quietFor = 5 * time.Second
	}
	if !info.Mode().IsRegular() || time.Since(info.ModTime()) < quietFor {
		return nil
	}
	raw, err := os.ReadFile(draft)
	if err != nil {
		return err
	}
	if !completeHandoff(string(raw)) {
		return nil
	}
	if !workspace.IsHandoffStatus(workspace.Status(string(raw))) {
		return nil
	}
	if current, err := os.ReadFile(filepath.Join(t.Path, "receipt.md")); err != nil {
		return err
	} else if workspace.Status(string(current)) != "running" {
		return nil
	}
	if meta.Engine == "codex" && meta.SessionID != "" {
		if metrics, ok := preloaded[t.ID]; ok {
			applyCodexRoundMetrics(&meta, metrics)
		} else if preloaded == nil {
			// Direct callers (e.g. unit tests) without a tick prefetch still populate metrics.
			metrics, err := readRoundCodexMetrics(codexHomeDir(), meta)
			if err != nil {
				slog.Warn("pre-handoff codex metrics snapshot failed", "task", t.ID, "error", err)
			} else {
				applyCodexRoundMetrics(&meta, metrics)
			}
		}
	}
	if !s.acceptReceipt(t.Path, cfg, meta, draft, raw, meta.Engine) {
		return nil
	}
	slog.Info("receipt handed back", "task", t.ID, "process_running", true)
	return nil
}

func (s *Service) finish(parent context.Context, cfg settings.Config, task, engine string, state *eventState, waitErr error, job *process) {
	// Native history lookup can be slow; do not hold the task transition lock.
	quotaMeta, _ := workspace.ReadMeta(task)
	if state.session != "" {
		quotaMeta.SessionID = state.session
	}
	var codexMetrics codexRoundMetrics
	if engine == "codex" {
		metrics, err := readRoundCodexMetrics(codexHomeDir(), quotaMeta)
		if err != nil {
			slog.Warn("quota snapshot failed", "task", filepath.Base(task), "error", err)
		}
		codexMetrics = metrics
		slog.Info("quota snapshot", "task", filepath.Base(task), "available", len(metrics.Quota) > 0, "context_window", metrics.ContextWindow)
	}
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	defer func() {
		if err := workspace.SyncViews(s.paths, s.currentViewStyle()); err != nil {
			slog.Warn("navigation sync failed", "error", err)
		}
	}()
	s.mu.Lock()
	interrupted := job.interrupted
	wasSubtask := job.isSubtask
	if s.active[filepath.Base(task)] == job {
		delete(s.active, filepath.Base(task))
	}
	s.mu.Unlock()
	if wasSubtask {
		s.signalWake()
	}
	meta, err := workspace.ReadMeta(task)
	if err != nil {
		slog.Error("metadata lost", "task", filepath.Base(task), "error", err)
		return
	}
	meta.PID = 0
	meta.ProcessIdentity = ""
	resetTailState(task)
	_ = os.Remove(filepath.Join(task, ".run", "stdin.txt"))
	if state.session != "" && meta.Engine == engine {
		meta.SessionID = state.session
	}
	if len(state.usage) > 0 {
		meta.Usage = state.usage
	}
	if state.contextTokens > 0 {
		meta.ContextTokens = state.contextTokens
	}
	if state.contextWindow > 0 {
		meta.ContextWindow = state.contextWindow
	}
	if state.steps > meta.Steps {
		meta.Steps = state.steps
	}
	if engine == "codex" && quotaMeta.Started == meta.Started && quotaMeta.SessionID == meta.SessionID {
		applyCodexRoundMetrics(&meta, codexMetrics)
	}
	_ = workspace.WriteMeta(task, meta)
	draft := filepath.Join(task, ".run", "next-receipt.md")
	currentReceipt, readErr := os.ReadFile(filepath.Join(task, "receipt.md"))
	if readErr != nil {
		slog.Error("receipt unreadable at completion", "task", filepath.Base(task), "error", readErr)
		return
	}
	currentCfg, cfgErr := s.loadConfig()
	if cfgErr == nil {
		cfg = currentCfg
	}
	if meta.HandedBack {
		if engine == "agy" {
			_ = os.Remove(draft)
			slog.Info("agy exited after receipt", "task", filepath.Base(task), "failed_event", state.failed != "", "exit_error", waitErr != nil)
		}
		// Never rewrite receipt.md after handoff: once published and notified,
		// the receipt is user-editable space. Final metrics are already
		// persisted in session.json above for API consumers and later turns.
		if interrupted {
			if parent.Err() == nil && cfgErr == nil && plugins.TaskAllowed(cfg, task) {
				if current, err := os.ReadFile(filepath.Join(task, "receipt.md")); err == nil && workspace.Status(string(current)) == "running" {
					if meta.Pending != "" {
						if err := s.start(parent, cfg, task, meta.Pending, true); err != nil {
							_ = s.fail(task, cfg, err.Error())
						}
					} else if meta.Queued {
						if err := s.start(parent, cfg, task, "", false); err != nil {
							_ = s.fail(task, cfg, err.Error())
						}
					}
				}
			}
			return
		}
		if engine != "agy" && (waitErr != nil || state.failed != "") {
			reason := state.failed
			if reason == "" {
				reason = fmt.Sprint(waitErr)
			}
			slog.Error("round failed after handoff", "task", filepath.Base(task), "engine", engine, "reason", reason)
			_ = s.fail(task, cfg, i18n.Tf(cfg.Language, "runner.fault.exit_after_handoff", reason))
		}
		return
	}
	statusChanged := workspace.Status(string(currentReceipt)) != "running"
	pluginDisabled := cfgErr == nil && !plugins.TaskAllowed(cfg, task)
	if statusChanged || pluginDisabled || cfgErr != nil {
		interrupted = true
		if statusChanged {
			if err := saveDirectDraft(task, cfg, &meta, string(currentReceipt)); err != nil {
				slog.Warn("direct draft preserved in receipt", "task", filepath.Base(task), "error", err)
			}
		}
		if pluginDisabled {
			if err := s.holdDisabledPlugin(task, cfg, string(currentReceipt), workspace.Status(string(currentReceipt))); err != nil {
				slog.Warn("plugin replies remain queued", "task", filepath.Base(task), "error", err)
			}
		}
		if cfgErr != nil {
			slog.Warn("completion deferred after configuration changed", "task", filepath.Base(task), "error", cfgErr)
		}
	}
	if interrupted {
		if _, err := os.Stat(draft); err == nil {
			_ = os.Rename(draft, filepath.Join(task, ".run", "interrupted-receipt.md"))
		}
		slog.Info("round interrupted", "task", filepath.Base(task), "engine", engine)
		if parent.Err() != nil {
			if !statusChanged {
				_ = s.setStatus(task, cfg, "needs-you", i18n.T(cfg.Language, "runner.status.service_stopped"))
			}
			return
		}
		current, _ := os.ReadFile(filepath.Join(task, "receipt.md"))
		if cfgErr == nil && !pluginDisabled && workspace.Status(string(current)) == "running" {
			if meta.Pending != "" {
				if err := s.start(parent, cfg, task, meta.Pending, true); err != nil {
					_ = s.fail(task, cfg, err.Error())
				}
			} else if meta.Queued {
				if err := s.start(parent, cfg, task, "", false); err != nil {
					_ = s.fail(task, cfg, err.Error())
				}
			}
		}
		return
	}
	if s.finishAgy(cfg, task, engine, draft, meta, state, waitErr) {
		return
	}

	if waitErr != nil || ((engine == "codex" || engine == "grok") && !state.completed) || state.failed != "" {
		if _, err := os.Stat(draft); err == nil {
			_ = os.Rename(draft, filepath.Join(task, ".run", "failed-receipt.md"))
		}
		reason := state.failed
		if reason == "" {
			if waitErr != nil {
				reason = waitErr.Error()
			} else {
				reason = "model turn ended without a completion event"
			}
		}
		if engine == "agy" {
			if block := formatLabeledBlock("agy error", reason); block != "" {
				_ = writeProgressLog(task, []string{block})
			}
		}
		slog.Error("round failed", "task", filepath.Base(task), "engine", engine, "reason", reason)
		_ = s.fail(task, cfg, reason)
		return
	}
	next, err := os.ReadFile(draft)
	if errors.Is(err, os.ErrNotExist) {
		final := state.final
		if content, err := os.ReadFile(filepath.Join(task, ".run", "last-message.md")); err == nil {
			final = string(content)
		}
		if strings.TrimSpace(final) == "" {
			_ = s.fail(task, cfg, "no receipt or final message")
			return
		}
		quoted := "> " + strings.ReplaceAll(strings.TrimSpace(final), "\n", "\n> ")
		next = []byte(workspace.Receipt("needs-you", cfg.Language, i18n.Tf(cfg.Language, "runner.receipt.agent_replied", quoted)))
	} else if err != nil {
		_ = s.fail(task, cfg, err.Error())
		return
	}
	if s.acceptReceipt(task, cfg, meta, draft, next, engine) {
		slog.Info("receipt handed back", "task", filepath.Base(task), "process_running", false)
	}
}

// acceptReceipt publishes a complete round while preserving a concurrent user reply.
func (s *Service) acceptReceipt(task string, cfg settings.Config, meta workspace.Meta, draft string, next []byte, engine string) bool {
	next = []byte(rewriteReceiptSelfLinks(string(next), task))
	status := workspace.Status(string(next))
	if !workspace.IsAcceptedReceiptStatus(status) {
		_ = s.fail(task, cfg, "invalid receipt status")
		return false
	}
	// An agent cannot submit a user reply by filling the handoff's answer slot.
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
		fm["status"] = "needs-you"
		status = "needs-you"
		body += "\n" + i18n.Tf(cfg.Language, "runner.receipt.agent_reply_withheld", workspace.FileLink(evidence)) + "\n"
	}
	now := time.Now()
	fm["updated"] = workspace.FormatTimestamp(now)
	head = workspace.Document(fm, body)
	replyHeading := "## " + i18n.T(cfg.Language, "receipt.heading.reply")
	next = []byte(strings.TrimRight(head, "\n") + "\n\n" + replyHeading + "\n")
	next = []byte(sessionReceipt(string(next), task, cfg, meta))
	meta.ReceiptEngine, meta.ReceiptModel, meta.ReceiptEffort = receiptModelFields(cfg, meta)
	receiptPath := filepath.Join(task, "receipt.md")
	accepted := false
	for attempt := 0; attempt < 4; attempt++ {
		current, err := os.ReadFile(receiptPath)
		if err != nil {
			_ = s.fail(task, cfg, err.Error())
			return false
		}
		if workspace.Status(string(current)) != "running" {
			_ = os.Rename(draft, filepath.Join(task, ".run", "interrupted-receipt.md"))
			if err := saveDirectDraft(task, cfg, &meta, string(current)); err != nil {
				slog.Warn("direct draft preserved in receipt", "task", filepath.Base(task), "error", err)
			}
			slog.Info("completion deferred after status changed", "task", filepath.Base(task), "status", workspace.Status(string(current)))
			return false
		}
		_, pending := workspace.SplitAnswer(string(current))
		pending = cleanAnswer(pending)
		candidate := next
		if pending != "" && pending != meta.LastAnswer {
			head, _ := workspace.SplitAnswer(string(next))
			candidate = []byte(strings.TrimRight(head, "\n") + "\n\n" + replyHeading + "\n" + pending + "\n")
		}
		latest, err := os.ReadFile(receiptPath)
		if err != nil {
			_ = s.fail(task, cfg, err.Error())
			return false
		}
		if !bytes.Equal(current, latest) {
			continue
		}
		if err := workspace.AtomicWrite(receiptPath, candidate, 0644); err != nil {
			_ = s.fail(task, cfg, err.Error())
			return false
		}
		next = candidate
		accepted = true
		break
	}
	if !accepted {
		_ = s.fail(task, cfg, "receipt changed while finishing; retry")
		return false
	}
	prev := filepath.Join(task, ".run", "rounds", strconv.Itoa(meta.Round)+"-receipt.md")
	_ = os.MkdirAll(filepath.Dir(prev), 0755)
	_ = workspace.AtomicWrite(prev, next, 0600)
	_ = writeChatEntry(task, "agent", string(next))
	if engine != "agy" || meta.PID == 0 {
		_ = os.Remove(draft)
	}
	meta.Updated = now.Format(time.RFC3339)
	meta.HandedBack = true
	meta.HandoffStatus = status
	meta.AgyStartRetry = nil
	_ = workspace.WriteMeta(task, meta)
	slog.Info("round accepted", "task", filepath.Base(task), "engine", engine, "status", status)
	if err := workspace.SyncViews(s.paths, cfg.ViewStyle); err != nil {
		slog.Warn("navigation sync failed", "error", err)
	}
	s.emit("receipt.published", filepath.Base(task), status, "", map[string]any{"engine": engine, "round": meta.Round, "parent": meta.Parent})
	if shouldNotifyTask(meta, status) {
		notify(cfg, s.paths.Root, filepath.Base(task), status)
	}
	return true
}
