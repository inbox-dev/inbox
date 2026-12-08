package runner

import "github.com/inbox-dev/inbox/internal/i18n"

func commandsSection(status, lang string) string {
	var body string
	switch status {
	case "running":
		body = i18n.T(lang, "receipt.commands.running")
	case "later":
		body = i18n.T(lang, "receipt.commands.later")
	case "closed":
		body = i18n.T(lang, "receipt.commands.closed")
	default:
		body = i18n.T(lang, "receipt.commands.active")
	}
	return "## " + i18n.T(lang, "receipt.heading.commands") + "\n\n" + body + "\n"
}
