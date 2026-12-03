package runner

import (
	"encoding/json"
	"fmt"
	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/workspace"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func extractProgressEvents(engine string, rawLine []byte, turn executor.TurnState, state *progressState) ([]string, []string) {
	if state == nil {
		state = newProgressState()
	}
	var event map[string]json.RawMessage
	if json.Unmarshal(rawLine, &event) != nil {
		return nil, nil
	}
	var entries, chat []string
	addAssistant := func(raw string) {
		msg := sanitizeProgressText(raw)
		if msg == "" || msg == state.lastText {
			return
		}
		for _, prev := range state.emitted {
			if prev == msg {
				return
			}
		}
		entries = append(entries, formatLabeledBlock("assistant", msg))
		chat = append(chat, msg)
		state.emitted = append(state.emitted, msg)
		state.lastText = msg
	}

	switch engine {
	case "codex":
		kind := jsonString(event["type"])
		switch kind {
		case "item.started", "item.completed":
			var item map[string]json.RawMessage
			if json.Unmarshal(event["item"], &item) != nil {
				break
			}
			typ := jsonString(item["type"])
			itemID := jsonString(item["id"])
			switch {
			case kind == "item.completed" && typ == "agent_message":
				addAssistant(jsonString(item["text"]))
			case kind == "item.completed" && typ == "reasoning":
				if block := formatLabeledBlock("reasoning", jsonString(item["text"])); block != "" {
					entries = append(entries, block)
				}
			case kind == "item.started" && typ == "command_execution":
				cmd := jsonString(item["command"])
				if itemID != "" {
					state.codexCmds[itemID] = true
				}
				entries = append(entries, formatToolLine("command_execution", cmd))
			case kind == "item.completed" && typ == "command_execution":
				cmd := jsonString(item["command"])
				code := jsonIntVal(item["exit_code"])
				if itemID != "" && !state.codexCmds[itemID] {
					entries = append(entries, formatToolLine("command_execution", cmd))
				}
				delete(state.codexCmds, itemID)
				if code != 0 {
					line := fmt.Sprintf("command_execution [exit %d] · %s", code, compactOneLine(cmd))
					if out := sanitizeProgressText(jsonString(item["aggregated_output"])); out != "" {
						line += "\n" + out
					}
					entries = append(entries, line)
				}
			case kind == "item.completed" && typ == "file_change":
				entries = append(entries, formatToolLine("file_change", formatFileChangeList(item["changes"])))
			case kind == "item.started" && typ == "mcp_tool_call":
				label := jsonString(item["tool"])
				if srv := jsonString(item["server"]); srv != "" && label != "" {
					label = srv + "/" + label
				}
				args := compactOneLine(string(item["arguments"]))
				if args == "null" || args == "{}" {
					args = ""
				}
				entries = append(entries, formatToolLine("mcp_tool_call", strings.TrimSpace(label+" "+args)))
			case kind == "item.completed" && typ == "mcp_tool_call":
				if errText := compactOneLine(jsonString(item["error"])); errText != "" {
					entries = append(entries, formatToolLine("mcp_tool_call [error]", jsonString(item["tool"])+": "+errText))
				}
			case kind == "item.started" && typ == "web_search":
				entries = append(entries, formatToolLine("web_search", jsonString(item["query"])))
			}
		case "turn.completed":
			summary := "round finished · codex"
			if usage := formatLogUsage(event["usage"]); usage != "" {
				summary += " (" + usage + ")"
			}
			entries = append(entries, summary)
		case "turn.failed", "error":
			msg := executor.EventError(event)
			entries = append(entries, formatLabeledBlock("error (codex)", msg))
		}

	case "agy":
		kind := jsonString(event["event"])
		var step map[string]json.RawMessage
		_ = json.Unmarshal(event[kind], &step)
		switch kind {
		case "step_update":
			stepID := jsonString(step["step_index"])
			if stepID == "" {
				var number int
				if json.Unmarshal(step["step_index"], &number) == nil {
					stepID = strconv.Itoa(number)
				}
			}
			stepType := jsonString(step["step_type"])
			stepState := jsonString(step["state"])
			switch stepType {
			case "tool":
				var tool map[string]json.RawMessage
				_ = json.Unmarshal(step["tool_info"], &tool)
				name := jsonString(tool["name"])
				if name == "" {
					name = jsonString(step["tool_name"])
				}
				switch stepState {
				case "ACTIVE":
					label := formatToolLine(name, formatAgyToolParams(name, tool["parameters"]))
					state.agyTools[stepID] = label
					entries = append(entries, label)
				case "DONE":
					dur := jsonFloatVal(step["duration_seconds"])
					fail := toolFailureSnippet(jsonString(tool["output"]))
					label, seen := state.agyTools[stepID]
					if !seen {
						label = formatToolLine(name, formatAgyToolParams(name, tool["parameters"]))
						entries = append(entries, label)
					}
					delete(state.agyTools, stepID)
					if fail != "" {
						durPart := ""
						if d := formatLogDuration(dur); d != "" {
							durPart = " " + d
						}
						entries = append(entries, fmt.Sprintf("%s [failed%s]: %s", label, durPart, fail))
					} else if dur >= 5 {
						entries = append(entries, fmt.Sprintf("%s [done %s]", label, formatLogDuration(dur)))
					}
				}
			case "agent_response":
				if delta := jsonString(step["text_delta"]); delta != "" {
					state.agySaid[stepID] += delta
				}
				if stepState == "DONE" {
					addAssistant(state.agySaid[stepID])
					delete(state.agySaid, stepID)
				}
			case "thought", "thinking":
				if text := jsonString(step["text"]); text != "" {
					if block := formatLabeledBlock("thinking", text); block != "" {
						entries = append(entries, block)
					}
				}
			default:
				if stepType == "error_message" || stepState == "ERROR" {
					detail := jsonString(step["error"])
					if detail == "" {
						detail = jsonString(step["message"])
					}
					if detail == "" {
						detail = "step " + stepID + " error"
					}
					entries = append(entries, formatLabeledBlock("error (agy)", detail))
				}
			}
		case "result":
			if resp := sanitizeProgressText(jsonString(step["response"])); resp != "" {
				already := false
				for _, prev := range state.emitted {
					if prev == resp || strings.HasSuffix(resp, prev) {
						already = true
						break
					}
				}
				if !already {
					addAssistant(resp)
				}
			}
			if len(turn.AgyDenied) > 0 {
				entries = append(entries, "denied: "+strings.Join(turn.AgyDenied, ", "))
			}
			if status := jsonString(step["status"]); status != "" && status != "SUCCESS" {
				errMsg := jsonString(step["error"])
				if errMsg == "" {
					errMsg = "status=" + status
				}
				entries = append(entries, formatLabeledBlock("error (agy)", errMsg))
			}
			var meta []string
			if d := formatLogDuration(jsonFloatVal(step["duration_seconds"])); d != "" {
				meta = append(meta, d)
			}
			usage := turn.Usage
			if len(usage) == 0 {
				usage = step["usage"]
			}
			if len(usage) == 0 {
				usage = step["stats"]
			}
			if u := formatLogUsage(usage); u != "" {
				meta = append(meta, u)
			}
			line := "round finished · agy"
			if len(meta) > 0 {
				line += " (" + strings.Join(meta, " · ") + ")"
			}
			entries = append(entries, line)
		}

	case "pi":
		kind := jsonString(event["type"])
		switch kind {
		case "tool_execution_start":
			args := compactOneLine(string(event["args"]))
			if args == "null" || args == "{}" {
				args = ""
			}
			entries = append(entries, formatToolLine(jsonString(event["toolName"]), args))
		case "tool_execution_end":
			var isErr bool
			if json.Unmarshal(event["isError"], &isErr) == nil && isErr {
				entries = append(entries, formatToolLine(jsonString(event["toolName"])+" [error]", compactOneLine(string(event["result"]))))
			}
		case "message_update":
			var message map[string]json.RawMessage
			_ = json.Unmarshal(event["assistantMessageEvent"], &message)
			if jsonString(message["type"]) == "text_end" {
				addAssistant(jsonString(message["content"]))
			}
		case "message_end":
			var msg map[string]json.RawMessage
			if json.Unmarshal(event["message"], &msg) == nil {
				if len(msg["usage"]) > 0 {
					state.lastUsage = msg["usage"]
				}
				if jsonString(msg["stopReason"]) == "error" {
					entries = append(entries, formatLabeledBlock("error (pi)", jsonString(msg["errorMessage"])))
				}
				if jsonString(msg["role"]) == "assistant" && turn.FinalMessage != "" {
					addAssistant(turn.FinalMessage)
				}
			}
		case "agent_settled", "agent_end":
			summary := "round finished · pi"
			if usage := formatLogUsage(state.lastUsage); usage != "" {
				summary += " (" + usage + ")"
			}
			entries = append(entries, summary)
		}

	case "grok":
		kind := jsonString(event["type"])
		if kind == "" {
			kind = jsonString(event["event"])
		}
		var data map[string]json.RawMessage
		_ = json.Unmarshal(event["data"], &data)
		if data == nil {
			data = event
		}
		switch kind {
		case "tool_use":
			name := jsonString(data["name"])
			if name == "" {
				name = jsonString(data["tool"])
			}
			rawArgs := data["input"]
			if len(rawArgs) == 0 {
				rawArgs = data["arguments"]
			}
			args := compactOneLine(string(rawArgs))
			if args == "null" || args == "{}" {
				args = ""
			}
			entries = append(entries, formatToolLine(name, args))
		case "tool_result":
			if errMsg := compactOneLine(jsonString(data["error"])); errMsg != "" {
				entries = append(entries, formatToolLine(jsonString(data["name"])+" [error]", errMsg))
			}
		case "text":
			txt := jsonString(data["text"])
			if txt == "" {
				txt = jsonString(event["text"])
			}
			state.grokText.WriteString(txt)
		case "step_finish":
			if state.grokText.Len() > 0 {
				addAssistant(state.grokText.String())
				state.grokText.Reset()
			}
			if len(data["usage"]) > 0 {
				state.lastUsage = data["usage"]
			} else if len(event["usage"]) > 0 {
				state.lastUsage = event["usage"]
			}
		case "error":
			msg := executor.EventError(event)
			if msg == "agent returned an error" && len(event["data"]) > 0 {
				msg = executor.EventError(data)
			}
			entries = append(entries, formatLabeledBlock("error (grok)", msg))
		case "result", "complete", "done":
			if state.grokText.Len() > 0 {
				addAssistant(state.grokText.String())
				state.grokText.Reset()
			} else if txt := jsonString(data["text"]); txt != "" {
				addAssistant(txt)
			}
			usage := data["usage"]
			if len(usage) == 0 {
				usage = event["usage"]
			}
			if len(usage) == 0 {
				usage = state.lastUsage
			}
			summary := "round finished · grok"
			if u := formatLogUsage(usage); u != "" {
				summary += " (" + u + ")"
			}
			entries = append(entries, summary)
		}

	default:
		for _, line := range turn.ProgressLines {
			if cleaned := sanitizeProgressText(line); cleaned != "" {
				entries = append(entries, cleaned)
			}
		}
	}
	return entries, chat
}

// writeProgressLog prepends entries atomically so the newest events are always
// at the top of .run/progress.log. Multi-line entries retain verbatim formatting
// on subsequent lines without altering Markdown or code blocks.
func writeProgressLog(task string, entries []string) error {
	if len(entries) == 0 {
		return nil
	}
	path := filepath.Join(task, ".run", "progress.log")
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	var prefix strings.Builder
	stamp := time.Now().Format("15:04:05")
	for i := len(entries) - 1; i >= 0; i-- {
		entry := strings.TrimSpace(entries[i])
		if entry == "" {
			continue
		}
		first, rest, multiline := strings.Cut(entry, "\n")
		fmt.Fprintf(&prefix, "%s %s\n", stamp, first)
		if multiline {
			prefix.WriteString(rest)
			if !strings.HasSuffix(rest, "\n") {
				prefix.WriteByte('\n')
			}
		}
	}
	if prefix.Len() == 0 {
		return nil
	}
	return workspace.AtomicWrite(path, append([]byte(prefix.String()), old...), 0600)
}
