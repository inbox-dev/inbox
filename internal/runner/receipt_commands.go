package runner

import (
	"strings"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func engineSupportsNativeSlash(engine string) bool {
	if adapter, ok := executors.Get(strings.TrimSpace(engine)); ok {
		return executor.CapabilitiesOf(adapter).NativeSlashCommands
	}
	return false
}

func isEmptyComposeBody(body string) bool {
	stripped := strings.TrimSpace(acceptedRE.ReplaceAllString(commentsRE.ReplaceAllString(body, ""), ""))
	if cmd, tsk, isForm := workspace.ParseComposeForm(stripped); isForm {
		return cmd == "" && tsk == ""
	}
	return stripped == ""
}

func extractIntakeBody(raw string, compose bool) (body, titleSource string) {
	body = commentsRE.ReplaceAllString(raw, "")
	if compose {
		body = acceptedRE.ReplaceAllString(body, "")
	}
	titleSource = body
	if compose {
		if cmd, tsk, isForm := workspace.ParseComposeForm(body); isForm {
			body = workspace.CombineComposeCommandAndTask(cmd, tsk)
			if tsk != "" {
				titleSource = tsk
			} else {
				titleSource = body
			}
		}
	}
	return body, titleSource
}

func preserveReceiptDraft(current, next, lastAnswer, lang string) string {
	_, pendingCmd, pendingReply := workspace.SplitAnswerParts(current)
	pending := cleanAnswer(workspace.CombineCommandAndBody(pendingCmd, pendingReply))
	if pending == "" || pending == lastAnswer {
		return next
	}
	head, _ := workspace.SplitAnswer(next)
	return strings.TrimRight(head, "\n") + "\n\n" + workspace.ReplyFormTail(lang, cleanAnswer(pendingCmd), cleanAnswer(pendingReply))
}

func commandsSection(status, engine, lang string) string {
	var b strings.Builder
	b.WriteString("## " + i18n.T(lang, "receipt.heading.commands") + "\n\n")
	b.WriteString(i18n.T(lang, "receipt.commands.header") + "\n")
	if status == "closed" {
		b.WriteString(i18n.T(lang, "receipt.commands.closed") + "\n")
		return b.String()
	}
	if engineSupportsNativeSlash(engine) {
		b.WriteString(i18n.T(lang, "receipt.commands.slash.goal") + "\n")
	}
	b.WriteString(i18n.T(lang, "receipt.commands.slash.swarm") + "\n")
	b.WriteString(i18n.T(lang, "receipt.commands.slash.plan") + "\n")
	b.WriteString(i18n.T(lang, "receipt.commands.slash.compact") + "\n")
	b.WriteString(i18n.T(lang, "receipt.commands.slash.model_effort") + "\n")
	switch status {
	case "running":
		b.WriteString(i18n.T(lang, "receipt.commands.running") + "\n")
	case "later":
		b.WriteString(i18n.T(lang, "receipt.commands.later") + "\n")
	default:
		b.WriteString(i18n.T(lang, "receipt.commands.active") + "\n")
	}
	return b.String()
}
