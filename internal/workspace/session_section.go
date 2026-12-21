package workspace

import (
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
)

const (
	legacySessionStartMarker = "<!-- inbox-session:start -->"
	legacySessionEndMarker   = "<!-- inbox-session:end -->"
)

var (
	sessionHeadings        = buildSessionHeadings()
	sessionAgentModelLines = buildSessionAgentModelPrefixes()
	commandsHeadings       = buildCommandsHeadings()
	commandsBodies         = buildCommandsBodies()
	commandsTableHeaders   = buildCommandsTableHeaders()
)

func buildSessionHeadings() map[string]bool {
	m := map[string]bool{}
	for _, heading := range i18n.AllValues("receipt.heading.session") {
		m["## "+heading] = true
	}
	return m
}

func buildCommandsHeadings() map[string]bool {
	m := map[string]bool{}
	for _, heading := range i18n.AllValues("receipt.heading.commands") {
		m["## "+heading] = true
	}
	return m
}

func buildCommandsTableHeaders() map[string]bool {
	m := map[string]bool{
		"| 命令（填入 `## 命令` 或 `## 回复` 并保存） | 说明 |":                                  true,
		"| Command (write under `## Command` or `## Reply` and save) | Action |": true,
		"| 命令（填入 `## 命令`，可留空） | 说明 |":                                            true,
		"| Command (write under `## Command`, optional) | Action |":              true,
	}
	for _, list := range [][]string{
		i18n.AllValues("receipt.commands.header"),
		i18n.AllValues("template.compose.commands.header"),
	} {
		for _, val := range list {
			first, _, _ := strings.Cut(strings.TrimSpace(val), "\n")
			if first = strings.TrimSpace(first); first != "" {
				m[first] = true
			}
		}
	}
	return m
}

func buildCommandsBodies() map[string]bool {
	m := map[string]bool{}
	for _, list := range [][]string{
		i18n.AllValues("receipt.commands.running"),
		i18n.AllValues("receipt.commands.active"),
		i18n.AllValues("receipt.commands.later"),
		i18n.AllValues("receipt.commands.closed"),
	} {
		for _, val := range list {
			m[strings.TrimSpace(val)] = true
		}
	}
	return m
}

func buildSessionAgentModelPrefixes() []string {
	values := i18n.AllValues("receipt.session.agent_model")
	prefixes := make([]string, 0, len(values))
	for _, label := range values {
		prefixes = append(prefixes, "- "+label+":")
	}
	return prefixes
}

// StripSessionSection removes Inbox's generated session metadata section from
// receipt content outside fenced code blocks while preserving user-authored
// sections (even with the same heading) and verbatim code examples.
// It handles both current marker-free `## Session` / `## 会话` sections and
// legacy `<!-- inbox-session:start --> ... <!-- inbox-session:end -->` blocks.
func StripSessionSection(text string) string {
	stripped, _ := stripSessionSection(text)
	return stripped
}

// HasSessionSection reports whether text contains an Inbox-generated session
// section outside fenced code blocks (marker-free or legacy HTML-commented).
func HasSessionSection(text string) bool {
	_, found := stripSessionSection(text)
	return found
}

func stripSessionSection(text string) (string, bool) {
	afterLegacy, foundLegacy := stripLegacySessionMarkers(text)
	afterHeading, foundHeading := stripGeneratedSessionHeading(afterLegacy)
	return afterHeading, foundLegacy || foundHeading
}

