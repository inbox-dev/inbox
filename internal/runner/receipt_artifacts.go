package runner

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const maxFlatReceiptArtifacts = 8

var (
	artifactsHeadingRE = regexp.MustCompile(`^## (?:` + joinRegexAlts(i18n.AllValues("receipt.heading.artifacts"), "产物", "Artifacts") + `)[ \t]*$`)
	artifactBulletRE   = regexp.MustCompile(`^\s*[-*]\s+`)
	artifactSchemeRE   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
	artifactSuffixRE   = regexp.MustCompile(`:[1-9]\d*(?::[1-9]\d*)?$`)
	mdLinkRE           = regexp.MustCompile(`\]\(([^)\s]+)\)`)
)

type artifactEntry struct {
	text  string
	links []string
}

type artifactSectionRange struct {
	found      bool
	heading    string
	start      int
	bodyStart  int
	end        int
	bodyString string
}

// mergePreviousReceiptArtifacts carries forward still-valid linked artifact
// entries from TASK/.run/prev-receipt.md into the new receipt body so multi-round
// handoffs do not silently drop prior MRs, reports, or deliverables.
func mergePreviousReceiptArtifacts(body, taskDir, wsRoot, lang string) string {
	prevRaw, err := os.ReadFile(filepath.Join(taskDir, ".run", "prev-receipt.md"))
	if err != nil || len(prevRaw) == 0 {
		return body
	}
	prevHead, _ := workspace.SplitAnswer(string(prevRaw))
	_, prevBody := workspace.ReadDocument(prevHead)
	prevSec := findArtifactsSection(prevBody)
	if !prevSec.found {
		return body
	}
	prevEntries := parseArtifactEntries(prevSec.bodyString)
	if len(prevEntries) == 0 {
		return body
	}
	normBody := strings.ReplaceAll(body, "\r\n", "\n")
	curSec := findArtifactsSection(normBody)
	var curEntries []artifactEntry
	if curSec.found {
		curEntries = parseArtifactEntries(curSec.bodyString)
	}
	seen := make(map[string]struct{})
	for _, entry := range curEntries {
		for _, link := range entry.links {
			seen[normalizeArtifactTarget(link)] = struct{}{}
		}
	}
	var carried []artifactEntry
	for _, entry := range prevEntries {
		if len(entry.links) == 0 || allArtifactTargetsSeen(entry.links, seen) || !hasLiveArtifactLink(entry.links, taskDir, wsRoot) {
			continue
		}
		carried = append(carried, entry)
		for _, link := range entry.links {
			seen[normalizeArtifactTarget(link)] = struct{}{}
		}
	}
	if len(carried) == 0 {
		return body
	}
	rendered := renderMergedArtifacts(curEntries, carried, lang)
	if curSec.found {
		out := strings.TrimRight(normBody[:curSec.bodyStart], "\n") + "\n\n" + rendered
		if suffix := strings.TrimLeft(normBody[curSec.end:], "\n"); strings.TrimSpace(suffix) != "" {
			return out + "\n\n" + suffix
		}
		return out + "\n"
	}
	heading := "## " + i18n.T(lang, "receipt.heading.artifacts")
	return strings.TrimRight(normBody, "\n") + "\n\n" + heading + "\n\n" + rendered + "\n"
}

func findArtifactsSection(body string) artifactSectionRange {
	norm := strings.ReplaceAll(body, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	offset := 0
	inFence := false
	var sec artifactSectionRange

	for i, line := range lines {
		lineLen := len(line)
		nextOffset := offset + lineLen
		if i < len(lines)-1 {
			nextOffset++
		}
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			offset = nextOffset
			continue
		}
		if !inFence {
			if !sec.found && artifactsHeadingRE.MatchString(trimmed) {
				sec.found = true
				sec.heading = trimmed
				sec.start = offset
				sec.bodyStart = nextOffset
			} else if sec.found && strings.HasPrefix(trimmed, "## ") {
				sec.end = offset
				sec.bodyString = norm[sec.bodyStart:sec.end]
				return sec
			}
		}
		offset = nextOffset
	}
	if sec.found {
		sec.end = len(norm)
		sec.bodyString = norm[sec.bodyStart:sec.end]
	}
	return sec
}

func parseArtifactEntries(section string) []artifactEntry {
	var entries []artifactEntry
	inFence := false
	for _, rawLine := range strings.Split(strings.ReplaceAll(section, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence || trimmed == "" || isArtifactFoldWrapper(trimmed) {
			continue
		}
		if artifactBulletRE.MatchString(rawLine) {
			entries = append(entries, artifactEntry{
				text:  strings.TrimRight(rawLine, " \t"),
				links: extractArtifactLinks(rawLine),
			})
			continue
		}
		if len(entries) > 0 && (strings.HasPrefix(rawLine, "  ") || strings.HasPrefix(rawLine, "\t")) {
			last := &entries[len(entries)-1]
			last.text += "\n" + strings.TrimRight(rawLine, " \t")
			last.links = append(last.links, extractArtifactLinks(rawLine)...)
			continue
		}
		if links := extractArtifactLinks(rawLine); len(links) > 0 {
			entries = append(entries, artifactEntry{
				text:  strings.TrimRight(rawLine, " \t"),
				links: links,
			})
		}
	}
	return entries
}

func isArtifactFoldWrapper(trimmed string) bool {
	lower := strings.ToLower(trimmed)
	return lower == "<details>" || lower == "</details>" ||
		(strings.HasPrefix(lower, "<summary>") && strings.HasSuffix(lower, "</summary>"))
}

func extractArtifactLinks(line string) []string {
	matches := mdLinkRE.FindAllStringSubmatch(line, -1)
	if len(matches) == 0 {
		return nil
	}
	links := make([]string, 0, len(matches))
	for _, m := range matches {
		target := strings.TrimSpace(strings.Trim(m[1], "<>"))
		if target == "" || strings.HasPrefix(target, "#") {
			continue
		}
		links = append(links, target)
	}
	return links
}

func normalizeArtifactTarget(raw string) string {
	target := strings.TrimSpace(strings.Trim(raw, "<>"))
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return target
	}
	if decoded, err := url.PathUnescape(target); err == nil {
		target = decoded
	}
	return target
}

