package runner

import (
	"fmt"
	"math"
	"strings"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const (
	highContextTokens = 200_000
	highContextPct    = 75
	highContextRounds = 15
)

func isHighContextSession(meta workspace.Meta) bool {
	if meta.ContextTokens >= highContextTokens {
		return true
	}
	if meta.ContextWindow > 0 && meta.ContextTokens*100/meta.ContextWindow >= highContextPct {
		return true
	}
	return meta.Round >= highContextRounds
}

func formatContextWindowLine(meta workspace.Meta, lang string, showHighHint bool) string {
	if meta.ContextTokens <= 0 {
		return ""
	}
	used := formatTokenCount(float64(meta.ContextTokens))
	line := used
	if meta.ContextWindow > 0 {
		pct := math.Round(float64(meta.ContextTokens) * 100 / float64(meta.ContextWindow))
		line = fmt.Sprintf("%s / %s (%.0f%%)", used, formatTokenCount(float64(meta.ContextWindow)), pct)
	}
	if showHighHint && isHighContextSession(meta) {
		return line + i18n.T(lang, "receipt.session.context_high_hint")
	}
	return line
}

func engineSupportsNativeSlash(engine string) bool {
	if adapter, ok := executors.Get(strings.TrimSpace(engine)); ok {
		return executor.CapabilitiesOf(adapter).NativeSlashCommands
	}
	return false
}

func isEmptyComposeBody(fm map[string]string, body string) bool {
	if strings.TrimSpace(fm["command"]) != "" {
		return false
	}
	stripped := strings.TrimSpace(acceptedRE.ReplaceAllString(commentsRE.ReplaceAllString(body, ""), ""))
	if cmd, tsk, isForm := workspace.ParseComposeForm(stripped); isForm {
		return cmd == "" && tsk == ""
	}
	return stripped == ""
}

func extractIntakeBody(fm map[string]string, raw string, compose bool) (body, titleSource string) {
	body = commentsRE.ReplaceAllString(raw, "")
	if compose {
		body = acceptedRE.ReplaceAllString(body, "")
	}
	titleSource = body
	if compose {
		fmCmd := strings.TrimSpace(fm["command"])
		delete(fm, "command")
		if legacyCmd, tsk, isForm := workspace.ParseComposeForm(body); isForm {
			cmd := fmCmd
			if cmd == "" {
				cmd = legacyCmd
			}
			body = workspace.CombineComposeCommandAndTask(cmd, tsk)
			if tsk != "" {
				titleSource = tsk
			} else {
				titleSource = body
			}
		} else if fmCmd != "" {
			body = workspace.CombineComposeCommandAndTask(fmCmd, body)
			if strings.TrimSpace(titleSource) == "" {
				titleSource = body
			}
		}
	}
	return body, titleSource
}

func preserveReceiptDraft(current, next, lastAnswer, lang string) string {
	curFM, _ := workspace.ReadDocument(current)
	_, legacyCmd, pendingReply := workspace.SplitAnswerParts(current)
	pendingCmd := strings.TrimSpace(curFM["command"])
	if pendingCmd == "" {
		pendingCmd = legacyCmd
	}
	pending := cleanAnswer(workspace.CombineCommandAndBody(pendingCmd, pendingReply))
	if pending == "" || pending == lastAnswer {
		return next
	}
	nextFM, nextBody := workspace.ReadDocument(next)
	if pendingCmd != "" {
		nextFM["command"] = cleanAnswer(pendingCmd)
	}
	head, _ := workspace.SplitAnswer(nextBody)
	body := strings.TrimRight(head, "\n") + "\n\n" + workspace.ReplyFormTail(lang, cleanAnswer(pendingReply))
	return workspace.Document(nextFM, body)
}

func commandsSection(status, engine, lang string) string {
	var b strings.Builder
	if status != "closed" {
		b.WriteString(i18n.T(lang, "receipt.commands.slash.header") + "\n")
		if engineSupportsNativeSlash(engine) {
			b.WriteString(i18n.T(lang, "receipt.commands.slash.goal") + "\n")
		}
		b.WriteString(i18n.T(lang, "receipt.commands.slash.swarm") + "\n")
		b.WriteString(i18n.T(lang, "receipt.commands.slash.plan") + "\n")
		b.WriteString(i18n.T(lang, "receipt.commands.slash.compact") + "\n\n")
	}
	b.WriteString(i18n.T(lang, "receipt.commands.reply_header") + "\n")
	switch status {
	case "closed":
		b.WriteString(i18n.T(lang, "receipt.commands.closed") + "\n")
	case "running":
		b.WriteString(i18n.T(lang, "receipt.commands.running") + "\n")
	case "later":
		b.WriteString(i18n.T(lang, "receipt.commands.later") + "\n")
	default:
		b.WriteString(i18n.T(lang, "receipt.commands.active") + "\n")
	}
	return b.String()
}