func stripLegacySessionMarkers(text string) (string, bool) {
	if !strings.Contains(text, legacySessionStartMarker) {
		return text, false
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	var fenceChar byte
	var fenceLen int
	inSession := false
	found := false

	for i, line := range lines {
		if inSession {
			if endIdx := strings.Index(line, legacySessionEndMarker); endIdx >= 0 {
				inSession = false
				after := strings.TrimSpace(line[endIdx+len(legacySessionEndMarker):])
				if after != "" {
					out = append(out, after)
				}
			}
			continue
		}

		if fenceLen > 0 {
			if isClosingFenceLine(line, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
			}
			out = append(out, line)
			continue
		}

		if ch, n, ok := openingFenceLine(line); ok && hasClosingFenceLine(lines[i+1:], ch, n) {
			fenceChar = ch
			fenceLen = n
			out = append(out, line)
			continue
		}

		if startIdx := strings.Index(line, legacySessionStartMarker); startIdx >= 0 {
			rest := line[startIdx+len(legacySessionStartMarker):]
			if endRel := strings.Index(rest, legacySessionEndMarker); endRel >= 0 {
				found = true
				combined := strings.TrimSpace(line[:startIdx] + rest[endRel+len(legacySessionEndMarker):])
				if combined != "" {
					out = append(out, combined)
				}
				continue
			}
			if hasLineContainingSub(lines[i+1:], legacySessionEndMarker) {
				found = true
				if before := strings.TrimSpace(line[:startIdx]); before != "" {
					out = append(out, before)
				}
				inSession = true
				continue
			}
		}

		out = append(out, line)
	}
	if !found {
		return text, false
	}
	return strings.Join(out, "\n"), true
}

func stripGeneratedSessionHeading(text string) (string, bool) {
	lines := strings.Split(text, "\n")

	type h2Info struct {
		lineIdx int
		heading string
	}
	var headings []h2Info
	var fenceChar byte
	var fenceLen int

	for i, line := range lines {
		if fenceLen > 0 {
			if isClosingFenceLine(line, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
			}
			continue
		}
		if ch, n, ok := openingFenceLine(line); ok && hasClosingFenceLine(lines[i+1:], ch, n) {
			fenceChar = ch
			fenceLen = n
			continue
		}
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if strings.HasPrefix(trimmed, "## ") {
			headings = append(headings, h2Info{lineIdx: i, heading: trimmed})
		}
	}

	if len(headings) == 0 {
		return text, false
	}

	type lineRange struct{ start, end int }
	var remove []lineRange
	for idx, h := range headings {
		isSession := sessionHeadings[h.heading]
		isCommands := commandsHeadings[h.heading]
		if !isSession && !isCommands {
			continue
		}
		end := len(lines)
		if idx+1 < len(headings) {
			end = headings[idx+1].lineIdx
		}
		sectionLines := lines[h.lineIdx+1 : end]
		if (isSession && isGeneratedSessionBody(sectionLines)) || (isCommands && isGeneratedCommandsBody(sectionLines)) {
			remove = append(remove, lineRange{start: h.lineIdx, end: end})
		}
	}

	if len(remove) == 0 {
		return text, false
	}

	out := make([]string, 0, len(lines))
	cursor := 0
	for _, r := range remove {
		out = append(out, lines[cursor:r.start]...)
		cursor = r.end
	}
	out = append(out, lines[cursor:]...)
	return strings.Join(out, "\n"), true
}

func isGeneratedSessionBody(lines []string) bool {
	hasProgress := false
	hasChat := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		for _, prefix := range sessionAgentModelLines {
			if strings.HasPrefix(trimmed, prefix) {
				return true
			}
		}
		if strings.Contains(trimmed, "[progress.log](") {
			hasProgress = true
		}
		if strings.Contains(trimmed, "[chat.md](") {
			hasChat = true
		}
	}
	return hasProgress && hasChat
}

func isGeneratedCommandsBody(lines []string) bool {
	var nonEmpty []string
	for _, line := range lines {
		if trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r")); trimmed != "" {
			nonEmpty = append(nonEmpty, trimmed)
		}
	}
	if len(nonEmpty) == 0 {
		return false
	}
	if len(nonEmpty) == 1 && commandsBodies[nonEmpty[0]] {
		return true
	}
	if !commandsTableHeaders[nonEmpty[0]] {
		return false
	}
	for _, line := range nonEmpty {
		if !strings.HasPrefix(line, "|") {
			return false
		}
	}
	return true
}

func openingFenceLine(line string) (byte, int, bool) {
	trimmed := strings.TrimLeft(strings.TrimSuffix(line, "\r"), " \t")
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	if ch == '`' && strings.IndexByte(trimmed[n:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, n, true
}

func isClosingFenceLine(line string, ch byte, minLen int) bool {
	trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	if len(trimmed) < minLen {
		return false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] != ch {
			return false
		}
	}
	return true
}

func hasClosingFenceLine(lines []string, ch byte, minLen int) bool {
	for _, line := range lines {
		if isClosingFenceLine(line, ch, minLen) {
			return true
		}
	}
	return false
}

func hasLineContainingSub(lines []string, sub string) bool {
	for _, line := range lines {
		if strings.Contains(line, sub) {
			return true
		}
	}
	return false
}
