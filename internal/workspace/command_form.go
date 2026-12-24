package workspace

import (
	"strings"
	"unicode"

	"github.com/inbox-dev/inbox/internal/i18n"
)

var (
	commandHeadings     = buildCommandHeadings()
	composeTaskHeadings = buildComposeTaskHeadings()
)

func buildCommandHeadings() map[string]bool {
	m := map[string]bool{}
	for _, heading := range i18n.AllValues("receipt.heading.command") {
		m["## "+heading] = true
	}
	return m
}

func buildComposeTaskHeadings() map[string]bool {
	m := map[string]bool{}
	for _, heading := range i18n.AllValues("template.compose.heading.task") {
		m["## "+heading] = true
	}
	return m
}

func cleanFormSection(raw string) string {
	cleaned := strings.TrimSpace(comments.ReplaceAllString(raw, ""))
	return strings.TrimSpace(strings.ReplaceAll(cleaned, "&nbsp;", ""))
}

// SplitAnswer splits a receipt into its read-only head and the effective user
// answer, combining frontmatter `command:` (or legacy `## Command`) with `## Reply`.
func SplitAnswer(text string) (head, answer string) {
	fm, _ := ReadDocument(text)
	head, legacyCmd, reply := SplitAnswerParts(text)
	cmd := strings.TrimSpace(fm["command"])
	if cmd == "" {
		cmd = legacyCmd
	}
	return head, CombineCommandAndBody(cmd, reply)
}

// ReplyFormTail renders the receipt's editable reply section.
func ReplyFormTail(lang, reply string) string {
	replyHeading := "## " + i18n.T(lang, "receipt.heading.reply")
	var b strings.Builder
	b.WriteString(replyHeading + "\n\n")
	if r := strings.TrimSpace(reply); r != "" {
		b.WriteString(r + "\n")
	}
	return b.String()
}

// SplitAnswerParts splits a receipt body into the read-only head, the optional
// `## Command` / `## 命令` input, and the `## Reply` / `## 回复` input.
// A `## Command` heading is recognized only when it immediately precedes
// `## Reply` (with no intervening `## ` heading outside fenced code blocks).
func SplitAnswerParts(text string) (head, command, reply string) {
	offset := 0
	fenced := false
	hasCmd := false
	cmdStart := 0
	cmdBodyStart := 0

	for offset < len(text) {
		rel := strings.IndexByte(text[offset:], '\n')
		var rawLine string
		var nextOffset int
		if rel < 0 {
			rawLine = text[offset:]
			nextOffset = len(text)
		} else {
			rawLine = text[offset : offset+rel]
			nextOffset = offset + rel + 1
		}
		line := strings.TrimSuffix(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
		}
		if !fenced {
			if replyHeadings[trimmed] {
				reply = cleanFormSection(text[nextOffset:])
				if hasCmd {
					return text[:cmdStart], cleanFormSection(text[cmdBodyStart:offset]), reply
				}
				return text[:offset], "", reply
			}
			if commandHeadings[trimmed] {
				hasCmd = true
				cmdStart = offset
				cmdBodyStart = nextOffset
			} else if strings.HasPrefix(trimmed, "## ") {
				hasCmd = false
			}
		}
		offset = nextOffset
	}
	return text, "", ""
}

var knownSlashCommandNames = map[string]bool{
	"goal":     true,
	"swarm":    true,
	"plan":     true,
	"compact":  true,
	"model":    true,
	"effort":   true,
	"boost":    true,
	"browser":  true,
	"grill-me": true,
	"teamwork": true,
	"learn":    true,
	"schedule": true,
}

// CombineCommandAndBody merges an optional receipt command section and reply
// body into a single effective answer string for the runner.
func CombineCommandAndBody(command, body string) string {
	cmd := strings.TrimSpace(command)
	text := strings.TrimSpace(body)
	if cmd == "" {
		return text
	}
	if !strings.HasPrefix(cmd, "/") {
		tok, rest := splitFirstToken(cmd)
		lower := strings.ToLower(tok)
		switch {
		case (lower == "next" || lower == "queue") && rest == "" && text != "":
			return "next: " + text
		case (lower == "keep" || lower == "idea") && rest == "" && text != "":
			return "keep: " + text
		case lower == "pin" && rest == "" && text != "":
			return "pin: " + text
		case knownSlashCommandNames[lower]:
			cmd = "/" + cmd
		}
	}
	if text == "" {
		return cmd
	}
	return cmd + " " + text
}

// CombineComposeCommandAndTask merges an optional compose command section and
// task body. In new.md all commands are slash commands (or workspace skills),
// so a bare command name like `goal` or `plan` is normalized to `/goal`.
func CombineComposeCommandAndTask(command, task string) string {
	cmd := strings.TrimSpace(command)
	body := strings.TrimSpace(task)
	if cmd == "" {
		return body
	}
	if !strings.HasPrefix(cmd, "/") {
		tok, _ := splitFirstToken(cmd)
		if isSlashToken(tok) {
			cmd = "/" + cmd
		}
	}
	if body == "" {
		return cmd
	}
	return cmd + " " + body
}

// ParseComposeForm extracts the optional command and task body from a new.md
// document that uses the `## Available Commands` / `## Command` / `## Task`
// form layout. When none of those form headings are present, isForm is false
// and body is returned unchanged as task for backward compatibility.
func ParseComposeForm(body string) (command, task string, isForm bool) {
	const (
		secPreamble = iota
		secAvailable
		secCommand
		secTask
	)
	strippedBody, hadCommands := stripGeneratedCommandsBlocks(strings.ReplaceAll(comments.ReplaceAllString(body, ""), "\r\n", "\n"))
	if hadCommands {
		isForm = true
	}
	lines := strings.Split(strippedBody, "\n")
	var (
		preamble []string
		cmdLines []string
		tskLines []string
		mode     = secPreamble
		fenced   bool
	)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
		}
		if !fenced {
			switch {
			case commandsHeadings[trimmed]:
				isForm = true
				mode = secAvailable
				continue
			case commandHeadings[trimmed]:
				isForm = true
				mode = secCommand
				continue
			case composeTaskHeadings[trimmed]:
				isForm = true
				mode = secTask
				continue
			case strings.HasPrefix(trimmed, "## ") && mode != secTask && mode != secPreamble:
				mode = secTask
			}
		}
		switch mode {
		case secPreamble:
			preamble = append(preamble, line)
		case secCommand:
			cmdLines = append(cmdLines, line)
		case secTask:
			tskLines = append(tskLines, line)
		}
	}
	if !isForm {
		return "", strings.TrimSpace(body), false
	}
	cmd := strings.TrimSpace(strings.Join(cmdLines, "\n"))
	pre := strings.TrimSpace(strings.Join(preamble, "\n"))
	tsk := strings.TrimSpace(strings.Join(tskLines, "\n"))
	if pre != "" {
		if tsk != "" {
			tsk = pre + "\n\n" + tsk
		} else {
			tsk = pre
		}
	}
	return cmd, tsk, true
}

func splitFirstToken(s string) (token, rest string) {
	idx := strings.IndexFunc(s, unicode.IsSpace)
	if idx < 0 {
		return s, ""
	}
	return s[:idx], strings.TrimSpace(s[idx:])
}

func isSlashToken(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		isAlpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if i == 0 && !isAlpha {
			return false
		}
		if isAlpha || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}
