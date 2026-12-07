package codex

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/inbox-dev/inbox/internal/executor"
)

func (Executor) ParseProgressLine(event map[string]json.RawMessage, _ executor.TurnState, state *executor.ProgressState) []executor.ProgressEvent {
	kind := executor.JSONString(event["type"])
	switch kind {
	case "item.started", "item.completed":
		return parseCodexItem(kind, event["item"], state)
	case "turn.completed":
		summary := "round finished · codex"
		if usage := executor.FormatLogUsage(event["usage"]); usage != "" {
			summary += " (" + usage + ")"
		}
		return []executor.ProgressEvent{{Entry: summary}}
	case "turn.failed", "error":
		msg := executor.EventError(event)
		return []executor.ProgressEvent{{Entry: state.FormatLabeledBlock("error (codex)", msg)}}
	}
	return nil
}

func parseCodexItem(kind string, rawItem json.RawMessage, state *executor.ProgressState) []executor.ProgressEvent {
	var item map[string]json.RawMessage
	if json.Unmarshal(rawItem, &item) != nil {
		return nil
	}
	typ := executor.JSONString(item["type"])
	itemID := executor.JSONString(item["id"])
	switch {
	case kind == "item.completed" && typ == "agent_message":
		return []executor.ProgressEvent{{AssistantText: executor.JSONString(item["text"])}}
	case kind == "item.completed" && typ == "reasoning":
		if block := state.FormatLabeledBlock("reasoning", executor.JSONString(item["text"])); block != "" {
			return []executor.ProgressEvent{{Entry: block}}
		}
	case typ == "command_execution":
		return parseCodexCommand(kind, itemID, item, state)
	case kind == "item.completed" && typ == "file_change":
		return []executor.ProgressEvent{{Entry: state.FormatToolLine("file_change", formatFileChangeList(item["changes"]))}}
	case typ == "mcp_tool_call":
		return parseCodexMCPCall(kind, item, state)
	case kind == "item.started" && typ == "web_search":
		return []executor.ProgressEvent{{Entry: state.FormatToolLine("web_search", executor.JSONString(item["query"]))}}
	}
	return nil
}

func parseCodexCommand(kind, itemID string, item map[string]json.RawMessage, state *executor.ProgressState) []executor.ProgressEvent {
	cmd := executor.JSONString(item["command"])
	if kind == "item.started" {
		if itemID != "" {
			state.CodexCmds[itemID] = true
		}
		return []executor.ProgressEvent{{Entry: state.FormatToolLine("command_execution", cmd)}}
	}
	var out []executor.ProgressEvent
	if itemID != "" && !state.CodexCmds[itemID] {
		out = append(out, executor.ProgressEvent{Entry: state.FormatToolLine("command_execution", cmd)})
	}
	delete(state.CodexCmds, itemID)
	if code := executor.JSONInt(item["exit_code"]); code != 0 {
		line := fmt.Sprintf("command_execution [exit %d] · %s", code, state.CompactOneLine(cmd))
		if agg := state.SanitizeText(executor.JSONString(item["aggregated_output"])); agg != "" {
			line += "\n" + agg
		}
		out = append(out, executor.ProgressEvent{Entry: line})
	}
	return out
}

func parseCodexMCPCall(kind string, item map[string]json.RawMessage, state *executor.ProgressState) []executor.ProgressEvent {
	if kind == "item.started" {
		label := executor.JSONString(item["tool"])
		if srv := executor.JSONString(item["server"]); srv != "" && label != "" {
			label = srv + "/" + label
		}
		args := state.CompactOneLine(string(item["arguments"]))
		if args == "null" || args == "{}" {
			args = ""
		}
		return []executor.ProgressEvent{{Entry: state.FormatToolLine("mcp_tool_call", strings.TrimSpace(label+" "+args))}}
	}
	if errText := state.CompactOneLine(executor.JSONString(item["error"])); errText != "" {
		return []executor.ProgressEvent{{Entry: state.FormatToolLine("mcp_tool_call [error]", executor.JSONString(item["tool"])+": "+errText)}}
	}
	return nil
}

func formatFileChangeList(raw json.RawMessage) string {
	var changes []struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
	}
	if json.Unmarshal(raw, &changes) != nil || len(changes) == 0 {
		return ""
	}
	names := make([]string, 0, len(changes))
	for _, c := range changes {
		p := executor.CompactLogPath(c.Path)
		if p == "" {
			continue
		}
		if c.Kind != "" {
			names = append(names, c.Kind+" "+p)
		} else {
			names = append(names, p)
		}
	}
	return strings.Join(names, ", ")
}
