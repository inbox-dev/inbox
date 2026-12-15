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

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const classifierCallTimeout = 45 * time.Second

// shouldAutoArchiveSubtask reports whether a subtask's completed round should
// archive directly to closed for parent consumption rather than surfacing in
// human work views. Round 1 (including startup retries) auto-archives; later
// rounds only occur after an explicit follow-up reply and classify normally.
func shouldAutoArchiveSubtask(meta workspace.Meta) bool {
	return meta.IsSubtask() && meta.Round <= 1
}

// statusClassifierOverride is used by unit tests to inject deterministic status
// classification without spawning an external CLI binary.
var statusClassifierOverride func(ctx context.Context, paths workspace.Paths, cfg settings.Config, userPrompt, agentReply string) (string, error)

func (s *Service) preclassifyFinalReplyStatus(parent context.Context, cfg settings.Config, task, draft string, meta workspace.Meta, state *eventState, waitErr error, job *process, caps executor.Capabilities) string {
	s.mu.Lock()
	interrupted := job != nil && job.interrupted
	s.mu.Unlock()
	if interrupted || meta.HandedBack {
		return ""
	}
	if _, err := os.Stat(draft); err == nil {
		return ""
	}
	if waitErr != nil && !caps.ToleratePostHandoffError {
		return ""
	}
	state.mu.RLock()
	failed := state.failed
	completed := state.completed
	agyRawStatus := state.agyRawStatus
	agyTurnComplete := state.agyTurnComplete
	state.mu.RUnlock()
	staleAgyErr := caps.ToleratePostHandoffError && agyRawStatus == "ERROR" && waitErr == nil && agyTurnComplete && agyStderrTail(task) == ""
	if (failed != "" && !staleAgyErr) || (caps.RequireCompletionEvent && !completed) {
		return ""
	}
	final := readFinalReplyText(task, state)
	if final == "" {
		return ""
	}
	if shouldAutoArchiveSubtask(meta) {
		return "closed"
	}
	return resolveFinalReplyStatus(parent, s.paths, cfg, task, final)
}

func resolveFinalReplyStatus(parent context.Context, paths workspace.Paths, cfg settings.Config, task, finalText string) string {
	trimmed := strings.TrimSpace(finalText)
	if strings.EqualFold(trimmed, "QUIET") {
		return "closed"
	}
	if explicit := explicitFrontmatterStatus(trimmed); explicit != "" {
		return explicit
	}
	userPrompt := latestUserPromptForTask(task)
	status, err := classifyReceiptStatus(parent, paths, cfg, userPrompt, trimmed)
	if err != nil {
		slog.Warn("receipt status classification fallback", "task", filepath.Base(task), "error", err)
		return "needs-you"
	}
	return status
}

func explicitFrontmatterStatus(raw string) string {
	if !strings.HasPrefix(raw, "---\n") && !strings.HasPrefix(raw, "---\r\n") {
		return ""
	}
	fm, _ := workspace.ReadDocument(raw)
	status := strings.TrimSpace(fm["status"])
	if workspace.IsAcceptedReceiptStatus(status) {
		return status
	}
	return ""
}

func latestUserPromptForTask(task string) string {
	if raw, err := os.ReadFile(filepath.Join(task, "replies.md")); err == nil && strings.TrimSpace(string(raw)) != "" {
		return truncateEnds(strings.TrimSpace(string(raw)), 0, 600)
	}
	if raw, err := os.ReadFile(filepath.Join(task, "request.md")); err == nil {
		return truncateEnds(cleanRequestForPrompt(raw), 600, 0)
	}
	return ""
}

