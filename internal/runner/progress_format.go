package runner

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

type progressState struct {
	agySaid   map[string]string
	agyTools  map[string]string
	codexCmds map[string]bool
	grokText  strings.Builder
	emitted   []string
	lastText  string
	lastUsage json.RawMessage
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

func compactOneLine(raw string) string {
	return strings.Join(strings.Fields(sanitizeProgressText(raw)), " ")
}

func formatToolLine(name, details string) string {
	name = compactOneLine(name)
	if name == "" {
		name = "tool"
	}
	details = compactOneLine(details)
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
		return compactOneLine(string(rawParams))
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
	return compactOneLine(string(rawParams))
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
		return compactOneLine(line)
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
