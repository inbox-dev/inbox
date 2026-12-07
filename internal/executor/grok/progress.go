package grok

import (
	"encoding/json"

	"github.com/inbox-dev/inbox/internal/executor"
)

func (Executor) ParseProgressLine(event map[string]json.RawMessage, _ executor.TurnState, state *executor.ProgressState) []executor.ProgressEvent {
	kind := executor.JSONString(event["type"])
	if kind == "" {
		kind = executor.JSONString(event["event"])
	}
	var data map[string]json.RawMessage
	_ = json.Unmarshal(event["data"], &data)
	if data == nil {
		data = event
	}
	switch kind {
	case "tool_use":
		return parseGrokToolUse(data, state)
	case "tool_result":
		if errMsg := state.CompactOneLine(executor.JSONString(data["error"])); errMsg != "" {
			return []executor.ProgressEvent{{Entry: state.FormatToolLine(executor.JSONString(data["name"])+" [error]", errMsg)}}
		}
	case "text":
		txt := executor.JSONString(data["text"])
		if txt == "" {
			txt = executor.JSONString(event["text"])
		}
		state.GrokText.WriteString(txt)
	case "step_finish":
		return parseGrokStepFinish(event, data, state)
	case "error":
		msg := executor.EventError(event)
		if msg == "agent returned an error" && len(event["data"]) > 0 {
			msg = executor.EventError(data)
		}
		return []executor.ProgressEvent{{Entry: state.FormatLabeledBlock("error (grok)", msg)}}
	case "result", "complete", "done":
		return parseGrokResult(event, data, state)
	}
	return nil
}

func parseGrokToolUse(data map[string]json.RawMessage, state *executor.ProgressState) []executor.ProgressEvent {
	name := executor.JSONString(data["name"])
	if name == "" {
		name = executor.JSONString(data["tool"])
	}
	rawArgs := data["input"]
	if len(rawArgs) == 0 {
		rawArgs = data["arguments"]
	}
	args := state.CompactOneLine(string(rawArgs))
	if args == "null" || args == "{}" {
		args = ""
	}
	return []executor.ProgressEvent{{Entry: state.FormatToolLine(name, args)}}
}

func parseGrokStepFinish(event, data map[string]json.RawMessage, state *executor.ProgressState) []executor.ProgressEvent {
	var out []executor.ProgressEvent
	if state.GrokText.Len() > 0 {
		out = append(out, executor.ProgressEvent{AssistantText: state.GrokText.String()})
		state.GrokText.Reset()
	}
	if len(data["usage"]) > 0 {
		state.LastUsage = data["usage"]
	} else if len(event["usage"]) > 0 {
		state.LastUsage = event["usage"]
	}
	return out
}

func parseGrokResult(event, data map[string]json.RawMessage, state *executor.ProgressState) []executor.ProgressEvent {
	var out []executor.ProgressEvent
	if state.GrokText.Len() > 0 {
		out = append(out, executor.ProgressEvent{AssistantText: state.GrokText.String()})
		state.GrokText.Reset()
	} else if txt := executor.JSONString(data["text"]); txt != "" {
		out = append(out, executor.ProgressEvent{AssistantText: txt})
	}
	usage := data["usage"]
	if len(usage) == 0 {
		usage = event["usage"]
	}
	if len(usage) == 0 {
		usage = state.LastUsage
	}
	summary := "round finished · grok"
	if u := executor.FormatLogUsage(usage); u != "" {
		summary += " (" + u + ")"
	}
	out = append(out, executor.ProgressEvent{Entry: summary})
	return out
}
