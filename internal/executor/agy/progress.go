package agy

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/inbox-dev/inbox/internal/executor"
)

func (Executor) ParseProgressLine(event map[string]json.RawMessage, turn executor.TurnState, state *executor.ProgressState) []executor.ProgressEvent {
	kind := executor.JSONString(event["event"])
	var step map[string]json.RawMessage
	_ = json.Unmarshal(event[kind], &step)
	switch kind {
	case "init":
		if cmds := parseAgyExpandedCommands(step["expanded_commands"]); len(cmds) > 0 {
			return []executor.ProgressEvent{{Entry: "slash: " + strings.Join(cmds, ", ")}}
		}
	case "step_update":
		return parseAgyStepUpdate(step, state)
	case "result":
		return parseAgyResult(step, turn, state)
	}
	return nil
}

func parseAgyStepUpdate(step map[string]json.RawMessage, state *executor.ProgressState) []executor.ProgressEvent {
	stepID := executor.JSONString(step["step_index"])
	if stepID == "" {
		var number int
		if json.Unmarshal(step["step_index"], &number) == nil {
			stepID = strconv.Itoa(number)
		}
	}
	stepType := executor.JSONString(step["step_type"])
	stepState := executor.JSONString(step["state"])
	switch stepType {
	case "tool":
		return parseAgyToolStep(stepID, stepState, step, state)
	case "agent_response":
		if delta := executor.JSONString(step["text_delta"]); delta != "" {
			state.AgySaid[stepID] += delta
		}
		if stepState == "DONE" {
			text := state.AgySaid[stepID]
			delete(state.AgySaid, stepID)
			return []executor.ProgressEvent{{AssistantText: text}}
		}
	case "thought", "thinking":
		if text := executor.JSONString(step["text"]); text != "" {
			if block := state.FormatLabeledBlock("thinking", text); block != "" {
				return []executor.ProgressEvent{{Entry: block}}
			}
		}
	default:
		if stepType == "error_message" || stepState == "ERROR" {
			detail := firstNonEmpty(executor.JSONString(step["error"]), executor.JSONString(step["message"]), "step "+stepID+" error")
			return []executor.ProgressEvent{{Entry: state.FormatLabeledBlock("error (agy)", detail)}}
		}
	}
	return nil
}

func parseAgyToolStep(stepID, stepState string, step map[string]json.RawMessage, state *executor.ProgressState) []executor.ProgressEvent {
	var tool map[string]json.RawMessage
	_ = json.Unmarshal(step["tool_info"], &tool)
	name := firstNonEmpty(executor.JSONString(tool["name"]), executor.JSONString(step["tool_name"]))
	if stepState == "ACTIVE" {
		label := state.FormatToolLine(name, formatAgyToolParams(name, tool["parameters"], state))
		state.AgyTools[stepID] = label
		return []executor.ProgressEvent{{Entry: label}}
	}
	if stepState != "DONE" {
		return nil
	}
	dur := executor.JSONFloat(step["duration_seconds"])
	fail := state.ToolFailureSnippet(executor.JSONString(tool["output"]))
	label, seen := state.AgyTools[stepID]
	var out []executor.ProgressEvent
	if !seen {
		label = state.FormatToolLine(name, formatAgyToolParams(name, tool["parameters"], state))
		out = append(out, executor.ProgressEvent{Entry: label})
	}
	delete(state.AgyTools, stepID)
	if fail != "" {
		durPart := ""
		if d := executor.FormatLogDuration(dur); d != "" {
			durPart = " " + d
		}
		out = append(out, executor.ProgressEvent{Entry: fmt.Sprintf("%s [failed%s]: %s", label, durPart, fail)})
	} else if dur >= 5 {
		out = append(out, executor.ProgressEvent{Entry: fmt.Sprintf("%s [done %s]", label, executor.FormatLogDuration(dur))})
	}
	return out
}

