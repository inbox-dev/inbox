package workspace

import (
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
)

var (
	commandsHeadings     = buildCommandsHeadings()
	commandsSummaries    = buildCommandsSummaries()
	commandsBodies       = buildCommandsBodies()
	commandsTableHeaders = buildCommandsTableHeaders()
	commandsTableRows    = buildCommandsTableRows()
	commandsLinePrefixes = []string{
		"- 执行指令（填顶部 `command:`）：",
		"- 执行指令（填顶部 `command:`，可留空）：",
		"- Run mode (`command:`):",
		"- Run mode (`command:`, optional):",
	}
)

func buildCommandsHeadings() map[string]bool {
	m := map[string]bool{}
	for _, heading := range i18n.AllValues("receipt.heading.commands") {
		m["## "+heading] = true
	}
	return m
}

func buildCommandsSummaries() map[string]bool {
	m := map[string]bool{}
	for _, heading := range i18n.AllValues("receipt.heading.commands") {
		m["<summary>"+heading+"</summary>"] = true
	}
	return m
}

func buildCommandsTableHeaders() map[string]bool {
	m := map[string]bool{
		"| 命令（填入 `## 命令` 或 `## 回复` 并保存） | 说明 |":                                            true,
		"| Command (write under `## Command` or `## Reply` and save) | Action |":           true,
		"| 命令（填入 `## 命令`，可留空） | 说明 |":                                                      true,
		"| Command (write under `## Command`, optional) | Action |":                        true,
		"| 命令（填入顶部 `command:` 并保存） | 说明 |":                                                 true,
		"| Command (set `command:` in frontmatter and save) | Action |":                    true,
		"| 命令（填入顶部 `command:`，可留空） | 说明 |":                                                 true,
		"| Command (set `command:` in frontmatter, optional) | Action |":                   true,
		"| 顶部 `command` | 说明 |":                                                            true,
		"| 下方回复 | 说明 |":                                                                    true,
		"| Frontmatter `command` | Action |":                                               true,
		"| Reply | Action |":                                                               true,
		"<thead><tr><th>顶部 <code>command</code></th><th>说明</th></tr></thead>":              true,
		"<thead><tr><th>下方回复</th><th>说明</th></tr></thead>":                                 true,
		"<thead><tr><th>Frontmatter <code>command</code></th><th>Action</th></tr></thead>": true,
		"<thead><tr><th>Reply</th><th>Action</th></tr></thead>":                            true,
	}
	for _, list := range [][]string{
		i18n.AllValues("receipt.commands.slash.header"),
		i18n.AllValues("receipt.commands.reply_header"),
		i18n.AllValues("template.compose.commands.header"),
	} {
		for _, val := range list {
			first, _, _ := strings.Cut(strings.TrimSpace(val), "\n")
			if first = strings.TrimSpace(first); first != "" {
				m[normalizeMarkdownTableRow(first)] = true
			}
		}
	}
	return m
}

func buildCommandsTableRows() map[string]bool {
	m := map[string]bool{}
	keys := []string{
		"receipt.commands.active", "receipt.commands.closed", "receipt.commands.later", "receipt.commands.running",
		"receipt.commands.slash.compact", "receipt.commands.slash.goal", "receipt.commands.slash.plan", "receipt.commands.slash.swarm",
		"template.compose.commands.goal", "template.compose.commands.idea", "template.compose.commands.pin", "template.compose.commands.plan", "template.compose.commands.swarm",
	}
	for _, key := range keys {
		for _, val := range i18n.AllValues(key) {
			for _, line := range strings.Split(val, "\n") {
				if row := normalizeMarkdownTableRow(line); strings.HasPrefix(row, "|") {
					m[row] = true
				}
			}
		}
	}
	for _, legacy := range []string{"| `keep` | 提炼留存为触发记忆 |", "| `keep` | Save trigger idea |"} {
		m[legacy] = true
	}
	return m
}

func normalizeMarkdownTableRow(line string) string {
	trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	if !strings.HasPrefix(trimmed, "|") || !strings.HasSuffix(trimmed, "|") {
		return trimmed
	}
	parts := strings.Split(trimmed[1:len(trimmed)-1], "|")
	for i, part := range parts {
		parts[i] = strings.TrimSpace(part)
	}
	return "| " + strings.Join(parts, " | ") + " |"
}

func isMarkdownTableDivider(line string) bool {
	trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	if !strings.HasPrefix(trimmed, "|") || !strings.HasSuffix(trimmed, "|") || !strings.Contains(trimmed, "-") {
		return false
	}
	for _, r := range trimmed {
		if r != '|' && r != '-' && r != ':' && r != ' ' && r != '\t' {
			return false
		}
	}
	return true
}

func isGeneratedMarkdownTableBlock(block []string) bool {
	if len(block) < 3 {
		return false
	}
	header := normalizeMarkdownTableRow(block[0])
	if !strings.HasPrefix(header, "|") || !commandsTableHeaders[header] {
		return false
	}
	if !isMarkdownTableDivider(block[1]) {
		return false
	}
	for _, line := range block[2:] {
		if !commandsTableRows[normalizeMarkdownTableRow(line)] {
			return false
		}
	}
	return true
}