func allArtifactTargetsSeen(links []string, seen map[string]struct{}) bool {
	for _, link := range links {
		if _, ok := seen[normalizeArtifactTarget(link)]; !ok {
			return false
		}
	}
	return true
}

func hasLiveArtifactLink(links []string, taskDir, wsRoot string) bool {
	for _, link := range links {
		if isArtifactLinkLive(link, taskDir, wsRoot) {
			return true
		}
	}
	return false
}

func isArtifactLinkLive(raw, taskDir, wsRoot string) bool {
	target := strings.TrimSpace(strings.Trim(raw, "<>"))
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
		return true
	}
	localPath, ok := resolveArtifactLocalPath(target, taskDir, wsRoot)
	if !ok {
		return true
	}
	if isExternalRepoSourceFile(localPath, wsRoot) {
		return false
	}
	if wsRoot != "" && isPathInsideDir(localPath, wsRoot) && !isWorkspaceDeliverablePath(localPath, wsRoot) {
		return false
	}
	_, err := os.Stat(localPath)
	return err == nil
}

var externalDocArtifactExts = map[string]bool{
	".md": true, ".html": true, ".htm": true, ".pdf": true, ".png": true, ".jpg": true, ".jpeg": true, ".webp": true,
	".svg": true, ".csv": true, ".xlsx": true, ".docx": true, ".pptx": true, ".txt": true, ".log": true,
}

func isExternalRepoSourceFile(localPath, wsRoot string) bool {
	cleanPath := filepath.Clean(localPath)
	if wsRoot != "" {
		cleanRoot := filepath.Clean(wsRoot)
		if cleanPath == cleanRoot || strings.HasPrefix(cleanPath, cleanRoot+string(filepath.Separator)) {
			return false
		}
	}
	if strings.Contains(strings.ToLower(filepath.ToSlash(cleanPath)), "/docs/") {
		return false
	}
	return !externalDocArtifactExts[strings.ToLower(filepath.Ext(cleanPath))]
}

func resolveArtifactLocalPath(target, taskDir, wsRoot string) (string, bool) {
	dest, _, _ := strings.Cut(target, "#")
	dest = artifactSuffixRE.ReplaceAllString(dest, "")
	lower := strings.ToLower(dest)
	switch {
	case strings.HasPrefix(lower, "file://"):
		u, err := url.Parse(dest)
		if err != nil || u.Path == "" {
			return "", false
		}
		return unescapeArtifactPath(u.Path), true
	case strings.HasPrefix(dest, "/"):
		unescaped := unescapeArtifactPath(dest)
		if wsRoot != "" {
			wsCandidate := filepath.Join(wsRoot, filepath.FromSlash(strings.TrimPrefix(unescaped, "/")))
			if _, err := os.Stat(wsCandidate); err == nil {
				return wsCandidate, true
			}
			if _, err := os.Stat(unescaped); err == nil {
				return unescaped, true
			}
			return wsCandidate, true
		}
		return unescaped, true
	case artifactSchemeRE.MatchString(dest):
		u, err := url.Parse(dest)
		if err == nil && strings.EqualFold(u.Host, "file") && u.Path != "" {
			return unescapeArtifactPath(u.Path), true
		}
		return "", false
	default:
		unescaped := unescapeArtifactPath(dest)
		return filepath.Join(taskDir, filepath.FromSlash(unescaped)), true
	}
}

func unescapeArtifactPath(p string) string {
	if decoded, err := url.PathUnescape(p); err == nil {
		p = decoded
	}
	return filepath.Clean(p)
}

func renderMergedArtifacts(current, carried []artifactEntry, lang string) string {
	total := len(current) + len(carried)
	var visible []artifactEntry
	var folded []artifactEntry

	if total <= maxFlatReceiptArtifacts {
		visible = append(visible, current...)
		visible = append(visible, carried...)
	} else {
		visible = append(visible, current...)
		remainingSlots := maxFlatReceiptArtifacts - len(current)
		if remainingSlots > 0 {
			if remainingSlots > len(carried) {
				remainingSlots = len(carried)
			}
			visible = append(visible, carried[:remainingSlots]...)
			folded = carried[remainingSlots:]
		} else {
			folded = carried
		}
	}

	var b strings.Builder
	for i, entry := range visible {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(entry.text)
	}
	if len(folded) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("<details>\n<summary>")
		b.WriteString(i18n.Tf(lang, "receipt.artifacts.earlier_summary", len(folded)))
		b.WriteString("</summary>\n\n")
		for i, entry := range folded {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(entry.text)
		}
		b.WriteString("\n\n</details>")
	}
	return b.String()
}