func classifyReceiptStatus(parent context.Context, paths workspace.Paths, cfg settings.Config, userPrompt, agentReply string) (string, error) {
	if statusClassifierOverride != nil {
		return statusClassifierOverride(parent, paths, cfg, userPrompt, agentReply)
	}
	engine, ok := cfg.Engines[cfg.DefaultExecutor]
	if !ok {
		return "", fmt.Errorf("default executor %q is not configured", cfg.DefaultExecutor)
	}
	command := engine.Command
	if command == "" {
		command = cfg.DefaultExecutor
	}
	binary, err := exec.LookPath(command)
	if err != nil {
		return "", fmt.Errorf("status classifier command: %w", err)
	}
	adapter, ok := executors.Get(cfg.DefaultExecutor)
	if !ok {
		return "", fmt.Errorf("status classifier executor %q is not supported", cfg.DefaultExecutor)
	}
	classifier, ok := adapter.(executor.Classifier)
	if !ok {
		return "", fmt.Errorf("status classifier executor %q is not supported", cfg.DefaultExecutor)
	}
	prompt := buildStatusClassificationPrompt(userPrompt, agentReply)
	spec, err := classifier.BuildClassificationCommand(cfg.ResolveClassifierConfig(), prompt, paths.State())
	if err != nil {
		return "", err
	}
	if spec.OutputPath != "" {
		defer func() { _ = os.Remove(spec.OutputPath) }()
	}
	ctx, cancel := context.WithTimeout(parent, classifierCallTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, spec.Args...)
	configureCommand(cmd)
	cmd.Cancel = func() error { stopCommand(cmd); return nil }
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = paths.Root
	cmd.Env = cleanInboxEnv(os.Environ())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if spec.Stdin != "" {
		cmd.Stdin = strings.NewReader(spec.Stdin)
	}
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return "", fmt.Errorf("status classification call: %w (%s)", err, truncateEnds(detail, 200, 0))
		}
		return "", fmt.Errorf("status classification call: %w", err)
	}
	if spec.OutputPath != "" {
		output, err = os.ReadFile(spec.OutputPath)
		if err != nil {
			return "", err
		}
	}
	if spec.UnwrapOutput != nil {
		output = spec.UnwrapOutput(output)
	}
	return parseStatusClassification(output)
}

func buildStatusClassificationPrompt(userPrompt, agentReply string) string {
	var b strings.Builder
	b.WriteString("Classify the Inbox task handoff status after the assistant's reply.\n")
	b.WriteString("Return ONLY a single JSON object: {\"status\":\"<value>\"}\n")
	b.WriteString("Allowed values:\n")
	b.WriteString("- \"needs-you\": assistant asks a question, proposes options requiring user choice/approval, or is blocked waiting for user input.\n")
	b.WriteString("- \"your-todo\": assistant finished its work, and a concrete manual action remains for the user (e.g. merge a PR/MR, click deploy, check an external admin UI, send an email/message, run a manual command).\n")
	b.WriteString("- \"review\": request is completely answered or completed with no decision or manual user action remaining.\n")
	b.WriteString("- \"closed\": user explicitly asked to close/archive, or reply is a silent no-op (QUIET).\n")
	if userPrompt != "" {
		b.WriteString("\nUser input:\n")
		b.WriteString(truncateEnds(userPrompt, 600, 0))
		b.WriteString("\n")
	}
	b.WriteString("\nAssistant reply:\n")
	b.WriteString(truncateEnds(agentReply, 1500, 1500))
	b.WriteString("\n")
	return b.String()
}

func parseStatusClassification(output []byte) (string, error) {
	type statusResult struct {
		Status string `json:"status"`
	}
	var lastErr error
	for i, b := range output {
		if b != '{' {
			continue
		}
		var res statusResult
		if json.NewDecoder(bytes.NewReader(output[i:])).Decode(&res) == nil {
			status := strings.ToLower(strings.TrimSpace(res.Status))
			if workspace.IsAcceptedReceiptStatus(status) {
				return status, nil
			}
			lastErr = fmt.Errorf("unsupported status %q", res.Status)
		}
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", errors.New("status classification response has no JSON object")
}

func truncateEnds(text string, headRunes, tailRunes int) string {
	r := []rune(strings.TrimSpace(text))
	if headRunes <= 0 && tailRunes > 0 {
		if len(r) <= tailRunes {
			return string(r)
		}
		return "…" + string(r[len(r)-tailRunes:])
	}
	if tailRunes <= 0 {
		if len(r) <= headRunes {
			return string(r)
		}
		return string(r[:headRunes]) + "…"
	}
	if len(r) <= headRunes+tailRunes {
		return string(r)
	}
	return string(r[:headRunes]) + "\n...\n" + string(r[len(r)-tailRunes:])
}
