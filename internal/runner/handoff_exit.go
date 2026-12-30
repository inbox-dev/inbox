package runner

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/plugins"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func (s *Service) prepareFinishOutsideLock(parent context.Context, cfg settings.Config, task, draft string, state *eventState, waitErr error, job *process, caps executor.Capabilities) (workspace.Meta, codexRoundMetrics, string) {
	quotaMeta, _ := workspace.ReadMeta(task)
	if state.session != "" {
		quotaMeta.SessionID = state.session
	}
	var codexMetrics codexRoundMetrics
	if caps.ExternalSessionMetrics {
		metrics, err := readRoundCodexMetrics(codexHomeDir(), quotaMeta)
		if err != nil {
			slog.Warn("quota snapshot failed", "task", filepath.Base(task), "error", err)
		}
		codexMetrics = metrics
		slog.Info("quota snapshot", "task", filepath.Base(task), "available", len(metrics.Quota) > 0, "context_window", metrics.ContextWindow)
	}
	if loadedCfg, err := settings.Load(s.paths); err == nil {
		cfg = loadedCfg
	}
	classifiedStatus := s.preclassifyFinalReplyStatus(parent, cfg, task, draft, quotaMeta, state, waitErr, job, caps)
	return quotaMeta, codexMetrics, classifiedStatus
}

func (s *Service) formatAcceptedReceipt(task string, cfg settings.Config, meta workspace.Meta, raw []byte, now time.Time) ([]byte, string, bool) {
	status := workspace.Status(string(raw))
	head, agentAnswer := workspace.SplitAnswer(string(raw))
	fm, body := workspace.ReadDocument(head)
	if fm == nil {
		fm = map[string]string{}
	}
	if agentAnswer != "" {
		evidence := filepath.Join(task, ".run", "agent-filled-reply.md")
		if err := workspace.AtomicWrite(evidence, raw, 0600); err != nil {
			_ = s.fail(task, cfg, err.Error())
			return nil, "", false
		}
		fm["status"] = "needs-you"
		status = "needs-you"
		body += "\n" + i18n.Tf(cfg.Language, "runner.receipt.agent_reply_withheld", workspace.FileLink(evidence)) + "\n"
	} else if shouldAutoArchiveSubtask(meta) && status != "closed" {
		fm["status"] = "closed"
		status = "closed"
	}
	fm["command"] = ""
	fm["updated"] = workspace.FormatTimestamp(now)
	projectDir := resolveProjectDisplayDir(s.paths.Root, cfg, meta.Project)
	body = normalizeReceiptLinks(body, task, s.paths.Root, projectDir, cfg.ExternalLinkPrefix)
	head = workspace.Document(fm, mergePreviousReceiptArtifacts(body, task, s.paths.Root, cfg.Language))
	replyHeading := "## " + i18n.T(cfg.Language, "receipt.heading.reply")
	formatted := strings.TrimRight(head, "\n") + "\n\n" + replyHeading + "\n"
	return []byte(sessionReceipt(formatted, task, cfg, meta)), status, true
}

