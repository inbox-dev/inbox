package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	agyexec "github.com/inbox-dev/inbox/internal/executor/agy"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var agyStartRetryDelays = []time.Duration{2 * time.Second, 4 * time.Second, 6 * time.Second}

const (
	agyQuotaMaxAttempts = 3
	agyQuotaRetryDelay  = time.Second
)

func isAgyTransientStartupError(errText string) bool {
	return agyexec.IsTransientStartupError(errText)
}

func shortenAgyError(msg string) string {
	return agyexec.ShortenError(msg)
}

func agyUsageTotalTokens(raw json.RawMessage) int {
	return agyexec.UsageTotalTokens(raw)
}

func agyQuotaLeft(raw json.RawMessage, model string) map[string]int {
	return agyexec.QuotaLeft(raw, model)
}

func agyQuotaText(raw json.RawMessage, model, lang string) string {
	return agyexec.FormatQuota(raw, model, lang)
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func agyStderrTail(task string) string {
	raw, err := os.ReadFile(filepath.Join(task, ".run", "stderr.log"))
	if err != nil {
		return ""
	}
	lines := strings.Split(string(raw), "\n")
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(line, "root agent idle; waiting up to ") {
			continue
		}
		if strings.TrimSpace(line) != "" {
			filtered = append(filtered, line)
		}
	}
	joined := strings.TrimSpace(strings.Join(filtered, "\n"))
	if len(joined) > 400 {
		joined = joined[len(joined)-400:]
	}
	return strings.TrimSpace(joined)
}

// finishAgy handles agy-specific completion resilience:
// 1. Accept a complete handoff file even if agy exits with a post-handoff error.
// 2. Recover stale conversation-level ERROR statuses on an otherwise clean turn.
// 3. Auto-retry zero-step transient network startup errors with bounded backoff.
func (s *Service) finishAgy(cfg settings.Config, task, engine, draft string, meta workspace.Meta, state *eventState, waitErr error) bool {
	if engine != "agy" {
		return false
	}
	if next, err := os.ReadFile(draft); err == nil && completeHandoff(string(next)) {
		if s.acceptReceipt(task, cfg, meta, draft, next, engine) {
			slog.Info("agy receipt handed back at exit", "task", filepath.Base(task), "exit_error", waitErr != nil, "failed_event", state.failed != "")
			return true
		}
	}
	stderrTail := agyStderrTail(task)
	if state.agyRawStatus == "ERROR" && waitErr == nil && stderrTail == "" && state.agyTurnComplete && strings.TrimSpace(state.final) != "" {
		slog.Info("agy stale conversation error recovered", "task", filepath.Base(task))
		state.failed = ""
		state.completed = true
	}
	if waitErr != nil || state.failed != "" {
		attempt := 0
		if meta.AgyStartRetry != nil {
			attempt = meta.AgyStartRetry.Attempt
		}
		_, draftErr := os.Stat(draft)
		zeroStep := !state.agyTurnComplete && meta.ExecutionStartedAt == "" &&
			strings.TrimSpace(state.final) == "" && agyUsageTotalTokens(state.usage) == 0 &&
			len(state.agyDenied) == 0 && errors.Is(draftErr, os.ErrNotExist)
		errSummary := stderrTail
		if errSummary == "" {
			errSummary = state.failed
		}
		if errSummary == "" && waitErr != nil {
			errSummary = waitErr.Error()
		}
		combinedErr := strings.TrimSpace(stderrTail + "\n" + state.failed + "\n" + fmt.Sprint(waitErr))
		if zeroStep && attempt < len(agyStartRetryDelays) && isAgyTransientStartupError(combinedErr) {
			delay := agyStartRetryDelays[attempt]
			short := truncateRunes(shortenAgyError(errSummary), 120)
			meta.AgyStartRetry = &workspace.AgyStartRetry{
				Attempt: attempt + 1,
				RetryAt: time.Now().Add(delay),
				Reason:  short,
				Answer:  state.answer,
				Resume:  state.resume,
			}
			_ = workspace.WriteMeta(task, meta)
			slog.Warn("agy startup retry scheduled", "task", filepath.Base(task), "attempt", attempt+1, "delay", delay, "error", truncateRunes(errSummary, 200))
			_ = writeProgressLog(task, []string{fmt.Sprintf("agy startup retry scheduled (%s), retry in %ds (%d/%d)", compactOneLine(shortenAgyError(errSummary)), int(delay.Seconds()), attempt+1, len(agyStartRetryDelays))})
			return true
		}
	}
	return false
}

