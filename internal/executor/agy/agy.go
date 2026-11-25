package agy

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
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
	args := []string{"-p", s.Prompt, "--output-format", "stream-json", "--add-dir", s.WorkspaceRoot}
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
		}
	}
	if kind == "step_update" {
		phase, step := executor.JSONString(info["state"]), executor.JSONString(info["step_type"])
		if state.SessionID != "" && state.ExecutionStartedAt == "" && (phase == "ACTIVE" || phase == "DONE") && (step == "tool" || step == "agent_response") {
			state.ExecutionStartedAt = time.Now().Format(time.RFC3339)
			state.ExecutionStartEvent = kind
		}
		if step == "agent_response" && phase == "DONE" {
			state.AgyTurnComplete = true
		}
	}
	if kind == "result" {
		state.AgyRawStatus = executor.JSONString(info["status"])
		state.Completed = state.AgyRawStatus == "SUCCESS"
		state.FinalMessage = executor.JSONString(info["response"])
		state.Usage = info["usage"]
		if len(state.Usage) == 0 {
			state.Usage = info["stats"]
		}
		var denied []struct {
			DisplayName string `json:"display_name"`
			Action      string `json:"action"`
		}
		if json.Unmarshal(info["denied_actions"], &denied) == nil {
			for _, d := range denied {
				name := d.DisplayName
				if name == "" {
					name = d.Action
				}
				if name == "" {
					name = "?"
				}
				state.AgyDenied = append(state.AgyDenied, name)
			}
		}
		if !state.Completed {
			state.FailedReason = executor.JSONString(info["error"])
			if state.FailedReason == "" {
				state.FailedReason = "agy result did not report SUCCESS"
			}
		}
	}
	if kind == "init" || kind == "result" {
		state.ProgressLines = append(state.ProgressLines, localized(state.Language, "Session update", "会话状态更新"))
	}
	return nil
}
func localized(lang, en, zh string) string {
	if lang == "zh" {
		return zh
	}
	return en
}
func (Executor) ResumeHint(command, projectDir, sessionID string) string {
	if command == "" {
		command = "agy"
	}
	return "cd " + executor.QuoteShell(projectDir) + " && " + executor.QuoteShell(command) + " --conversation " + executor.QuoteShell(sessionID)
}

var transient = regexp.MustCompile(`(?i)\bEOF\b|TLS|\b429\b|\b503\b|timeout|timed out|connection refused|connection reset|reset by peer`)

func (Executor) IsTransient(err error) bool { return err != nil && transient.MatchString(err.Error()) }

// UsageCommand identifies the local CLI probe that returns quota data.
func UsageCommand() []string { return []string{"-p", "/usage", "--output-format", "json"} }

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

var _ executor.RetryClassifier = Executor{}
