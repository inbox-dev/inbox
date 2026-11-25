package runner

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type progressState struct {
	agySaid    map[string]string
	agyTools   map[string]string
	codexCmds  map[string]bool
	grokText   strings.Builder
	emitted    []string
	lastText   string
	lastUsage  json.RawMessage
}

func newProgressState() *progressState {
	return &progressState{
		agySaid:   map[string]string{},
		agyTools:  map[string]string{},
		codexCmds: map[string]bool{},
	}
}

func sanitizeProgressText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = redactSecrets(raw)
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r >= ' ' {
			return r
		}
		return -1
	}, raw)
}

func compactOneLine(raw string, maxRunes int) string {
	s := strings.Join(strings.Fields(sanitizeProgressText(raw)), " ")
	if maxRunes > 0 {
		r := []rune(s)
		if len(r) > maxRunes {
			return string(r[:maxRunes]) + "…"
		}
	}
	return s
}

func formatToolLine(name, details string) string {
	name = compactOneLine(name, 80)
	if name == "" {
		name = "tool"
	}
	details = compactOneLine(details, 300)
	if details == "" {
		return name
	}
	return name + " · " + details
}

func compactLogPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = filepath.ToSlash(p)
	parts := strings.Split(p, "/")
	if len(parts) <= 4 {
		return p
	}
	return strings.Join(parts[len(parts)-4:], "/")
}

func formatLogDuration(sec float64) string {
	if sec <= 0 {
		return ""
	}
	if sec < 60 {
		return fmt.Sprintf("%.1fs", sec)
	}
	mins := int(sec) / 60
	rem := int(sec) % 60
	return fmt.Sprintf("%dm%ds", mins, rem)
}

func formatLogTokenCount(n float64) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM", n/1000000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", n/1000)
	}
	return fmt.Sprintf("%.0f", n)
}

func formatLogUsage(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]float64
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	var parts []string
	if v := m["input_tokens"]; v > 0 {
		parts = append(parts, "in "+formatLogTokenCount(v))
	} else if v := m["input"]; v > 0 {
		parts = append(parts, "in "+formatLogTokenCount(v))
	}
	cache := m["cache_read_tokens"]
	if cache == 0 {
		cache = m["cached_input_tokens"]
	}
	if cache == 0 {
		cache = m["cacheRead"]
	}
	if cache > 0 {
		parts = append(parts, "cache "+formatLogTokenCount(cache))
	}
	if v := m["output_tokens"]; v > 0 {
		parts = append(parts, "out "+formatLogTokenCount(v))
	} else if v := m["output"]; v > 0 {
		parts = append(parts, "out "+formatLogTokenCount(v))
	}
	if len(parts) == 0 {
		if v := m["total_tokens"]; v > 0 {
			parts = append(parts, "total "+formatLogTokenCount(v))
		}
	}
	return strings.Join(parts, " / ")
}

func jsonFloatVal(raw json.RawMessage) float64 {
	var v float64
	_ = json.Unmarshal(raw, &v)
	return v
}

func jsonIntVal(raw json.RawMessage) int {
	var v int
	if json.Unmarshal(raw, &v) == nil {
		return v
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil {
		return int(f)
	}
	return 0
}

func formatAgyToolParams(name string, rawParams json.RawMessage) string {
	if len(rawParams) == 0 {
		return ""
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(rawParams, &params) != nil {
		return compactOneLine(string(rawParams), 240)
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(jsonString(params[k])); v != "" {
				return v
			}
		}
		return ""
	}
	switch name {
	case "run_command":
		summary := str("toolSummary")
		cmd := str("CommandLine", "command")
		if summary != "" && cmd != "" {
			return summary + " — " + cmd
		}
		if summary != "" {
			return summary
		}
		return cmd
	case "read_file", "view_file":
		p := compactLogPath(str("Path", "AbsolutePath", "path"))
		start, end := jsonIntVal(params["StartLine"]), jsonIntVal(params["EndLine"])
		if p != "" && start > 0 && end > 0 {
			return fmt.Sprintf("%s:%d-%d", p, start, end)
		}
		if p != "" && start > 0 {
			return fmt.Sprintf("%s:%d+", p, start)
		}
		return p
	case "edit_file", "write_file", "replace_file_content", "multi_replace_file_content", "write_to_file":
		return compactLogPath(str("Path", "TargetFile", "path"))
	case "update_steps":
		var steps []struct {
			Title  string `json:"title"`
			Status string `json:"status"`
		}
		if json.Unmarshal(params["steps"], &steps) == nil && len(steps) > 0 {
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
	case "invoke_subagent":
		role := str("Role")
		typ := str("TypeName")
		if role != "" && typ != "" {
			return role + " (" + typ + ")"
		}
		if role != "" {
			return role
		}
		return typ
	case "search_web", "grep_search", "find_by_name":
		return str("query", "Query", "Pattern")
	}
	if s := str("toolSummary", "url", "Path", "path", "CommandLine", "command", "query", "Query", "Action", "TaskId"); s != "" {
		return s
	}
	return compactOneLine(string(rawParams), 240)
}

var nonZeroExitRE = regexp.MustCompile(`Command exited with code ([1-9]\d*)`)

func toolFailureSnippet(output string) string {
	if output == "" {
		return ""
	}
	if m := nonZeroExitRE.FindStringSubmatch(output); len(m) == 2 {
		return "exit " + m[1]
	}
	trimmed := strings.TrimSpace(output)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "error:") || strings.HasPrefix(lower, "failed") || strings.Contains(lower, "permission denied") {
		line, _, _ := strings.Cut(trimmed, "\n")
		return compactOneLine(line, 160)
	}
	return ""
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
		p := compactLogPath(c.Path)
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

func formatLabeledBlock(label, text string) string {
	text = sanitizeProgressText(text)
	if text == "" {
		return ""
	}
	if strings.Contains(text, "\n") {
		return label + ":\n" + text
	}
	return label + ": " + text
}

// extractProgressEvents converts one raw JSON stream line into faithful,
// verbatim progress log entries and assistant chat messages without adding
// editorial commentary.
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
					line := fmt.Sprintf("command_execution [exit %d] · %s", code, compactOneLine(cmd, 240))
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
				args := compactOneLine(string(item["arguments"]), 220)
				if args == "null" || args == "{}" {
					args = ""
				}
				entries = append(entries, formatToolLine("mcp_tool_call", strings.TrimSpace(label+" "+args)))
			case kind == "item.completed" && typ == "mcp_tool_call":
				if errText := compactOneLine(jsonString(item["error"]), 240); errText != "" {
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
				if stepState == "ACTIVE" {
					label := formatToolLine(name, formatAgyToolParams(name, tool["parameters"]))
					state.agyTools[stepID] = label
					entries = append(entries, label)
				} else if stepState == "DONE" {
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
			usage := step["usage"]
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
			args := compactOneLine(string(event["args"]), 240)
			if args == "null" || args == "{}" {
				args = ""
			}
			entries = append(entries, formatToolLine(jsonString(event["toolName"]), args))
		case "tool_execution_end":
			var isErr bool
			if json.Unmarshal(event["isError"], &isErr) == nil && isErr {
				entries = append(entries, formatToolLine(jsonString(event["toolName"])+" [error]", compactOneLine(string(event["result"]), 240)))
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
			args := compactOneLine(string(rawArgs), 240)
			if args == "null" || args == "{}" {
				args = ""
			}
			entries = append(entries, formatToolLine(name, args))
		case "tool_result":
			if errMsg := compactOneLine(jsonString(data["error"]), 240); errMsg != "" {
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
