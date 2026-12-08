package runner

import "github.com/inbox-dev/inbox/internal/i18n"

func commandsSection(status, lang string) string {
	switch status {
	case "running":
		return i18n.T(lang, "receipt.commands.running") + "\n"
	case "later":
		return i18n.T(lang, "receipt.commands.later") + "\n"
	case "closed":
		return i18n.T(lang, "receipt.commands.closed") + "\n"
	default:
		return i18n.T(lang, "receipt.commands.active") + "\n"
	}
}
