package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
)

type Executor struct{}

func (Executor) ID() string          { return "codex" }
func (Executor) DisplayName() string { return "Codex" }
func (Executor) Detect(ctx context.Context, command string) executor.ProbeResult {
	r := executor.ProbeBinary(ctx, "codex", "Codex", command)
	r.LoginCommand = "codex login"
	r.AuthHint = "Sign in with codex login or set OPENAI_API_KEY"
	if executor.LocalAuth("OPENAI_API_KEY", "CODEX_HOME", ".codex") {
		r.AuthState = "likely_ready"
	} else {
		r.AuthState = "missing"
	}
	return r
}
func (Executor) ValidateConfig(c executor.Config) error {
	switch c.Effort {
	case "", "low", "medium", "high", "xhigh", "max", "ultra":
		return nil
	}
	return fmt.Errorf("unsupported codex reasoning effort %q", c.Effort)
}
func (e Executor) BuildCommand(ctx context.Context, c executor.Config, s executor.RunSpec) (executor.Command, error) {
	if err := ctx.Err(); err != nil {
		return executor.Command{}, err
	}
	if err := e.ValidateConfig(c); err != nil {
		return executor.Command{}, err
	}
	model, effort := s.Model, s.Effort
	if model == "" {
		model = c.Model
	}
	if effort == "" {
		effort = c.Effort
	}
	if err := e.ValidateConfig(executor.Config{Effort: effort}); err != nil {
		return executor.Command{}, err
	}
	sandbox := s.SandboxMode
	if sandbox == "" {
		sandbox = "workspace-write"
	}
	args := []string{"exec", "--json", "--skip-git-repo-check"}
	if s.WorkspaceRoot != "" && s.WorkspaceRoot != s.ProjectDir {
		args = append(args, "--add-dir", s.WorkspaceRoot)
	}
	args = append(args, "-o", filepath.Join(s.RunDir, "last-message.md"), "-c", `sandbox_mode="`+sandbox+`"`, "-c", fmt.Sprintf("features.computer_use=%t", s.ComputerUse), "-c", fmt.Sprintf("features.browser_use=%t", s.ComputerUse), "-c", fmt.Sprintf("mcp_servers.computer-use.enabled=%t", s.ComputerUse))
	if model != "" {
		args = append(args, "-m", model)
	}
	if effort != "" {
		args = append(args, "-c", `model_reasoning_effort="`+effort+`"`)
	}
	if s.Unattended {
		args = append(args, "-c", `approval_policy="never"`)
	}
	if !s.Resume && s.DeveloperInstructions != "" {
		if encoded, err := json.Marshal(s.DeveloperInstructions); err == nil {
			args = append(args, "-c", "developer_instructions="+string(encoded))
		}
	}
	args = append(args, s.ExtraOptions...)
	if s.Resume {
		args = append(args, "resume", s.SessionID, "-")
	} else {
		args = append(args, "-")
	}
	return executor.Command{Args: args, Stdin: s.Prompt, SessionID: s.SessionID, Env: s.Env}, nil
}
func (Executor) ParseStreamLine(line []byte, state *executor.TurnState) error {
	var event map[string]json.RawMessage
	if err := json.Unmarshal(line, &event); err != nil {
		return err
	}
	kind := executor.JSONString(event["type"])
	switch kind {
	case "thread.started":
		state.SessionID = executor.JSONString(event["thread_id"])
		if state.SessionID != "" {
			state.SessionConfirmed = true
		}
	case "turn.started":
		if state.SessionID != "" {
			state.ExecutionStartedAt = time.Now().Format(time.RFC3339)
			state.ExecutionStartEvent = kind
		}
	case "turn.completed":
		state.Completed = true
		state.Usage = event["usage"]
		var u struct {
			InputTokens       int64 `json:"input_tokens"`
			CachedInputTokens int64 `json:"cached_input_tokens"`
		}
		if json.Unmarshal(event["usage"], &u) == nil {
			ctxTokens := u.InputTokens
			if u.CachedInputTokens > ctxTokens {
				ctxTokens = u.CachedInputTokens
			}
			if ctxTokens > 0 {
				state.ContextTokens = ctxTokens
			}
		}
	case "turn.failed", "error":
		if state.FailedReason == "" {
			state.FailedReason = executor.EventError(event)
		}
	case "item.completed":
		var item map[string]json.RawMessage
		_ = json.Unmarshal(event["item"], &item)
		switch executor.JSONString(item["type"]) {
		case "agent_message":
			state.FinalMessage = executor.JSONString(item["text"])
		case "file_change":
			recordCodexFileChanges(item["changes"], state)
		}
	}
	if kind == "item.started" || kind == "item.completed" {
		var item map[string]json.RawMessage
		_ = json.Unmarshal(event["item"], &item)
		itemType := executor.JSONString(item["type"])
		if itemType == "command_execution" || itemType == "mcp_tool_call" || itemType == "file_change" {
			state.ProgressLines = append(state.ProgressLines, itemType+" "+strings.TrimPrefix(kind, "item."))
		}
	}
	return nil
}
func recordCodexFileChanges(raw json.RawMessage, state *executor.TurnState) {
	var changes []struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
	}
	if json.Unmarshal(raw, &changes) != nil {
		return
	}
	for _, c := range changes {
		if !strings.EqualFold(strings.TrimSpace(c.Kind), "delete") {
			state.RecordWrittenPath(c.Path)
		}
	}
}

func (Executor) ResumeHint(command, projectDir, sessionID string) string {
	if command == "" {
		command = "codex"
	}
	return "cd " + executor.QuoteShell(projectDir) + " && " + executor.QuoteShell(command) + " resume " + executor.QuoteShell(sessionID)
}

func (Executor) Capabilities() executor.Capabilities {
	return executor.Capabilities{
		RequireCompletionEvent:      true,
		InlineDeveloperInstructions: true,
		NativeSandboxConfig:         true,
		ExternalSessionMetrics:      true,
	}
}

func (Executor) BuildClassificationCommand(cfg executor.Config, prompt, tempDir string) (executor.ClassificationCommand, error) {
	file, err := os.CreateTemp(tempDir, "classify-*.json")
	if err != nil {
		return executor.ClassificationCommand{}, err
	}
	outputPath := file.Name()
	_ = file.Close()
	args := []string{
		"exec", "--ephemeral", "--skip-git-repo-check", "--sandbox", "read-only",
		"-o", outputPath,
		"-c", `approval_policy="never"`, "-c", "features.computer_use=false", "-c", "features.browser_use=false",
	}
	if cfg.Model != "" {
		args = append(args, "-m", cfg.Model)
	}
	if cfg.Effort != "" {
		args = append(args, "-c", `model_reasoning_effort="`+cfg.Effort+`"`)
	}
	args = append(args, "-")
	return executor.ClassificationCommand{
		Args:       args,
		Stdin:      prompt,
		OutputPath: outputPath,
	}, nil
}

var (
	_ executor.CapabilitiesProvider = Executor{}
	_ executor.Classifier           = Executor{}
	_ executor.ProgressParser       = Executor{}
)
