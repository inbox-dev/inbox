package runner

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	agyexec "github.com/inbox-dev/inbox/internal/executor/agy"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type streamStartSync struct {
	sessionConfirmed bool
	executionStarted bool
}

func formatStartupRetryReason(reason, lang string) string {
	return agyexec.FormatStartupError(reason, lang)
}

func buildStartupRetryDispatchNotice(lang string, retry *workspace.AgyStartRetry) string {
	reason := formatStartupRetryReason(retry.Reason, lang)
	return i18n.Tf(lang, "runner.status.startup_retry", retry.Attempt, len(agyStartRetryDelays), reason)
}

func buildRunningNoticeForMeta(lang string, retry *workspace.AgyStartRetry) string {
	if retry == nil {
		return i18n.T(lang, "runner.status.running")
	}
	if retry.Connected {
		return i18n.Tf(lang, "runner.status.running_after_retry", retry.Attempt)
	}
	return buildStartupRetryDispatchNotice(lang, retry)
}

func (s *Service) writeStartupRetryScheduledReceipt(task string, cfg settings.Config, meta workspace.Meta, rawReason string, delay time.Duration, attempt int) {
	reason := formatStartupRetryReason(rawReason, cfg.Language)
	delaySec := int(delay.Seconds())
	if delaySec < 1 {
		delaySec = 1
	}
	notice := i18n.Tf(cfg.Language, "runner.status.startup_retry_scheduled", reason, delaySec, attempt, len(agyStartRetryDelays))
	conclusion := renderRunningConclusion(cfg.Language, notice, meta.RoundObjective, meta.QueuedReplies)
	_ = s.writeRunningReceiptConclusion(task, cfg, meta, conclusion)
}

func currentExecutionRun(meta *workspace.Meta) *workspace.ExecutionRun {
	if n := len(meta.Runs); n > 0 && meta.Runs[n-1].RoundID == meta.RoundID {
		return &meta.Runs[n-1]
	}
	return nil
}

func applyStreamStartToMeta(meta *workspace.Meta, turn executor.TurnState, needSession, needExec bool) (bool, int) {
	changed := false
	connectedAttempt := 0
	if turn.SessionID != "" && meta.SessionID != turn.SessionID {
		meta.SessionID = turn.SessionID
		changed = true
	}
	run := currentExecutionRun(meta)
	if needSession {
		if run != nil && (!run.SessionConfirmed || (turn.SessionID != "" && run.SessionID != turn.SessionID)) {
			run.SessionConfirmed = true
			if turn.SessionID != "" {
				run.SessionID = turn.SessionID
			}
			changed = true
		}
		if meta.AgyStartRetry != nil && !meta.AgyStartRetry.Connected {
			meta.AgyStartRetry.Connected = true
			connectedAttempt = meta.AgyStartRetry.Attempt
			changed = true
		}
	}
	if needExec {
		if meta.ExecutionStartedAt == "" {
			meta.ExecutionStartedAt = turn.ExecutionStartedAt
			meta.ExecutionStartEvent = turn.ExecutionStartEvent
			if turn.SessionID != "" {
				meta.ExecutionSessionID = turn.SessionID
			}
			changed = true
		}
		if run != nil && run.ExecutionStartedAt == "" {
			run.ExecutionStartedAt = turn.ExecutionStartedAt
			run.ExecutionStartEvent = turn.ExecutionStartEvent
			run.SessionConfirmed = true
			if turn.SessionID != "" {
				run.SessionID = turn.SessionID
			}
			changed = true
		}
		if meta.AgyStartRetry != nil {
			if !meta.AgyStartRetry.Connected {
				connectedAttempt = meta.AgyStartRetry.Attempt
			}
			meta.AgyStartRetry = nil
			changed = true
		}
	}
	return changed, connectedAttempt
}

func (s *Service) syncStreamStartState(task, roundID string, startupRetry bool, cfg settings.Config, turn executor.TurnState, replaying bool, synced *streamStartSync) {
	if replaying {
		return
	}
	needSession := startupRetry && turn.SessionConfirmed && !synced.sessionConfirmed
	needExec := turn.ExecutionStartedAt != "" && !synced.executionStarted
	if !needSession && !needExec {
		return
	}
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	meta, err := workspace.ReadMeta(task)
	if err != nil || (roundID != "" && meta.RoundID != roundID) {
		if needSession {
			synced.sessionConfirmed = true
		}
		if needExec {
			synced.executionStarted = true
		}
		return
	}
	metaChanged, connectedAttempt := applyStreamStartToMeta(&meta, turn, needSession, needExec)
	if needSession {
		synced.sessionConfirmed = true
	}
	if needExec {
		synced.executionStarted = true
	}
	if metaChanged {
		if err := workspace.WriteMeta(task, meta); err != nil {
			slog.Warn("stream start metadata write failed", "task", filepath.Base(task), "error", err)
		}
	}
	if connectedAttempt > 0 {
		notice := i18n.Tf(cfg.Language, "runner.status.running_after_retry", connectedAttempt)
		conclusion := renderRunningConclusion(cfg.Language, notice, meta.RoundObjective, meta.QueuedReplies)
		if err := s.writeRunningReceiptConclusion(task, cfg, meta, conclusion); err != nil {
			slog.Warn("startup retry receipt refresh failed", "task", filepath.Base(task), "error", err)
		} else {
			slog.Info("startup retry connected", "task", filepath.Base(task), "attempt", connectedAttempt)
		}
	}
}

func shouldReplaceRunningPlaceholder(body, objective string) bool {
	if strings.TrimSpace(objective) != "" {
		return true
	}
	for _, key := range []string{
		"runner.status.running",
		"runner.status.queued",
		"runner.status.interrupting",
		"runner.status.queued_continuing",
	} {
		for _, text := range i18n.AllValues(key) {
			if strings.Contains(body, text) {
				return true
			}
		}
	}
	for _, marker := range []string{
		"启动连接", "正在重新连接", "进行中（第",
		"Startup connection blip", "Reconnecting (attempt", "Connection failed on startup", "Running (connected on retry",
	} {
		if strings.Contains(body, marker) {
			return true
		}
	}
	return false
}

func cleanBodyLeavingRunning(lang, objective string) string {
	body := "## " + i18n.T(lang, "receipt.heading.conclusion") + "\n"
	if obj := strings.TrimSpace(objective); obj != "" {
		body += "\n> " + i18n.Tf(lang, "runner.progress.objective", obj) + "\n"
	}
	return body
}

func renderNonRunningStatusReceipt(status, conclusion string, current []byte, previous, replyHeading, lang, objective string, now time.Time) string {
	source := current
	fromRunningNoPrev := false
	if workspace.Status(string(current)) == "running" {
		if old, err := os.ReadFile(previous); err == nil {
			source = old
		} else {
			fromRunningNoPrev = true
		}
	}
	head, _ := workspace.SplitAnswer(string(source))
	fields, body := workspace.ReadDocument(head)
	if fields == nil {
		fields = map[string]string{}
	}
	fields["command"], fields["status"], fields["updated"] = "", status, workspace.FormatTimestamp(now)
	if fromRunningNoPrev && shouldReplaceRunningPlaceholder(body, objective) {
		body = cleanBodyLeavingRunning(lang, objective)
	}
	if strings.TrimSpace(body) == "" {
		body = "## " + i18n.T(lang, "receipt.heading.conclusion") + "\n"
	}
	note := i18n.T(lang, "receipt.status_prefix") + conclusion
	body = upsertStatusNote(body, note)
	body = strings.TrimRight(body, "\n") + "\n\n" + replyHeading + "\n"
	return workspace.Document(fields, body)
}
