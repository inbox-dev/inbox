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
	b.WriteString("## " + i18n.T(lang, "receipt.heading.commands") + "\n\n")
	if status == "closed" {
		b.WriteString(i18n.T(lang, "receipt.commands.closed") + "\n")
		return b.String()
	}
	var modes []string
	if engineSupportsNativeSlash(engine) {
		modes = append(modes, i18n.T(lang, "receipt.commands.slash.goal"))
	}
	modes = append(modes,
		i18n.T(lang, "receipt.commands.slash.swarm"),
		i18n.T(lang, "receipt.commands.slash.plan"),
		i18n.T(lang, "receipt.commands.slash.compact"),
	)
	b.WriteString(i18n.T(lang, "receipt.commands.slash.prefix") + strings.Join(modes, " · ") + "\n")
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