func buildCommandsBodies() map[string]bool {
	return map[string]bool{
		"- 任务操作（填顶部 `command:`）：`later` 暂缓 · `keep` 留存 · `close` 归档":                        true,
		"- 任务操作（填顶部 `command:`）：`restore` 重新打开":                                             true,
		"- 任务操作（填顶部 `command:`）：`now` 恢复活跃 · `keep` 留存 · `close` 归档":                        true,
		"- 任务操作（填顶部 `command:`）：`stop` 停止本轮 · `next: <内容>` 排队续跑":                            true,
		"- 任务操作（填下方 `## 回复`）：`later` 暂缓 · `keep` 留存 · `close` 归档":                           true,
		"- 任务操作（填下方 `## 回复`）：`restore` 重新打开":                                                true,
		"- 任务操作（填下方 `## 回复`）：`now` 恢复活跃 · `keep` 留存 · `close` 归档":                           true,
		"- 任务操作（填下方 `## 回复`）：`stop` 停止本轮 · `next: <内容>` 排队续跑":                               true,
		"- Task action (`command:`): `later` defer · `keep` save idea · `close` archive":    true,
		"- Task action (`command:`): `restore` reopen task":                                 true,
		"- Task action (`command:`): `now` resume · `keep` save idea · `close` archive":     true,
		"- Task action (`command:`): `stop` stop round · `next: <text>` queue follow-up":    true,
		"- Task action (in `## Reply`): `later` defer · `keep` save idea · `close` archive": true,
		"- Task action (in `## Reply`): `restore` reopen task":                              true,
		"- Task action (in `## Reply`): `now` resume · `keep` save idea · `close` archive":  true,
		"- Task action (in `## Reply`): `stop` stop round · `next: <text>` queue follow-up": true,
	}
}

func isGeneratedCommandsBody(lines []string) bool {
	var nonEmpty []string
	var blocks [][]string
	var cur []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if trimmed == "" {
			if len(cur) > 0 {
				blocks = append(blocks, cur)
				cur = nil
			}
			continue
		}
		nonEmpty = append(nonEmpty, trimmed)
		cur = append(cur, trimmed)
	}
	if len(cur) > 0 {
		blocks = append(blocks, cur)
	}
	if len(nonEmpty) == 0 {
		return false
	}
	if allGeneratedCommandLines(nonEmpty) {
		return true
	}
	for _, block := range blocks {
		if isGeneratedHTMLTableBlock(block) {
			continue
		}
		if !commandsTableHeaders[block[0]] {
			return false
		}
		for _, line := range block {
			if !strings.HasPrefix(line, "|") {
				return false
			}
		}
	}
	return len(blocks) > 0
}

func isGeneratedHTMLTableBlock(block []string) bool {
	i := 0
	count := 0
	for i < len(block) {
		if block[i] != "<table>" || i+2 >= len(block) || !commandsTableHeaders[block[i+1]] {
			return false
		}
		closeIdx := -1
		for j := i + 2; j < len(block); j++ {
			if block[j] == "</table>" {
				closeIdx = j
				break
			}
		}
		if closeIdx < 0 {
			return false
		}
		count++
		i = closeIdx + 1
	}
	return count > 0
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

// stripGeneratedCommandsBlocks removes Inbox's generated command hints outside
// fenced code blocks—both current plain Markdown tables and legacy `<details>`
// command blocks—while preserving user-authored `<details>` blocks and tables.
func stripGeneratedCommandsBlocks(text string) (string, bool) {
	afterDetails, foundDetails := stripCommandsDetails(text)
	afterTables, foundTables := stripGeneratedCommandsTables(afterDetails)
	return afterTables, foundDetails || foundTables
}

func stripGeneratedCommandsTables(text string) (string, bool) {
	if !strings.Contains(text, "|") {
		return text, false
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	var fenceChar byte
	var fenceLen int
	found := false

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if fenceLen > 0 {
			if isClosingFenceLine(line, fenceChar, fenceLen) {
				fenceChar, fenceLen = 0, 0
			}
			out = append(out, line)
			continue
		}
		if ch, n, ok := openingFenceLine(line); ok && hasClosingFenceLine(lines[i+1:], ch, n) {
			fenceChar, fenceLen = ch, n
			out = append(out, line)
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(strings.TrimSuffix(line, "\r")), "|") {
			end := i + 1
			for end < len(lines) && strings.HasPrefix(strings.TrimSpace(strings.TrimSuffix(lines[end], "\r")), "|") {
				end++
			}
			if isGeneratedMarkdownTableBlock(lines[i:end]) {
				found = true
				i = end - 1
				continue
			}
		}
		out = append(out, line)
	}
	if !found {
		return text, false
	}
	return strings.Join(out, "\n"), true
}

// stripCommandsDetails removes Inbox's generated `<details><summary>Commands</summary>...</details>`
// block outside fenced code blocks while preserving user-authored `<details>` blocks.
func stripCommandsDetails(text string) (string, bool) {
	if !strings.Contains(text, "<details>") {
		return text, false
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	var fenceChar byte
	var fenceLen int
	found := false

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if fenceLen > 0 {
			if isClosingFenceLine(line, fenceChar, fenceLen) {
				fenceChar, fenceLen = 0, 0
			}
			out = append(out, line)
			continue
		}
		if ch, n, ok := openingFenceLine(line); ok && hasClosingFenceLine(lines[i+1:], ch, n) {
			fenceChar, fenceLen = ch, n
			out = append(out, line)
			continue
		}
		if strings.TrimSpace(strings.TrimSuffix(line, "\r")) == "<details>" && i+1 < len(lines) && commandsSummaries[strings.TrimSpace(strings.TrimSuffix(lines[i+1], "\r"))] {
			closeIdx := -1
			for j := i + 2; j < len(lines); j++ {
				if strings.TrimSpace(strings.TrimSuffix(lines[j], "\r")) == "</details>" {
					closeIdx = j
					break
				}
			}
			if closeIdx > i+1 && isGeneratedCommandsBody(lines[i+2:closeIdx]) {
				found = true
				i = closeIdx
				continue
			}
		}
		out = append(out, line)
	}
	if !found {
		return text, false
	}
	return strings.Join(out, "\n"), true
}
