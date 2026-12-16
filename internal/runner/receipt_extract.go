package runner

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const (
	maxDiskScannedArtifacts = 12
	diskScanMtimeSlack      = 2 * time.Second
)

var (
	bareURLRE          = regexp.MustCompile(`https?://[^\s<>()\[\]"']+`)
	extractReplyHdrSet = buildExtractReplyHeadingSet()
)

func buildExtractReplyHeadingSet() map[string]bool {
	m := map[string]bool{"## Your Reply": true, "## Your reply": true, "## 你的答复": true}
	for _, h := range i18n.AllValues("receipt.heading.reply") {
		m["## "+h] = true
	}
	return m
}

// buildReceiptFromFinalReply turns an agent's natural final response into a
// canonical receipt document: normalized links, safe summary prose, auto-extracted
// deliverables, and an empty reply slot.
func buildReceiptFromFinalReply(taskDir, wsRoot string, cfg settings.Config, meta *workspace.Meta, rawFinal, status string) []byte {
	if meta == nil {
		meta = &workspace.Meta{}
	}
	body := strings.TrimSpace(strings.ReplaceAll(rawFinal, "\r\n", "\n"))
	if strings.HasPrefix(body, "---\n") {
		fm, stripped := workspace.ReadDocument(body)
		if explicit := strings.TrimSpace(fm["status"]); status == "" && workspace.IsAcceptedReceiptStatus(explicit) {
			status = explicit
		}
		body = strings.TrimSpace(stripped)
	}
	if shouldAutoArchiveSubtask(*meta) {
		status = "closed"
	}
	if !workspace.IsAcceptedReceiptStatus(status) {
		status = "needs-you"
	}
	projectDir := resolveProjectDisplayDir(wsRoot, cfg, meta.Project)
	body = normalizeReceiptLinks(body, taskDir, wsRoot, projectDir, cfg.ExternalLinkPrefix)
	body = unwrapLeadingConclusionHeading(body)
	body = sanitizeAgentReplyHeadings(body)

	summaryBody, explicitArtifacts := detachArtifactsSection(body, taskDir, wsRoot)
	roundStart := parseRoundStartTime(meta.RoundStarted)
	artifacts := collectRoundArtifacts(explicitArtifacts, summaryBody, taskDir, wsRoot, meta, roundStart)

	lang := cfg.Language
	var out strings.Builder
	out.WriteString("---\nstatus: " + status + "\n---\n")
	out.WriteString("## " + i18n.T(lang, "receipt.heading.conclusion") + "\n\n")
	out.WriteString(strings.TrimSpace(summaryBody) + "\n")
	if len(artifacts) > 0 {
		out.WriteString("\n## " + i18n.T(lang, "receipt.heading.artifacts") + "\n\n")
		out.WriteString(renderMergedArtifacts(artifacts, nil, lang) + "\n")
	}
	out.WriteString("\n## " + i18n.T(lang, "receipt.heading.reply") + "\n")
	return []byte(out.String())
}

func unwrapLeadingConclusionHeading(body string) string {
	lines := strings.Split(body, "\n")
	if len(lines) == 0 {
		return body
	}
	if handoffConclusion.MatchString(strings.TrimSpace(lines[0])) {
		return strings.TrimSpace(strings.Join(lines[1:], "\n"))
	}
	return body
}

// sanitizeAgentReplyHeadings prevents agent prose from forging an Inbox user
// reply slot: trailing empty reply headings are stripped, while in-body reply
// headings followed by content are neutralized with a blockquote prefix.
func sanitizeAgentReplyHeadings(body string) string {
	lines := strings.Split(body, "\n")
	inFence := false
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || !extractReplyHdrSet[trimmed] {
			continue
		}
		rest := strings.TrimSpace(strings.Join(lines[i+1:], "\n"))
		if rest == "" {
			return strings.TrimSpace(strings.Join(lines[:i], "\n"))
		}
		lines[i] = "> " + lines[i]
	}
	return strings.Join(lines, "\n")
}

func detachArtifactsSection(body, taskDir, wsRoot string) (string, []artifactEntry) {
	sec := findArtifactsSection(body)
	if !sec.found {
		return body, nil
	}
	rawEntries := parseArtifactEntries(sec.bodyString)
	kept := make([]artifactEntry, 0, len(rawEntries))
	for _, entry := range rawEntries {
		if len(entry.links) > 0 && hasLiveArtifactLink(entry.links, taskDir, wsRoot) {
			kept = append(kept, entry)
		}
	}
	before := strings.TrimRight(body[:sec.start], "\n")
	after := strings.TrimLeft(body[sec.end:], "\n")
	switch {
	case before == "":
		return after, kept
	case after == "":
		return before, kept
	default:
		return before + "\n\n" + after, kept
	}
}

func collectRoundArtifacts(explicit []artifactEntry, summaryBody, taskDir, wsRoot string, meta *workspace.Meta, roundStart time.Time) []artifactEntry {
	scope := newSessionArtifactScope(taskDir, wsRoot, meta, roundStart)
	seen := map[string]struct{}{}
	out := make([]artifactEntry, 0, len(explicit)+len(meta.Artifacts)+4)
	addEntry := func(entry artifactEntry) {
		if len(entry.links) == 0 || allArtifactTargetsSeen(entry.links, seen) {
			return
		}
		out = append(out, entry)
		for _, l := range entry.links {
			seen[normalizeArtifactTarget(l)] = struct{}{}
		}
	}
	for _, entry := range explicit {
		if scope.allowEntry(entry) {
			addEntry(entry)
		}
	}
	for _, entry := range extractBodyArtifactEntries(summaryBody, taskDir, wsRoot) {
		if scope.allowEntry(entry) {
			addEntry(entry)
		}
	}
	for _, rel := range meta.Artifacts {
		target := "/" + encodeMarkdownLinkPath(rel)
		addEntry(artifactEntry{
			text:  "- [" + filepath.Base(rel) + "](" + target + ")",
			links: []string{target},
		})
	}
	for _, entry := range scanRoundDiskArtifacts(wsRoot, meta.Project, roundStart) {
		scope.bindEntryLinks(entry)
		addEntry(entry)
	}
	out, _ = sortArtifactEntriesNewestFirst(out, taskDir, wsRoot)
	return out
}