func parseAgyResult(step map[string]json.RawMessage, turn executor.TurnState, state *executor.ProgressState) []executor.ProgressEvent {
	var out []executor.ProgressEvent
	if resp := executor.JSONString(step["response"]); resp != "" {
		out = append(out, executor.ProgressEvent{AssistantText: resp, CheckSuffix: true})
	}
	if len(turn.AgyDenied) > 0 {
		out = append(out, executor.ProgressEvent{Entry: "denied: " + strings.Join(turn.AgyDenied, ", ")})
	}
	if status := executor.JSONString(step["status"]); status != "" && status != "SUCCESS" {
		errMsg := firstNonEmpty(executor.JSONString(step["error"]), "status="+status)
		out = append(out, executor.ProgressEvent{Entry: state.FormatLabeledBlock("error (agy)", errMsg)})
	}
	var meta []string
	if d := executor.FormatLogDuration(executor.JSONFloat(step["duration_seconds"])); d != "" {
		meta = append(meta, d)
	}
	usage := turn.Usage
	if len(usage) == 0 {
		usage = step["usage"]
	}
	if len(usage) == 0 {
		usage = step["stats"]
	}
	if u := executor.FormatLogUsage(usage); u != "" {
		meta = append(meta, u)
	}
	line := "round finished · agy"
	if len(meta) > 0 {
		line += " (" + strings.Join(meta, " · ") + ")"
	}
	out = append(out, executor.ProgressEvent{Entry: line})
	return out
}

func formatAgyToolParams(name string, rawParams json.RawMessage, state *executor.ProgressState) string {
	if len(rawParams) == 0 {
		return ""
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(rawParams, &params) != nil {
		return state.CompactOneLine(string(rawParams))
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(executor.JSONString(params[k])); v != "" {
				return v
			}
		}
		return ""
	}
	switch name {
	case "run_command":
		summary, cmd := str("toolSummary"), str("CommandLine", "command")
		if summary != "" && cmd != "" {
			return summary + " — " + cmd
		}
		return firstNonEmpty(summary, cmd)
	case "read_file", "view_file":
		return formatAgyReadFile(str("Path", "AbsolutePath", "path"), params)
	case "edit_file", "write_file", "replace_file_content", "multi_replace_file_content", "write_to_file":
		return executor.CompactLogPath(str("Path", "TargetFile", "path"))
	case "update_steps":
		if label := formatAgySteps(params["steps"]); label != "" {
			return label
		}
	case "invoke_subagent":
		role, typ := str("Role"), str("TypeName")
		if role != "" && typ != "" {
			return role + " (" + typ + ")"
		}
		return firstNonEmpty(role, typ)
	case "swarm":
		return formatAgySwarmParams(str("action", "Action"), str("name", "Name"), str("title", "Title"))
	case "post_message":
		return state.CompactOneLine(str("message", "body", "content", "Message"))
	case "read_board":
		return firstNonEmpty(str("since", "filter"), "board")
	case "swarm_wait":
		return firstNonEmpty(str("reason", "until"), "waiting for board")
	case "search_web", "grep_search", "find_by_name":
		return str("query", "Query", "Pattern")
	}
	if s := str("toolSummary", "url", "Path", "path", "CommandLine", "command", "query", "Query", "Action", "TaskId"); s != "" {
		return s
	}
	return state.CompactOneLine(string(rawParams))
}

func formatAgyReadFile(rawPath string, params map[string]json.RawMessage) string {
	p := executor.CompactLogPath(rawPath)
	start, end := executor.JSONInt(params["StartLine"]), executor.JSONInt(params["EndLine"])
	if p != "" && start > 0 && end > 0 {
		return fmt.Sprintf("%s:%d-%d", p, start, end)
	}
	if p != "" && start > 0 {
		return fmt.Sprintf("%s:%d+", p, start)
	}
	return p
}

func formatAgySteps(raw json.RawMessage) string {
	var steps []struct {
		Title  string `json:"title"`
		Status string `json:"status"`
	}
	if json.Unmarshal(raw, &steps) != nil || len(steps) == 0 {
		return ""
	}
	done := 0
	var active []string
	for _, st := range steps {
		if st.Status == "done" {
			done++
		} else if st.Status == "in_progress" && st.Title != "" {
			active = append(active, st.Title)
		}
	}
	label := fmt.Sprintf("%d/%d done", done, len(steps))
	if len(active) > 0 {
		label += " · " + strings.Join(active, ", ")
	}
	return label
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
