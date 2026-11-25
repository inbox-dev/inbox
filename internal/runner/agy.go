package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var agyStartRetryDelays = []time.Duration{2 * time.Second, 4 * time.Second, 6 * time.Second}

const (
	agyQuotaMaxAttempts = 3
	agyQuotaRetryDelay  = time.Second
)

var (
	agyAuthErrRE         = regexp.MustCompile(`(?i)\b(?:401|403|UNAUTHENTICATED|PERMISSION_DENIED|FAILED_PRECONDITION)\b|sign in`)
	agyTransientNetErrRE = regexp.MustCompile(`(?i)\b(?:EOF|TLS handshake timeout|context deadline exceeded)\b|connection refused|reset by peer|i/o timeout`)
)

func isAgyTransientStartupError(errText string) bool {
	if strings.TrimSpace(errText) == "" || agyAuthErrRE.MatchString(errText) {
		return false
	}
	return agyTransientNetErrRE.MatchString(errText)
}

func shortenAgyError(msg string) string {
	msg = strings.ReplaceAll(msg, "request failed: Post ", "")
	msg = strings.ReplaceAll(msg, "Post ", "")
	msg = strings.ReplaceAll(msg, "Get ", "")
	msg = strings.ReplaceAll(msg, `"`, "")
	msg = strings.ReplaceAll(msg, "failed to send message: send failed; already reported to the user: ", "")
	return strings.TrimSpace(strings.Join(strings.Fields(msg), " "))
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

func agyUsageTotalTokens(raw json.RawMessage) int {
	if len(raw) == 0 {
		return 0
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return 0
	}
	if v, ok := m["total_tokens"].(float64); ok && v > 0 {
		return int(v)
	}
	total := 0
	for _, key := range []string{"input_tokens", "output_tokens", "prompt_tokens", "completion_tokens"} {
		if v, ok := m[key].(float64); ok && v > 0 {
			total += int(v)
		}
	}
	return total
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
			cmd := exec.CommandContext(ctx, command, "-p", "/usage", "--output-format", "json")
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
			var envelope struct {
				Status  string `json:"status"`
				Error   string `json:"error"`
				Command struct {
					Name string          `json:"name"`
					Data json.RawMessage `json:"data"`
				} `json:"command"`
			}
			if err := json.Unmarshal(output, &envelope); err != nil {
				result <- agyQuotaResult{Err: fmt.Errorf("agy usage response: %w", err)}
				return
			}
			var data map[string]json.RawMessage
			if envelope.Status != "SUCCESS" || envelope.Command.Name != "usage" || json.Unmarshal(envelope.Command.Data, &data) != nil || data == nil {
				detail := strings.TrimSpace(stderr.String() + " " + envelope.Error)
				lastErr = errors.New("agy usage response did not contain a successful usage object")
				if attempt < agyQuotaMaxAttempts && parent.Err() == nil && isAgyTransientStartupError(detail) {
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
			result <- agyQuotaResult{Quota: envelope.Command.Data, At: time.Now().Format(time.RFC3339), Left: agyQuotaLeft(envelope.Command.Data, model)}
			return
		}
		result <- agyQuotaResult{Err: lastErr}
	}()
	return result
}

// agyQuotaLeft selects the model's quota group and reports remaining percent.
func agyQuotaLeft(raw json.RawMessage, model string) map[string]int {
	var data struct {
		Groups []struct {
			Name    string `json:"name"`
			Buckets []struct {
				Window            string   `json:"window"`
				RemainingFraction *float64 `json:"remaining_fraction"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	if json.Unmarshal(raw, &data) != nil || len(data.Groups) == 0 {
		return nil
	}
	model = strings.ToLower(model)
	wantThirdParty := strings.Contains(model, "claude") || strings.Contains(model, "sonnet") || strings.Contains(model, "opus") || strings.Contains(model, "gpt")
	wantGemini := !wantThirdParty && strings.Contains(model, "gemini")
	if !wantThirdParty && !wantGemini {
		return nil
	}
	selected := -1
	for i := range data.Groups {
		name := strings.ToLower(data.Groups[i].Name)
		if wantThirdParty && (strings.Contains(name, "claude") || strings.Contains(name, "gpt")) || wantGemini && strings.Contains(name, "gemini") {
			selected = i
			break
		}
	}
	if selected < 0 {
		return nil
	}
	left := map[string]int{}
	for _, bucket := range data.Groups[selected].Buckets {
		if bucket.Window == "" || bucket.RemainingFraction == nil || math.IsNaN(*bucket.RemainingFraction) || math.IsInf(*bucket.RemainingFraction, 0) {
			continue
		}
		label := bucket.Window
		if label == "weekly" {
			label = "7d"
		}
		left[label] = int(math.Round(math.Max(0, math.Min(100, *bucket.RemainingFraction*100))))
	}
	if len(left) == 0 {
		return nil
	}
	return left
}

func agyQuotaText(raw json.RawMessage, model, lang string) string {
	left := agyQuotaLeft(raw, model)
	if len(left) == 0 {
		return ""
	}
	var data struct {
		Groups []struct {
			Name    string `json:"name"`
			Buckets []struct {
				Window    string `json:"window"`
				ResetTime string `json:"reset_time"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	_ = json.Unmarshal(raw, &data)
	wantThirdParty := strings.Contains(strings.ToLower(model), "claude") || strings.Contains(strings.ToLower(model), "sonnet") || strings.Contains(strings.ToLower(model), "opus") || strings.Contains(strings.ToLower(model), "gpt")
	reset := map[string]string{}
	for _, group := range data.Groups {
		name := strings.ToLower(group.Name)
		if wantThirdParty && !(strings.Contains(name, "claude") || strings.Contains(name, "gpt")) || !wantThirdParty && !strings.Contains(name, "gemini") {
			continue
		}
		for _, bucket := range group.Buckets {
			label := bucket.Window
			if label == "weekly" {
				label = "7d"
			}
			reset[label] = bucket.ResetTime
		}
		break
	}
	order := []string{"5h", "7d"}
	for label := range left {
		if label != "5h" && label != "7d" {
			order = append(order, label)
		}
	}
	if len(order) > 2 {
		sort.Strings(order[2:])
	}
	var parts []string
	for _, label := range order {
		percent, ok := left[label]
		if !ok {
			continue
		}
		part := fmt.Sprintf("%s %s %d%%", label, local(lang, "remaining", "剩"), percent)
		if at, err := time.Parse(time.RFC3339, reset[label]); err == nil {
			at = at.Local()
			format := "01-02 15:04"
			if at.Format("2006-01-02") == time.Now().Format("2006-01-02") {
				format = "15:04"
			}
			part += " (" + at.Format(format) + local(lang, " reset)", " 重置)")
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " · ")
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