func applyExitStateToMeta(meta *workspace.Meta, task, engine string, state *eventState, quotaMeta workspace.Meta, codexMetrics codexRoundMetrics, caps executor.Capabilities, wsRoot string) {
	meta.PID = 0
	meta.ProcessIdentity = ""
	resetTailState(task)
	_ = os.Remove(filepath.Join(task, ".run", "stdin.txt"))
	if state.session != "" && meta.Engine == engine {
		meta.SessionID = state.session
	}
	if state.executionStartedAt != "" && meta.ExecutionStartedAt == "" {
		meta.ExecutionStartedAt, meta.ExecutionStartEvent, meta.ExecutionSessionID = state.executionStartedAt, state.executionStartEvent, state.executionSession
		if run := currentExecutionRun(meta); run != nil && run.ExecutionStartedAt == "" {
			run.ExecutionStartedAt, run.ExecutionStartEvent, run.SessionConfirmed = state.executionStartedAt, state.executionStartEvent, true
			if state.executionSession != "" {
				run.SessionID = state.executionSession
			}
		}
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
	if len(state.expandedCommands) > 0 {
		meta.ExpandedCommands = append([]string(nil), state.expandedCommands...)
	}
	meta.Artifacts = mergeSessionArtifacts(meta.Artifacts, state.writtenPaths, wsRoot)
	if caps.ExternalSessionMetrics && quotaMeta.Started == meta.Started && quotaMeta.SessionID == meta.SessionID {
		applyCodexRoundMetrics(meta, codexMetrics)
	}
}

func (s *Service) handlePostHandoffExit(parent context.Context, cfg settings.Config, cfgErr error, task, engine, draft string, meta workspace.Meta, state *eventState, waitErr error, interrupted bool, caps executor.Capabilities) {
	if caps.KeepDraftUntilExit {
		_ = os.Remove(draft)
		slog.Info("engine exited after receipt", "task", filepath.Base(task), "engine", engine, "failed_event", state.failed != "", "exit_error", waitErr != nil)
	}
	// Never rewrite receipt.md after handoff: once published and notified,
	// the receipt is user-editable space. Final metrics are already
	// persisted in session.json above for API consumers and later turns.
	if interrupted {
		if parent.Err() == nil && cfgErr == nil && plugins.TaskAllowed(cfg, task) {
			s.resumePendingIfRunning(parent, cfg, task, meta)
		}
		return
	}
	if !caps.ToleratePostHandoffError && (waitErr != nil || state.failed != "") {
		reason := state.failed
		if reason == "" {
			reason = fmt.Sprint(waitErr)
		}
		slog.Error("round failed after handoff", "task", filepath.Base(task), "engine", engine, "reason", reason)
		_ = s.fail(task, cfg, i18n.Tf(cfg.Language, "runner.fault.exit_after_handoff", reason))
		return
	}
	if len(meta.QueuedReplies) > 0 && cfgErr == nil {
		s.dispatchQueuedContinuation(parent, cfg, task, meta)
	}
}

func (s *Service) preserveInterruptedState(task string, cfg settings.Config, meta *workspace.Meta, currentReceipt string, statusChanged, pluginDisabled bool, cfgErr error) {
	if statusChanged {
		if err := saveDirectDraft(task, cfg, meta, currentReceipt); err != nil {
			slog.Warn("direct draft preserved in receipt", "task", filepath.Base(task), "error", err)
		}
	}
	if pluginDisabled {
		if err := s.holdDisabledPlugin(task, cfg, currentReceipt, workspace.Status(currentReceipt)); err != nil {
			slog.Warn("plugin replies remain queued", "task", filepath.Base(task), "error", err)
		}
	}
	if cfgErr != nil {
		slog.Warn("completion deferred after configuration changed", "task", filepath.Base(task), "error", cfgErr)
	}
}

func (s *Service) handleInterruptedExit(parent context.Context, cfg settings.Config, cfgErr error, task, engine, draft string, meta workspace.Meta, statusChanged, pluginDisabled bool) {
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
	if cfgErr == nil && !pluginDisabled {
		s.resumePendingIfRunning(parent, cfg, task, meta)
	}
}

func (s *Service) resumePendingIfRunning(parent context.Context, cfg settings.Config, task string, meta workspace.Meta) {
	current, err := os.ReadFile(filepath.Join(task, "receipt.md"))
	if err != nil || workspace.Status(string(current)) != "running" {
		return
	}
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

func (s *Service) handleFailedExit(cfg settings.Config, task, engine, draft string, state *eventState, waitErr error, caps executor.Capabilities) {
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
	if caps.LogFailureToProgress {
		if block := formatLabeledBlock(engine+" error", reason); block != "" {
			_ = writeProgressLog(task, []string{block})
		}
	}
	slog.Error("round failed", "task", filepath.Base(task), "engine", engine, "reason", reason)
	_ = s.fail(task, cfg, reason)
}
