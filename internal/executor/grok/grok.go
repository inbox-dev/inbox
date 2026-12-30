package grok

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
)

type Executor struct{}

func (Executor) ID() string          { return "grok" }
func (Executor) DisplayName() string { return "Grok Build" }
func (Executor) Detect(ctx context.Context, command string) executor.ProbeResult {
	r := executor.ProbeBinary(ctx, "grok", "Grok Build", command)
	r.LoginCommand = "grok login"
	r.InstallHint = "curl -fsSL https://x.ai/cli/install.sh | bash"
	r.AuthHint = "Use grok login, grok login --device-auth remotely, or set XAI_API_KEY"
	if executor.LocalAuth("XAI_API_KEY", "GROK_HOME", ".grok") {
		r.AuthState = "likely_ready"
	} else {
		r.AuthState = "missing"
	}
	return r
}
func (Executor) ValidateConfig(executor.Config) error { return nil }
func (Executor) BuildCommand(ctx context.Context, c executor.Config, s executor.RunSpec) (executor.Command, error) {
	if err := ctx.Err(); err != nil {
		return executor.Command{}, err
	}
	id := s.SessionID
	if id == "" {
		var bytes [16]byte
		if _, err := rand.Read(bytes[:]); err != nil {
			return executor.Command{}, err
		}
		bytes[6] = (bytes[6] & 0x0f) | 0x40
		bytes[8] = (bytes[8] & 0x3f) | 0x80
		id = fmt.Sprintf("%x-%x-%x-%x-%x", bytes[:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:])
	}
	args := []string{"--no-auto-update", "-p", s.Prompt, "--output-format", "streaming-json", "--session-id", id}
	model := s.Model
	if model == "" {
		model = c.Model
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if s.Unattended {
		profile := s.SandboxMode
		if profile == "" {
			profile = "workspace"
		}
		switch profile {
		case "workspace", "devbox", "strict", "read-only":
		default:
			return executor.Command{}, fmt.Errorf("invalid grok sandbox %q", profile)
		}
		args = append(args, "--always-approve", "--sandbox", profile)
	}
	args = append(args, s.ExtraOptions...)
	return executor.Command{Args: args, SessionID: id, Env: s.Env}, nil
}
func (Executor) ParseStreamLine(line []byte, state *executor.TurnState) error {
	var event map[string]json.RawMessage
	if err := json.Unmarshal(line, &event); err != nil {
		return err
	}
	kind := executor.JSONString(event["type"])
	if kind == "" {
		kind = executor.JSONString(event["event"])
	}
	var data map[string]json.RawMessage
	_ = json.Unmarshal(event["data"], &data)
	if data == nil {
		data = event
	}
	if kind == "init" || kind == "system" {
		id := executor.JSONString(data["session_id"])
		if id == "" {
			id = executor.JSONString(event["session_id"])
		}
		if id != "" {
			state.SessionID, state.SessionConfirmed = id, true
		}
	}
	switch kind {
	case "step_start":
		if state.ExecutionStartedAt == "" {
			state.ExecutionStartedAt = time.Now().Format(time.RFC3339)
			state.ExecutionStartEvent = kind
		}
		state.ProgressLines = append(state.ProgressLines, "Step started")
	case "step_finish":
		state.ProgressLines = append(state.ProgressLines, "Step finished")
		if usage := data["usage"]; len(usage) > 0 {
			state.Usage = usage
		} else if usage := event["usage"]; len(usage) > 0 {
			state.Usage = usage
		}
		if reason := executor.JSONString(data["reason"]); reason == "stop" || reason == "end_turn" || reason == "complete" {
			state.Completed = true
		}
	case "tool_use":
		state.ProgressLines = append(state.ProgressLines, "Tool started")
		name := executor.JSONString(data["name"])
		if name == "" {
			name = executor.JSONString(data["tool"])
		}
		rawArgs := data["input"]
		if len(rawArgs) == 0 {
			rawArgs = data["arguments"]
		}
		state.RecordWrittenPath(executor.ExtractWrittenPathFromToolCall(name, rawArgs))
	case "tool_result":
		state.ProgressLines = append(state.ProgressLines, "Tool finished")
	case "text":
		message := executor.JSONString(data["text"])
		if message == "" {
			message = executor.JSONString(event["text"])
		}
		if message != "" {
			state.FinalMessage += message
		}
	case "error":
		msg := executor.EventError(event)
		if msg == "agent returned an error" && len(event["data"]) > 0 {
			msg = executor.EventError(data)
		}
		state.FailedReason = msg
	case "result", "complete", "done":
		state.Completed = true
		if text := executor.JSONString(data["text"]); text != "" {
			state.FinalMessage = text
		}
		if usage := data["usage"]; len(usage) > 0 {
			state.Usage = usage
		} else if usage := event["usage"]; len(usage) > 0 {
			state.Usage = usage
		}
	}
	return nil
}
func (Executor) ResumeHint(command, projectDir, sessionID string) string {
	if command == "" {
		command = "grok"
	}
	return "cd " + executor.QuoteShell(projectDir) + " && " + executor.QuoteShell(command) + " --session-id " + executor.QuoteShell(sessionID)
}

func (Executor) Capabilities() executor.Capabilities {
	return executor.Capabilities{
		RequireCompletionEvent:          true,
		RequireCompletedForEarlyHandoff: true,
	}
}

var (
	_ executor.CapabilitiesProvider = Executor{}
	_ executor.ProgressParser       = Executor{}
)
