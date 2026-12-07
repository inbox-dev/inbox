package executor

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

func (s *ProgressState) SanitizeText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if s != nil && s.Redact != nil {
		raw = s.Redact(raw)
	}
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r >= ' ' {
			return r
		}
		return -1
	}, raw)
}

func (s *ProgressState) CompactOneLine(raw string) string {
	return strings.Join(strings.Fields(s.SanitizeText(raw)), " ")
}

func (s *ProgressState) FormatToolLine(name, details string) string {
	name = s.CompactOneLine(name)
	if name == "" {
		name = "tool"
	}
	details = s.CompactOneLine(details)
	if details == "" {
		return name
	}
	return name + " · " + details
}

func (s *ProgressState) FormatLabeledBlock(label, text string) string {
	text = s.SanitizeText(text)
	if text == "" {
		return ""
	}
	if strings.Contains(text, "\n") {
		return label + ":\n" + text
	}
	return label + ": " + text
}

func CompactLogPath(p string) string {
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

func FormatLogDuration(sec float64) string {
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

func FormatLogUsage(raw json.RawMessage) string {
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

func JSONFloat(raw json.RawMessage) float64 {
	var v float64
	_ = json.Unmarshal(raw, &v)
	return v
}

func JSONInt(raw json.RawMessage) int {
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

var nonZeroExitRE = regexp.MustCompile(`Command exited with code ([1-9]\d*)`)

func (s *ProgressState) ToolFailureSnippet(output string) string {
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
		return s.CompactOneLine(line)
	}
	return ""
}