func extractBodyArtifactEntries(body, taskDir, wsRoot string) []artifactEntry {
	var out []artifactEntry
	seen := map[string]struct{}{}
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		prose := stripInlineCodeSpans(line)
		for _, m := range normMDLinkRE.FindAllStringSubmatch(prose, -1) {
			if strings.HasPrefix(m[1], "!") {
				continue
			}
			label := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(m[1], "["), "]("))
			target := strings.Trim(strings.TrimSpace(m[2]), "<>")
			if !isDeliverableTarget(target, taskDir, wsRoot) {
				continue
			}
			key := normalizeArtifactTarget(target)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			if label == "" {
				label = defaultArtifactLabel(target)
			}
			out = append(out, artifactEntry{text: "- [" + label + "](" + target + ")", links: []string{target}})
		}
		for _, rawURL := range bareURLRE.FindAllString(prose, -1) {
			cleaned := strings.TrimRight(rawURL, ".,;:!?）)」』'\"")
			key := normalizeArtifactTarget(cleaned)
			if cleaned == "" || !isDeliverableTarget(cleaned, taskDir, wsRoot) {
				continue
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, artifactEntry{text: "- [" + defaultArtifactLabel(cleaned) + "](" + cleaned + ")", links: []string{cleaned}})
		}
	}
	return out
}

func isDeliverableTarget(target, taskDir, wsRoot string) bool {
	if target == "" || strings.HasPrefix(target, "#") {
		return false
	}
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return true
	}
	if strings.HasPrefix(lower, "mailto:") {
		return false
	}
	localPath, ok := resolveArtifactLocalPath(target, taskDir, wsRoot)
	if !ok {
		return false
	}
	if isTaskRuntimeOrInputFile(localPath, taskDir) {
		return false
	}
	info, err := os.Stat(localPath)
	if err != nil || info.IsDir() {
		return false
	}
	if wsRoot != "" && isPathInsideDir(localPath, wsRoot) {
		return isWorkspaceDeliverablePath(localPath, wsRoot)
	}
	return !isExternalRepoSourceFile(localPath, wsRoot)
}

func isWorkspaceDeliverablePath(localPath, wsRoot string) bool {
	rel, err := filepath.Rel(filepath.Clean(wsRoot), filepath.Clean(localPath))
	if err != nil {
		return false
	}
	slash := filepath.ToSlash(rel)
	if strings.HasPrefix(slash, "projects/_ideas/") && slash != "projects/_ideas/README.md" {
		return true
	}
	if strings.HasPrefix(slash, "projects/") {
		parts := strings.Split(slash, "/")
		return len(parts) >= 4 && parts[2] == "artifacts"
	}
	return false
}

func isTaskRuntimeOrInputFile(localPath, taskDir string) bool {
	if taskDir == "" {
		return false
	}
	clean := filepath.Clean(localPath)
	cleanTask := filepath.Clean(taskDir)
	if !isPathInsideDir(clean, cleanTask) {
		return false
	}
	if isPathInsideDir(clean, filepath.Join(cleanTask, ".run")) || isPathInsideDir(clean, filepath.Join(cleanTask, "attachments")) {
		return true
	}
	if filepath.Dir(clean) == cleanTask {
		switch filepath.Base(clean) {
		case "receipt.md", "result.md", "request.md", "ask.md", "replies.md", "reply.md":
			return true
		}
	}
	return false
}

func stripInlineCodeSpans(line string) string {
	if !strings.ContainsRune(line, '`') {
		return line
	}
	var out strings.Builder
	i := 0
	for i < len(line) {
		tick := strings.IndexByte(line[i:], '`')
		if tick < 0 {
			out.WriteString(line[i:])
			break
		}
		out.WriteString(line[i : i+tick])
		start := i + tick
		ticks := 0
		for start+ticks < len(line) && line[start+ticks] == '`' {
			ticks++
		}
		delim := line[start : start+ticks]
		closeRel := strings.Index(line[start+ticks:], delim)
		if closeRel < 0 {
			out.WriteString(line[start:])
			break
		}
		i = start + ticks + closeRel + ticks
	}
	return out.String()
}

func defaultArtifactLabel(target string) string {
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if u, err := url.Parse(target); err == nil && u.Host != "" {
			trimmedPath := strings.Trim(u.Path, "/")
			if trimmedPath == "" {
				return u.Host
			}
			return u.Host + "/" + trimmedPath
		}
		return target
	}
	pathPart, _ := splitLinkFragment(target)
	base := filepath.Base(unescapeArtifactPath(pathPart))
	if base != "" && base != "." && base != "/" {
		return base
	}
	return target
}

func parseRoundStartTime(raw string) time.Time {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}
	}
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return ts
	}
	if ts, ok := workspace.ParseTimestamp(s); ok {
		return ts
	}
	return time.Time{}
}
