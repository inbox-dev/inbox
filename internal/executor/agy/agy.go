package agy

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/i18n"
)

type Executor struct{}

func (Executor) ID() string          { return "agy" }
func (Executor) DisplayName() string { return "Antigravity" }
func (Executor) Detect(ctx context.Context, command string) executor.ProbeResult {
	r := executor.ProbeBinary(ctx, "agy", "Antigravity", command)
	r.AuthHint = "Sign in with agy or set GEMINI_API_KEY"
	if executor.LocalAuth("GEMINI_API_KEY", "AGY_HOME", ".agy") {
		r.AuthState = "likely_ready"
	} else {
		r.AuthState = "unknown"
	}
	return r
}
func (Executor) ValidateConfig(c executor.Config) error {
	switch c.Effort {
	case "", "low", "medium", "high", "xhigh", "max":
		return nil
	}
	return fmt.Errorf("unsupported agy reasoning effort %q (allowed: low, medium, high, xhigh, max)", c.Effort)
}
func (e Executor) BuildCommand(ctx context.Context, c executor.Config, s executor.RunSpec) (executor.Command, error) {
	if err := ctx.Err(); err != nil {
		return executor.Command{}, err
	}
	if err := e.ValidateConfig(c); err != nil {
		return executor.Command{}, err
	}
	args := []string{"-p", s.Prompt, "--output-format", "stream-json"}
	if s.WorkspaceRoot != "" && s.WorkspaceRoot != s.ProjectDir {
		args = append(args, "--add-dir", s.WorkspaceRoot)
	}
	model := s.Model
	if model == "" {
		model = c.Model
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	effort := s.Effort
	if effort == "" {
		effort = c.Effort
	}
	if err := e.ValidateConfig(executor.Config{Effort: effort}); err != nil {
		return executor.Command{}, err
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	if s.Unattended {
		args = append(args, "--dangerously-skip-permissions")
	}
	if s.Resume {
		args = append(args, "--conversation", s.SessionID)
	}
	args = append(args, s.ExtraOptions...)
	return executor.Command{Args: args, SessionID: s.SessionID, Env: s.Env}, nil
}
func (Executor) ParseStreamLine(line []byte, state *executor.TurnState) error {
	var event map[string]json.RawMessage
	if err := json.Unmarshal(line, &event); err != nil {
		return err
	}
	kind := executor.JSONString(event["event"])
	var info map[string]json.RawMessage
	_ = json.Unmarshal(event[kind], &info)
	if kind == "init" || kind == "result" {
		id := executor.JSONString(event["conversation_id"])
		if id == "" {
			id = executor.JSONString(info["conversation_id"])
		}
		if id != "" {
			state.SessionID = id
			if kind == "init" {
				state.SessionConfirmed = true
			}
		}
	}
	if kind == "init" {
		if cmds := parseAgyExpandedCommands(info["expanded_commands"]); len(cmds) > 0 {
			state.ExpandedCommands = cmds
		}
	}
	if kind == "step_update" {
		handleAgyStepUpdate(info, state)
	}
	if kind == "result" {
		handleAgyResult(info, state)
	}
	if kind == "init" || kind == "result" {
		state.ProgressLines = append(state.ProgressLines, i18n.T(state.Language, "executor.agy.session_update"))
	}
	return nil
}

func handleAgyStepUpdate(info map[string]json.RawMessage, state *executor.TurnState) {
	phase, step := executor.JSONString(info["state"]), executor.JSONString(info["step_type"])
	stepID := executor.JSONString(info["step_index"])
	var stepIdx int
	hasStepIdx := json.Unmarshal(info["step_index"], &stepIdx) == nil
	if hasStepIdx {
		if stepID == "" {
			stepID = strconv.Itoa(stepIdx)
		}
		if stepIdx+1 > state.Steps {
			state.Steps = stepIdx + 1
		}
	}
	if state.SessionID != "" && state.ExecutionStartedAt == "" && (phase == "ACTIVE" || phase == "DONE") && (step == "tool" || step == "agent_response") {
		state.ExecutionStartedAt = time.Now().Format(time.RFC3339)
		state.ExecutionStartEvent = "step_update"
	}
	if phase == "DONE" && len(info["usage"]) > 0 && string(info["usage"]) != "null" {
		recordAgyStepUsage(info["usage"], stepIdx, hasStepIdx, state)
	}
	if step == "tool" && (phase == "ACTIVE" || phase == "DONE") {
		recordAgyWrittenPath(info, state)
		return
	}
	if step != "agent_response" {
		return
	}
	if stepID != state.AgyResponseStep {
		state.AgyResponseStep = stepID
		state.AgyResponseBuf = ""
	}
	if delta := executor.JSONString(info["text_delta"]); delta != "" {
		state.AgyResponseBuf += delta
	}
	if phase == "DONE" {
		state.AgyTurnComplete = true
		if strings.TrimSpace(state.AgyResponseBuf) != "" {
			state.FinalMessage = state.AgyResponseBuf
		}
	}
}

func recordAgyWrittenPath(info map[string]json.RawMessage, state *executor.TurnState) {
	var tool map[string]json.RawMessage
	_ = json.Unmarshal(info["tool_info"], &tool)
	name := executor.JSONString(tool["name"])
	if name == "" {
		name = executor.JSONString(info["tool_name"])
	}
	state.RecordWrittenPath(executor.ExtractWrittenPathFromToolCall(name, tool["parameters"]))
}

func recordAgyStepUsage(rawUsage json.RawMessage, stepIdx int, hasStepIdx bool, state *executor.TurnState) {
	var u struct {
		InputTokens      int64 `json:"input_tokens"`
		OutputTokens     int64 `json:"output_tokens"`
		ThinkingTokens   int64 `json:"thinking_tokens"`
		CacheReadTokens  int64 `json:"cache_read_tokens"`
		TotalTokens      int64 `json:"total_tokens"`
		ContextWindow    int64 `json:"context_window"`
		MaxContextTokens int64 `json:"max_context_tokens"`
	}
	if json.Unmarshal(rawUsage, &u) != nil || (u.InputTokens <= 0 && u.OutputTokens <= 0 && u.CacheReadTokens <= 0 && u.TotalTokens <= 0) {
		return
	}
	if ctxTokens := u.InputTokens + u.CacheReadTokens; ctxTokens > 0 {
		state.ContextTokens = ctxTokens
	}
	if u.ContextWindow > 0 {
		state.ContextWindow = u.ContextWindow
	} else if u.MaxContextTokens > 0 {
		state.ContextWindow = u.MaxContextTokens
	}
	if hasStepIdx {
		if state.StepUsage.SeenSteps == nil {
			state.StepUsage.SeenSteps = map[int]bool{}
		}
		if state.StepUsage.SeenSteps[stepIdx] {
			return
		}
		state.StepUsage.SeenSteps[stepIdx] = true
	}
	state.StepUsage.InputTokens += u.InputTokens
	state.StepUsage.OutputTokens += u.OutputTokens
	state.StepUsage.ThinkingTokens += u.ThinkingTokens
	state.StepUsage.CacheReadTokens += u.CacheReadTokens
	if u.TotalTokens > 0 {
		state.StepUsage.TotalTokens += u.TotalTokens
	} else {
		state.StepUsage.TotalTokens += u.InputTokens + u.OutputTokens
	}
	state.StepUsage.LLMCalls++
	if raw, err := json.Marshal(map[string]any{
		"input_tokens":      state.StepUsage.InputTokens,
		"output_tokens":     state.StepUsage.OutputTokens,
		"thinking_tokens":   state.StepUsage.ThinkingTokens,
		"cache_read_tokens": state.StepUsage.CacheReadTokens,
		"total_tokens":      state.StepUsage.TotalTokens,
		"llm_calls":         state.StepUsage.LLMCalls,
	}); err == nil {
		state.Usage = raw
	}
}

func handleAgyResult(info map[string]json.RawMessage, state *executor.TurnState) {
	state.AgyRawStatus = executor.JSONString(info["status"])
	state.Completed = state.AgyRawStatus == "SUCCESS"
	// agy's result.response concatenates every agent_response emitted during the
	// round (including interim progress updates before background task wakeups),
	// whereas step_update tracks each agent_response step separately. Keep the
	// last completed step's text when observed, and fall back to result.response
	// only when no step_update response arrived.
	if strings.TrimSpace(state.FinalMessage) == "" {
		if resp := executor.JSONString(info["response"]); resp != "" {
			state.FinalMessage = resp
		}
	}
	resultUsage := info["usage"]
	if len(resultUsage) == 0 || string(resultUsage) == "null" {
		resultUsage = info["stats"]
	}
	// agy's result.usage is conversation-cumulative across all rounds, whereas
	// StepUsage aggregates only the current round's step_update events. Keep
	// per-round totals whenever step_update usage was observed, and fall back
	// to result.usage only when no step-level usage arrived.
	if len(resultUsage) > 0 && string(resultUsage) != "null" && state.StepUsage.LLMCalls == 0 {
		state.Usage = resultUsage
		if state.ContextTokens == 0 {
			var u struct {
				InputTokens     int64 `json:"input_tokens"`
				CacheReadTokens int64 `json:"cache_read_tokens"`
			}
			if json.Unmarshal(resultUsage, &u) == nil {
				if ctxTokens := u.InputTokens + u.CacheReadTokens; ctxTokens > 0 {
					state.ContextTokens = ctxTokens
				}
			}
		}
	}
	var denied []struct {
		DisplayName string `json:"display_name"`
		Action      string `json:"action"`
	}
	if json.Unmarshal(info["denied_actions"], &denied) == nil {
		for _, d := range denied {
			name := firstNonEmpty(d.DisplayName, d.Action, "?")
			state.AgyDenied = append(state.AgyDenied, name)
		}
	}
	if !state.Completed {
		state.FailedReason = firstNonEmpty(executor.JSONString(info["error"]), "agy result did not report SUCCESS")
	}
}
func (Executor) ResumeHint(command, projectDir, sessionID string) string {
	if command == "" {
		command = "agy"
	}
	return "cd " + executor.QuoteShell(projectDir) + " && " + executor.QuoteShell(command) + " --conversation " + executor.QuoteShell(sessionID)
}

var transient = regexp.MustCompile(`(?i)\bEOF\b|TLS|\b429\b|\b503\b|timeout|timed out|connection refused|connection reset|reset by peer`)

func (Executor) IsTransient(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return transient.MatchString(msg) || IsTransientStartupError(msg)
}

// UsageCommand identifies the local CLI probe that returns quota data.
func UsageCommand() []string { return []string{"usage", "--json"} }

func ParseQuota(raw []byte) (json.RawMessage, error) {
	var envelope struct {
		Status  string `json:"status"`
		Command struct {
			Name string          `json:"name"`
			Data json.RawMessage `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	if envelope.Status != "SUCCESS" || envelope.Command.Name != "usage" || !json.Valid(envelope.Command.Data) {
		return nil, fmt.Errorf("agy usage response did not contain a successful usage object")
	}
	return envelope.Command.Data, nil
}

func (Executor) Capabilities() executor.Capabilities {
	return executor.Capabilities{
		ResetSessionOnModelChange: true,
		ToleratePostHandoffError:  true,
		KeepDraftUntilExit:        true,
		HandoffQuietWindow:        5 * time.Second,
		LogFailureToProgress:      true,
		WorkspaceHooksProtocol:    true,
		AsyncQuotaProbe:           true,
		NativeSlashCommands:       true,
	}
}

func (Executor) FormatQuota(raw json.RawMessage, model, lang string) string {
	return FormatQuota(raw, model, lang)
}

func (Executor) BuildClassificationCommand(cfg executor.Config, prompt, _ string) (executor.ClassificationCommand, error) {
	effort := cfg.Effort
	if effort == "" {
		effort = "low"
	}
	args := []string{"-p", prompt, "--output-format", "json", "--mode", "plan", "--sandbox", "--effort", effort, "--print-timeout", "40s"}
	if cfg.Model != "" {
		args = append(args, "--model", cfg.Model)
	}
	return executor.ClassificationCommand{
		Args: args,
		UnwrapOutput: func(raw []byte) []byte {
			var outer struct {
				Response string `json:"response"`
			}
			if json.Unmarshal(raw, &outer) == nil && outer.Response != "" {
				return []byte(outer.Response)
			}
			return raw
		},
	}, nil
}

var (
	_ executor.RetryClassifier      = Executor{}
	_ executor.CapabilitiesProvider = Executor{}
	_ executor.QuotaFormatter       = Executor{}
	_ executor.Classifier           = Executor{}
	_ executor.ProgressParser       = Executor{}
	_ executor.Compactor            = Executor{}
	_ executor.SwarmStateReader     = Executor{}
)
