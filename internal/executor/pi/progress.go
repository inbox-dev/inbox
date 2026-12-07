package pi

import (
	"encoding/json"

	"github.com/inbox-dev/inbox/internal/executor"
)

func (Executor) ParseProgressLine(event map[string]json.RawMessage, turn executor.TurnState, state *executor.ProgressState) []executor.ProgressEvent {
	switch executor.JSONString(event["type"]) {
	case "tool_execution_start":
		args := state.CompactOneLine(string(event["args"]))
		if args == "null" || args == "{}" {
			args = ""
		}
		return []executor.ProgressEvent{{Entry: state.FormatToolLine(executor.JSONString(event["toolName"]), args)}}
	case "tool_execution_end":
		var isErr bool
		if json.Unmarshal(event["isError"], &isErr) == nil && isErr {
			return []executor.ProgressEvent{{Entry: state.FormatToolLine(executor.JSONString(event["toolName"])+" [error]", state.CompactOneLine(string(event["result"])))}}
		}
	case "message_update":
		var message map[string]json.RawMessage
		_ = json.Unmarshal(event["assistantMessageEvent"], &message)
		if executor.JSONString(message["type"]) == "text_end" {
			return []executor.ProgressEvent{{AssistantText: executor.JSONString(message["content"])}}
		}
	case "message_end":
		return parsePiMessageEnd(event["message"], turn, state)
	case "agent_settled", "agent_end":
		summary := "round finished · pi"
		if usage := executor.FormatLogUsage(state.LastUsage); usage != "" {
			summary += " (" + usage + ")"
		}
		return []executor.ProgressEvent{{Entry: summary}}
	}
	return nil
}

func parsePiMessageEnd(raw json.RawMessage, turn executor.TurnState, state *executor.ProgressState) []executor.ProgressEvent {
	var msg map[string]json.RawMessage
	if json.Unmarshal(raw, &msg) != nil {
		return nil
	}
	if len(msg["usage"]) > 0 {
		state.LastUsage = msg["usage"]
	}
	var out []executor.ProgressEvent
	if executor.JSONString(msg["stopReason"]) == "error" {
		out = append(out, executor.ProgressEvent{Entry: state.FormatLabeledBlock("error (pi)", executor.JSONString(msg["errorMessage"]))})
	}
	if executor.JSONString(msg["role"]) == "assistant" && turn.FinalMessage != "" {
		out = append(out, executor.ProgressEvent{AssistantText: turn.FinalMessage})
	}
	return out
}
