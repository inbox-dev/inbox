package workspace

import (
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
)

var (
	commandsHeadings     = buildCommandsHeadings()
	commandsBodies       = buildCommandsBodies()
	commandsTableHeaders = buildCommandsTableHeaders()
	commandsLinePrefixes = buildCommandsLinePrefixes()
)

func buildCommandsHeadings() map[string]bool {
	m := map[string]bool{}
	for _, heading := range i18n.AllValues("receipt.heading.commands") {
		m["## "+heading] = true
	}
	return m
}

func buildCommandsTableHeaders() map[string]bool {
	return map[string]bool{
		"| 命令（填入 `## 命令` 或 `## 回复` 并保存） | 说明 |":                                  true,
		"| Command (write under `## Command` or `## Reply` and save) | Action |": true,
		"| 命令（填入 `## 命令`，可留空） | 说明 |":                                            true,
		"| Command (write under `## Command`, optional) | Action |":              true,
		"| 命令（填入顶部 `command:` 并保存） | 说明 |":                                       true,
		"| Command (set `command:` in frontmatter and save) | Action |":          true,
		"| 命令（填入顶部 `command:`，可留空） | 说明 |":                                       true,
		"| Command (set `command:` in frontmatter, optional) | Action |":         true,
	}
}

func buildCommandsLinePrefixes() []string {
	var prefixes []string
	for _, list := range [][]string{
		i18n.AllValues("receipt.commands.slash.prefix"),
		i18n.AllValues("template.compose.commands.prefix"),
	} {
		for _, val := range list {
			if p := strings.TrimSpace(val); p != "" {
				prefixes = append(prefixes, p)
			}
		}
	}
	return prefixes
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
	if allGeneratedCommandLines(nonEmpty) {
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

func allGeneratedCommandLines(lines []string) bool {
	for _, line := range lines {
		if commandsBodies[line] {
			continue
		}
		matched := false
		for _, prefix := range commandsLinePrefixes {
			if strings.HasPrefix(line, prefix) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}
