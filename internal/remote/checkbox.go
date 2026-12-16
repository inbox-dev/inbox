package remote

import (
	"regexp"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var (
	checkboxLineRE = regexp.MustCompile(`^\s*-\s*\[([ xX])\]\s*(send|close|later|pull|confirm)\b.*$`)
	htmlCommentRE  = regexp.MustCompile(`(?s)<!--.*?-->`)
)

const (
	receiptCheckboxBlock = "- [ ] send\n- [ ] close\n- [ ] later\n"
	newCheckboxBlock     = "- [ ] send\n"
	pullCheckboxBlock    = "- [ ] pull\n"
)

type parsedAction struct {
	Triggered bool
	Answer    string
	Action    string
}

func appendReceiptControls(receipt, mode string) string {
	text := normalizeNewlines(receipt)
	if mode != "checkbox" {
		return text
	}
	head, answer := workspace.SplitAnswer(text)
	if head == text {
		return text
	}
	// Strip existing control lines before appending fresh unchecked controls.
	clean := stripControlLines(answer)
	heading := extractReplyHeadingLine(text, len(head))
	var b strings.Builder
	b.WriteString(strings.TrimRight(head, "\n"))
	b.WriteString("\n\n")
	b.WriteString(heading)
	b.WriteString("\n\n")
	b.WriteString(receiptCheckboxBlock)
	if clean != "" {
		b.WriteString("\n")
		b.WriteString(clean)
		b.WriteString("\n")
	}
	return b.String()
}

func extractReplyHeadingLine(text string, headLen int) string {
	rest := text[headLen:]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		return strings.TrimSpace(rest[:nl])
	}
	return strings.TrimSpace(rest)
}

func appendNewControls(template, mode string) string {
	text := normalizeNewlines(template)
	if mode != "checkbox" {
		return text
	}
	if hasControlCheckbox(text, "send") {
		return text
	}
	return strings.TrimRight(text, "\n") + "\n\n" + newCheckboxBlock
}

func hasControlCheckbox(text, name string) bool {
	for _, line := range strings.Split(normalizeNewlines(text), "\n") {
		m := checkboxLineRE.FindStringSubmatch(line)
		if len(m) == 3 && strings.EqualFold(m[2], name) {
			return true
		}
	}
	return false
}

func stripControlLines(text string) string {
	var kept []string
	for _, line := range strings.Split(normalizeNewlines(text), "\n") {
		if checkboxLineRE.MatchString(line) {
			continue
		}
		kept = append(kept, line)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// parseReceiptReply inspects a remote receipt's reply section.
// In checkbox mode, submission requires checking [x] close, [x] later, or [x] send
// (or a fallback trailing send/发出 keyword line). In quiet mode, any non-empty reply triggers.
func parseReceiptReply(text, mode string) parsedAction {
	_, rawAnswer := workspace.SplitAnswer(normalizeNewlines(text))
	if strings.TrimSpace(rawAnswer) == "" {
		return parsedAction{}
	}
	if mode != "checkbox" {
		cleaned := stripControlLines(rawAnswer)
		if cleaned == "" {
			return parsedAction{}
		}
		return parsedAction{Triggered: true, Answer: cleaned, Action: "send"}
	}
	checked := checkedControls(rawAnswer)
	if checked["close"] {
		return parsedAction{Triggered: true, Answer: "close", Action: "close"}
	}
	if checked["later"] {
		return parsedAction{Triggered: true, Answer: "later", Action: "later"}
	}
	body := stripControlLines(rawAnswer)
	if checked["send"] && body != "" {
		return parsedAction{Triggered: true, Answer: body, Action: "send"}
	}
	if fallback, ok := extractTrailingSendWord(body); ok && fallback != "" {
		return parsedAction{Triggered: true, Answer: fallback, Action: "send"}
	}
	return parsedAction{}
}

// parseNewDocument checks whether a remote new.md edit is ready to submit.
func parseNewDocument(raw, mode string) (string, bool) {
	normalized := normalizeNewlines(raw)
	fm, body := workspace.ReadDocument(normalized)
	checked := checkedControls(body)
	cleaned := stripCommentsAndControls(body)
	if cleaned == "" {
		return "", false
	}
	if mode == "checkbox" {
		if !checked["send"] {
			fallback, ok := extractTrailingSendWord(cleaned)
			if !ok || fallback == "" {
				return "", false
			}
			cleaned = fallback
		}
	}
	if len(fm) > 0 {
		return workspace.Document(fm, cleaned+"\n"), true
	}
	return cleaned + "\n", true
}

func checkedControls(text string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(normalizeNewlines(text), "\n") {
		m := checkboxLineRE.FindStringSubmatch(line)
		if len(m) == 3 && strings.EqualFold(m[1], "x") {
			out[strings.ToLower(m[2])] = true
		}
	}
	return out
}

func stripCommentsAndControls(body string) string {
	noComments := htmlCommentRE.ReplaceAllString(normalizeNewlines(body), "")
	return stripControlLines(noComments)
}

func extractTrailingSendWord(text string) (string, bool) {
	lines := strings.Split(strings.TrimSpace(normalizeNewlines(text)), "\n")
	if len(lines) == 0 {
		return "", false
	}
	last := strings.Trim(strings.TrimSpace(lines[len(lines)-1]), "。.!！ ")
	if !isSendWord(last) {
		return "", false
	}
	return strings.TrimSpace(strings.Join(lines[:len(lines)-1], "\n")), true
}

func isSendWord(word string) bool {
	if word == "" {
		return false
	}
	for _, candidate := range i18n.AllValues("phone.send_word") {
		if strings.EqualFold(word, candidate) {
			return true
		}
	}
	return strings.EqualFold(word, "send") || word == "发出"
}
