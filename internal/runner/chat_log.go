package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/inbox-dev/inbox/internal/workspace"
)

const chatEntrySeparator = "\n\n---\n\n"

var (
	chatLogMu       sync.Mutex
	legacyChatHdrRe = regexp.MustCompile(`^## (\d{4}-\d{2}-\d{2} \d{2}:\d{2}) (.+)$`)
)

// writeChatEntry prepends a formatted conversation entry atomically to
// .run/chat.md so the newest messages always appear at the top. If an active
// legacy task still has a chronological "## YYYY-MM-DD HH:MM <role>" log, it is
// upgraded and reversed once on the first new write so the file never mixes
// newest-first entries above oldest-first entries.
func writeChatEntry(task, role, text string) error {
	return writeChatEntryAt(task, role, text, time.Now())
}

func writeChatEntryAt(task, role, text string, now time.Time) error {
	entry := formatChatEntry(workspace.FormatTimestamp(now), role, text)
	if entry == "" {
		return nil
	}

	chatLogMu.Lock()
	defer chatLogMu.Unlock()

	path := filepath.Join(task, ".run", "chat.md")
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}

	out := prependChatDocument(entry, string(old))
	return workspace.AtomicWrite(path, []byte(out), 0600)
}

func prependChatDocument(newEntry, existing string) string {
	normalized := strings.ReplaceAll(existing, "\r\n", "\n")
	trimmed := strings.Trim(strings.TrimPrefix(normalized, "\ufeff"), "\n")
	if trimmed == "" {
		return newEntry + "\n"
	}

	if legacy, ok := parseLegacyChronologicalChat(trimmed); ok {
		parts := make([]string, 0, len(legacy)+1)
		parts = append(parts, newEntry)
		for i := len(legacy) - 1; i >= 0; i-- {
			if formatted := formatChatEntry(legacy[i].stamp, legacy[i].role, legacy[i].body); formatted != "" {
				parts = append(parts, formatted)
			}
		}
		return strings.Join(parts, chatEntrySeparator) + "\n"
	}

	return newEntry + chatEntrySeparator + trimmed + "\n"
}

func formatChatEntry(timestamp, role, text string) string {
	cleanRole := sanitizeChatMeta(role)
	if cleanRole == "" {
		cleanRole = "unknown"
	}
	body, status := cleanChatBody(cleanRole, text)
	if body == "" {
		return ""
	}
	header := fmt.Sprintf("# %s · %s", sanitizeChatMeta(timestamp), cleanRole)
	if status != "" {
		header += " · " + status
	}
	return header + "\n\n" + body
}

func sanitizeChatMeta(raw string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r < ' ' {
			return -1
		}
		return r
	}, raw)
	return strings.TrimSpace(cleaned)
}

func cleanChatBody(role, text string) (body, status string) {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	trimmedRaw := strings.TrimSpace(normalized)
	if trimmedRaw == "" {
		return "", ""
	}
	docInput := strings.TrimLeft(normalized, "\n")
	switch role {
	case "user":
		_, stripped := workspace.ReadDocument(docInput)
		if body = strings.TrimSpace(stripped); body != "" {
			return body, ""
		}
		return trimmedRaw, ""
	case "agent":
		fm, stripped := workspace.ReadDocument(docInput)
		status = sanitizeChatMeta(fm["status"])
		head, _ := workspace.SplitAnswer(stripped)
		head = workspace.StripSessionSection(head)
		if body = strings.TrimSpace(head); body != "" {
			return body, status
		}
		return trimmedRaw, status
	default:
		return trimmedRaw, ""
	}
}

type legacyChatEntry struct {
	stamp string
	ts    time.Time
	role  string
	body  string
}

func parseLegacyChronologicalChat(text string) ([]legacyChatEntry, bool) {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || !legacyChatHdrRe.MatchString(lines[0]) {
		return nil, false
	}

	var entries []legacyChatEntry
	var current *legacyChatEntry
	var bodyLines []string
	var fenceChar byte
	var fenceLen int

	flush := func() {
		if current == nil {
			return
		}
		current.body = strings.TrimSpace(strings.Join(bodyLines, "\n"))
		entries = append(entries, *current)
		current = nil
		bodyLines = nil
	}

	for i, line := range lines {
		if fenceLen > 0 {
			if isClosingFence(line, fenceChar, fenceLen) {
				fenceChar = 0
				fenceLen = 0
			}
			bodyLines = append(bodyLines, line)
			continue
		}

		if ch, n, ok := openingFence(line); ok && hasClosingFence(lines[i+1:], ch, n) {
			fenceChar = ch
			fenceLen = n
			bodyLines = append(bodyLines, line)
			continue
		}

		if m := legacyChatHdrRe.FindStringSubmatch(line); m != nil {
			if ts, err := time.ParseInLocation("2006-01-02 15:04", m[1], time.Local); err == nil {
				flush()
				current = &legacyChatEntry{
					stamp: m[1],
					ts:    ts,
					role:  m[2],
				}
				continue
			}
		}

		bodyLines = append(bodyLines, line)
	}
	flush()

	if len(entries) == 0 {
		return nil, false
	}
	for i := 0; i < len(entries)-1; i++ {
		if entries[i].ts.After(entries[i+1].ts) {
			return nil, false
		}
	}
	return entries, true
}

func openingFence(line string) (byte, int, bool) {
	trimmed := strings.TrimLeft(line, " \t")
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
	// Per CommonMark, backtick fence info strings cannot contain backticks.
	if ch == '`' && strings.IndexByte(trimmed[n:], '`') >= 0 {
		return 0, 0, false
	}
	return ch, n, true
}

func isClosingFence(line string, ch byte, minLen int) bool {
	trimmed := strings.TrimSpace(line)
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

func hasClosingFence(lines []string, ch byte, minLen int) bool {
	for _, line := range lines {
		if isClosingFence(line, ch, minLen) {
			return true
		}
	}
	return false
}
