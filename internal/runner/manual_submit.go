package runner

import (
	"strings"

	"github.com/inbox-dev/inbox/internal/settings"
)

func stripManualSendMarker(text string) (string, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return "", false
	}
	lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if !strings.EqualFold(last, "/send") {
		return "", false
	}
	body := strings.TrimSpace(strings.Join(lines[:len(lines)-1], "\n"))
	if body == "" {
		return "", false
	}
	return body, true
}

func readyIntakeBody(cfg settings.Config, body string, compose bool) (string, bool) {
	body = commentsRE.ReplaceAllString(body, "")
	if compose {
		body = acceptedRE.ReplaceAllString(body, "")
	}
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return "", false
	}
	if compose && cfg.IsManualSubmit() {
		return stripManualSendMarker(trimmed)
	}
	return trimmed, true
}

func selectTaskAnswer(cfg settings.Config, directAnswer, queued string, fromMailbox bool) string {
	if fromMailbox {
		return queued
	}
	if cfg.IsManualSubmit() {
		if marked, ok := stripManualSendMarker(directAnswer); ok {
			return marked
		}
		return ""
	}
	return directAnswer
}
