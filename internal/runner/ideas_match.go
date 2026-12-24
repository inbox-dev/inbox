package runner

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func buildIdeasMatchCatalog(paths workspace.Paths) (string, int) {
	cards, err := workspace.ReadIdeas(paths.IdeasFile())
	if err != nil || len(cards) == 0 {
		return "", 0
	}
	lines := make([]string, 0, len(cards))
	for _, c := range cards {
		if c.ID == "" || c.When == "" {
			continue
		}
		what := truncateRunes(c.What, 120)
		if c.Project != "" {
			lines = append(lines, fmt.Sprintf("- %s | project: %s | when: %s | what: %s", c.ID, c.Project, c.When, what))
		} else {
			lines = append(lines, fmt.Sprintf("- %s | when: %s | what: %s", c.ID, c.When, what))
		}
	}
	return strings.Join(lines, "\n"), len(lines)
}

func applyMatchedIdeas(paths workspace.Paths, rawIDs []string) []string {
	if len(rawIDs) == 0 {
		return nil
	}
	ideasFileMu.Lock()
	matched, err := workspace.RecordIdeaMatches(paths, rawIDs, time.Now())
	ideasFileMu.Unlock()
	if err != nil || len(matched) == 0 {
		return nil
	}
	ids := make([]string, 0, len(matched))
	for _, c := range matched {
		ids = append(ids, c.ID)
	}
	return ids
}

func relatedIdeasBlock(root, task string, resume bool) string {
	if resume || strings.TrimSpace(task) == "" {
		return ""
	}
	meta, err := workspace.ReadMeta(task)
	if err != nil || len(meta.MatchedIdeas) == 0 {
		return ""
	}
	cards, err := workspace.LookupIdeas(workspace.New(root), meta.MatchedIdeas)
	if err != nil || len(cards) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[RELATED_IDEAS]\n")
	b.WriteString("Deferred ideas/designs from earlier tasks that matched this task's context (use or mention briefly ONLY if genuinely helpful; read the source receipt if you need details; ignore silently if irrelevant):\n")
	for _, c := range cards {
		line := fmt.Sprintf("- [%s] %s", c.ID, c.What)
		if src := resolveIdeaSourceAbs(root, c.Source); src != "" {
			line += " (source: " + src + ")"
		}
		b.WriteString(line + "\n")
	}
	return strings.TrimSpace(b.String())
}

func resolveIdeaSourceAbs(root, source string) string {
	source = strings.TrimSpace(source)
	if source == "" {
		return ""
	}
	if strings.HasPrefix(source, "/.inbox/") || strings.HasPrefix(source, "/projects/") || source == "/pins.md" {
		return filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(source, "/")))
	}
	return source
}

func formatMatchedIdeasLine(taskDir string, matchedIDs []string, lang string) string {
	if len(matchedIDs) == 0 {
		return ""
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(taskDir)))
	paths := workspace.New(root)
	hotSet := ideaIDSet(paths.IdeasFile())
	coldSet := ideaIDSet(paths.ColdIdeasFile())
	seen := map[string]bool{}
	items := make([]string, 0, len(matchedIDs))
	for _, raw := range matchedIDs {
		id := strings.TrimSpace(strings.ToLower(raw))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		switch {
		case hotSet[id]:
			items = append(items, labeledIdeaLink(id, paths.IdeasFile(), taskDir))
		case coldSet[id]:
			items = append(items, labeledIdeaLink(id, paths.ColdIdeasFile(), taskDir))
		default:
			items = append(items, "`"+cleanInlineCode(id)+"`")
		}
	}
	if len(items) == 0 {
		return ""
	}
	return "- " + i18n.Tf(lang, "receipt.session.matched_ideas", strings.Join(items, " · ")) + "\n"
}

func ideaIDSet(path string) map[string]bool {
	cards, err := workspace.ReadIdeas(path)
	if err != nil || len(cards) == 0 {
		return nil
	}
	set := make(map[string]bool, len(cards))
	for _, c := range cards {
		if id := strings.TrimSpace(strings.ToLower(c.ID)); id != "" {
			set[id] = true
		}
	}
	return set
}

func labeledIdeaLink(id, targetPath, fromTaskDir string) string {
	link := workspace.ReceiptFileLink(targetPath, fromTaskDir)
	if idx := strings.Index(link, "]("); idx > 0 && strings.HasSuffix(link, ")") {
		return "[" + id + link[idx:len(link)-1] + "#" + id + ")"
	}
	return "`" + cleanInlineCode(id) + "`"
}
