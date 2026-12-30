package pi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
)

type Executor struct{}

func (Executor) ID() string          { return "pi" }
func (Executor) DisplayName() string { return "Pi" }
func (Executor) Detect(ctx context.Context, command string) executor.ProbeResult {
	return executor.ProbeBinary(ctx, "pi", "Pi", command)
}
func (Executor) ValidateConfig(c executor.Config) error {
	switch c.Effort {
	case "", "off", "minimal", "low", "medium", "high", "xhigh", "max":
		return nil
	}
	return fmt.Errorf("unsupported pi reasoning effort %q (allowed: off, minimal, low, medium, high, xhigh, max)", c.Effort)
}
func (e Executor) BuildCommand(ctx context.Context, c executor.Config, s executor.RunSpec) (executor.Command, error) {
	if err := ctx.Err(); err != nil {
		return executor.Command{}, err
	}
	if err := e.ValidateConfig(c); err != nil {
		return executor.Command{}, err
	}
	session := s.SessionID
	if session == "" {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return executor.Command{}, err
		}
		id[6] = (id[6] & 0x0f) | 0x40
		id[8] = (id[8] & 0x3f) | 0x80
		session = fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
	}
	args := []string{"--print", "--mode", "json", "--session-id", session, "-a", "--append-system-prompt", "Follow the contract in " + s.ContractPath}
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
		args = append(args, "--thinking", effort)
	}
	args = append(args, s.ExtraOptions...)
	args = append(args, s.Prompt)
	return executor.Command{Args: args, SessionID: session, Env: s.Env}, nil
}
func (Executor) ParseStreamLine(line []byte, state *executor.TurnState) error {
	var event map[string]json.RawMessage
	if err := json.Unmarshal(line, &event); err != nil {
		return err
	}
	kind := executor.JSONString(event["type"])
	if kind == "session" {
		state.SessionID = executor.JSONString(event["id"])
		if state.SessionID != "" {
			state.SessionConfirmed = true
		}
	}
	if kind == "agent_settled" || kind == "agent_end" {
		state.Completed = true
	}
	if kind == "tool_execution_start" {
		state.RecordWrittenPath(executor.ExtractWrittenPathFromToolCall(executor.JSONString(event["toolName"]), event["args"]))
	}
	if kind == "tool_execution_start" || kind == "message_update" {
		if state.ExecutionStartedAt == "" {
			state.ExecutionStartedAt = time.Now().Format(time.RFC3339)
			state.ExecutionStartEvent = kind
		}
	}
	if kind == "message_end" {
		var msg map[string]json.RawMessage
		_ = json.Unmarshal(event["message"], &msg)
		if len(msg["usage"]) > 0 {
			state.Usage = msg["usage"]
		}
		if executor.JSONString(msg["stopReason"]) == "error" {
			state.FailedReason = executor.JSONString(msg["errorMessage"])
		}
		if executor.JSONString(msg["role"]) == "assistant" {
			var content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(msg["content"], &content) == nil {
				texts := make([]string, 0, len(content))
				for _, part := range content {
					if part.Type == "text" {
						texts = append(texts, part.Text)
					}
				}
				state.FinalMessage = strings.Join(texts, "\n")
			}
		}
	}
	return nil
}
func (Executor) ResumeHint(command, projectDir, sessionID string) string {
	if command == "" {
		command = "pi"
	}
	return "cd " + executor.QuoteShell(projectDir) + " && " + executor.QuoteShell(command) + " --session-id " + executor.QuoteShell(sessionID)
}

func (Executor) BuildClassificationCommand(cfg executor.Config, prompt, _ string) (executor.ClassificationCommand, error) {
	args := []string{"--print"}
	if cfg.Model != "" {
		args = append(args, "--model", cfg.Model)
	}
	args = append(args, prompt)
	return executor.ClassificationCommand{
		Args: args,
	}, nil
}

var (
	_ executor.Classifier     = Executor{}
	_ executor.ProgressParser = Executor{}
)