type agyQuotaResult struct {
	Quota json.RawMessage
	At    string
	Left  map[string]int
	Err   error
}

// startAgyQuotaProbe never waits for /usage on the receipt handoff path. The
// caller owns the returned channel and ties parent to the current round.
func startAgyQuotaProbe(parent context.Context, cfg settings.Config, model string) <-chan agyQuotaResult {
	result := make(chan agyQuotaResult, 1)
	go func() {
		defer close(result)
		command := cfg.Engines["agy"].Command
		if command == "" {
			result <- agyQuotaResult{Err: errors.New("agy command is not configured")}
			return
		}
		env := make([]string, 0, len(os.Environ()))
		for _, item := range os.Environ() {
			key, _, _ := strings.Cut(item, "=")
			if key != "GOOGLE_API_KEY" && key != "GEMINI_API_KEY" {
				env = append(env, item)
			}
		}
		var lastErr error
		for attempt := 1; attempt <= agyQuotaMaxAttempts; attempt++ {
			ctx, cancel := context.WithTimeout(parent, 15*time.Second)
			cmd := exec.CommandContext(ctx, command, agyexec.UsageCommand()...)
			configureCommand(cmd)
			cmd.Cancel = func() error { stopCommand(cmd); return nil }
			cmd.Env = env
			cmd.WaitDelay = 2 * time.Second
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			output, err := cmd.Output()
			ctxErr := ctx.Err()
			cancel()
			if err != nil {
				if ctxErr != nil {
					err = ctxErr
				}
				errText := strings.TrimSpace(stderr.String())
				lastErr = fmt.Errorf("agy usage probe: %w", err)
				if attempt < agyQuotaMaxAttempts && parent.Err() == nil && isAgyTransientStartupError(errText+" "+err.Error()) {
					select {
					case <-parent.Done():
						result <- agyQuotaResult{Err: parent.Err()}
						return
					case <-time.After(agyQuotaRetryDelay):
						continue
					}
				}
				result <- agyQuotaResult{Err: lastErr}
				return
			}
			quota, parseErr := agyexec.ParseQuota(output)
			if parseErr != nil {
				lastErr = parseErr
				if attempt < agyQuotaMaxAttempts && parent.Err() == nil && isAgyTransientStartupError(stderr.String()) {
					select {
					case <-parent.Done():
						result <- agyQuotaResult{Err: parent.Err()}
						return
					case <-time.After(agyQuotaRetryDelay):
						continue
					}
				}
				result <- agyQuotaResult{Err: lastErr}
				return
			}
			result <- agyQuotaResult{Quota: quota, At: time.Now().Format(time.RFC3339), Left: agyQuotaLeft(quota, model)}
			return
		}
		result <- agyQuotaResult{Err: lastErr}
	}()
	return result
}

func (s *Service) collectAgyQuota(task, roundID string, cfg settings.Config, result <-chan agyQuotaResult) {
	value, ok := <-result
	if !ok {
		return
	}
	if value.Err != nil {
		slog.Warn("agy quota probe failed", "task", filepath.Base(task), "round", roundID, "error", value.Err)
		return
	}
	s.ioMu.Lock()
	defer s.ioMu.Unlock()
	meta, err := workspace.ReadMeta(task)
	if err != nil || meta.RoundID != roundID || meta.Engine != "agy" {
		return
	}
	meta.Quota, meta.QuotaAt = value.Quota, value.At
	if n := len(meta.Runs); n > 0 && meta.Runs[n-1].RoundID == roundID {
		meta.Runs[n-1].AgyQuota = value.Quota
		meta.Runs[n-1].QuotaAt = value.At
	}
	if err := workspace.WriteMeta(task, meta); err != nil {
		slog.Warn("agy quota save failed", "task", filepath.Base(task), "round", roundID, "error", err)
		return
	}
	slog.Info("agy quota snapshot", "task", filepath.Base(task), "round", roundID, "available", len(value.Left) > 0)
	if meta.HandedBack {
		return
	}
	current, err := os.ReadFile(filepath.Join(task, "receipt.md"))
	if err == nil && workspace.Status(string(current)) == "running" {
		if err := refreshSessionReceipt(task, cfg, meta); err != nil {
			slog.Warn("agy quota running receipt refresh failed", "task", filepath.Base(task), "error", err)
		}
	}
}
