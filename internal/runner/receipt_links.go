package runner

import (
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/workspace"
)

var (
	normMDLinkRE  = regexp.MustCompile(`(!?\[[^\]\n]*\]\()(<[^>\n]+>|[^\s)\n]+)(\))`)
	uriSchemeRE   = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)
	lineColFragRE = regexp.MustCompile(`^(.*?)((?:#L\d+(?:-L?\d+)?)|(?::[1-9]\d*(?::[1-9]\d*)?))$`)
)

// normalizeReceiptLinks rewrites local file references in Markdown prose into
// workspace-root-relative paths ("/...") for workspace files and the configured
// external link prefix (when set) for local files outside the workspace.
func normalizeReceiptLinks(markdown, taskDir, wsRoot, projectDir, externalPrefix string) string {
	if strings.TrimSpace(markdown) == "" {
		return markdown
	}
	norm := strings.ReplaceAll(markdown, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	inFence := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || !strings.Contains(line, "](") {
			continue
		}
		lines[i] = rewriteLineLinksOutsideCode(line, taskDir, wsRoot, projectDir, externalPrefix)
	}
	return strings.Join(lines, "\n")
}

func rewriteLineLinksOutsideCode(line, taskDir, wsRoot, projectDir, externalPrefix string) string {
	var out strings.Builder
	i := 0
	for i < len(line) {
		tick := strings.IndexByte(line[i:], '`')
		if tick < 0 {
			out.WriteString(rewriteMarkdownLinks(line[i:], taskDir, wsRoot, projectDir, externalPrefix))
			break
		}
		out.WriteString(rewriteMarkdownLinks(line[i:i+tick], taskDir, wsRoot, projectDir, externalPrefix))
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
		end := start + ticks + closeRel + ticks
		out.WriteString(line[start:end])
		i = end
	}
	return out.String()
}

func rewriteMarkdownLinks(segment, taskDir, wsRoot, projectDir, externalPrefix string) string {
	var out strings.Builder
	i := 0
	for i < len(segment) {
		openIdx := strings.Index(segment[i:], "](")
		if openIdx < 0 {
			out.WriteString(segment[i:])
			break
		}
		sep := i + openIdx
		targetStart := sep + 2
		rawTarget, closeIdx, ok := scanMarkdownLinkTarget(segment, targetStart)
		if !ok {
			out.WriteString(segment[i:targetStart])
			i = targetStart
			continue
		}
		target := rawTarget
		if strings.HasPrefix(target, "<") && strings.HasSuffix(target, ">") {
			target = target[1 : len(target)-1]
		}
		rewritten, changed := normalizeLinkTarget(target, taskDir, wsRoot, projectDir, externalPrefix)
		out.WriteString(segment[i:targetStart])
		if changed {
			out.WriteString(rewritten)
		} else {
			out.WriteString(rawTarget)
		}
		out.WriteByte(')')
		i = closeIdx + 1
	}
	return out.String()
}

func scanMarkdownLinkTarget(s string, start int) (string, int, bool) {
	if start >= len(s) {
		return "", 0, false
	}
	if s[start] == '<' {
		endAngle := strings.IndexByte(s[start+1:], '>')
		if endAngle < 0 {
			return "", 0, false
		}
		closeParen := start + 1 + endAngle + 1
		if closeParen >= len(s) || s[closeParen] != ')' {
			return "", 0, false
		}
		return s[start:closeParen], closeParen, true
	}
	depth := 0
	for idx := start; idx < len(s); idx++ {
		switch s[idx] {
		case '(':
			depth++
		case ')':
			if depth == 0 {
				return s[start:idx], idx, true
			}
			depth--
		case '\n':
			return "", 0, false
		}
	}
	return "", 0, false
}

func normalizeLinkTarget(rawTarget, taskDir, wsRoot, projectDir, externalPrefix string) (string, bool) {
	target := strings.TrimSpace(rawTarget)
	if target == "" || strings.HasPrefix(target, "#") {
		return "", false
	}
	lower := strings.ToLower(target)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
		return "", false
	}
	pathPart, frag := splitLinkFragment(target)
	absPath, ok := resolveLocalLinkPath(pathPart, taskDir, wsRoot, projectDir)
	if !ok {
		return "", false
	}
	// Map temporary next-receipt.md links to canonical receipt.md.
	if taskDir != "" && filepath.Clean(absPath) == filepath.Clean(filepath.Join(taskDir, ".run", "next-receipt.md")) {
		absPath = filepath.Join(taskDir, "receipt.md")
	}
	if wsRoot != "" && isPathInsideDir(absPath, wsRoot) {
		rel, err := filepath.Rel(filepath.Clean(wsRoot), filepath.Clean(absPath))
		if err != nil {
			return "", false
		}
		normalized := "/" + encodeMarkdownLinkPath(filepath.ToSlash(rel)) + frag
		return normalized, normalized != rawTarget
	}
	prefix := strings.TrimRight(strings.TrimSpace(externalPrefix), "/")
	if prefix == "" {
		return "", false
	}
	encoded := encodeMarkdownLinkPath(filepath.ToSlash(filepath.Clean(absPath)))
	normalized := prefix + "/" + strings.TrimPrefix(encoded, "/") + frag
	return normalized, normalized != rawTarget
}

func splitLinkFragment(target string) (string, string) {
	if idx := strings.IndexByte(target, '#'); idx >= 0 {
		return target[:idx], target[idx:]
	}
	if m := lineColFragRE.FindStringSubmatch(target); len(m) == 3 && !strings.HasPrefix(strings.ToLower(target), "file://") {
		return m[1], m[2]
	}
	return target, ""
}

func resolveLocalLinkPath(pathPart, taskDir, wsRoot, projectDir string) (string, bool) {
	lower := strings.ToLower(pathPart)
	if strings.HasPrefix(lower, "file://") {
		if u, err := url.Parse(pathPart); err == nil && u.Path != "" {
			return unescapeArtifactPath(u.Path), true
		}
		raw := strings.TrimPrefix(pathPart[len("file://"):], "localhost")
		if raw == "" {
			return "", false
		}
		return unescapeArtifactPath(raw), true
	}
	if uriSchemeRE.MatchString(pathPart) {
		// Preserve non-file custom URI schemes (e.g. already-normalized editor links)
		// unless they point inside the workspace via a "<scheme>://file/..." URI.
		u, err := url.Parse(pathPart)
		if err == nil && strings.EqualFold(u.Host, "file") && u.Path != "" {
			candidate := unescapeArtifactPath(u.Path)
			if wsRoot != "" && isPathInsideDir(candidate, wsRoot) {
				return candidate, true
			}
		}
		return "", false
	}
	unescaped := unescapeArtifactPath(pathPart)
	if strings.HasPrefix(pathPart, "/") {
		if wsRoot != "" {
			wsCandidate := filepath.Join(wsRoot, filepath.FromSlash(strings.TrimPrefix(unescaped, "/")))
			if _, err := os.Stat(wsCandidate); err == nil {
				return wsCandidate, true
			}
			if isPathInsideDir(unescaped, wsRoot) {
				return unescaped, true
			}
		}
		if _, err := os.Stat(unescaped); err == nil {
			return unescaped, true
		}
		return "", false
	}
	if taskDir != "" {
		candidate := filepath.Join(taskDir, filepath.FromSlash(unescaped))
		if _, err := os.Stat(candidate); err == nil || strings.HasPrefix(pathPart, "../") {
			return filepath.Clean(candidate), true
		}
	}
	if projectDir != "" {
		candidate := filepath.Join(projectDir, filepath.FromSlash(unescaped))
		if _, err := os.Stat(candidate); err == nil {
			return filepath.Clean(candidate), true
		}
	}
	return "", false
}

func isPathInsideDir(target, dir string) bool {
	cleanTarget := filepath.Clean(target)
	cleanDir := filepath.Clean(dir)
	if cleanTarget == cleanDir {
		return true
	}
	return strings.HasPrefix(cleanTarget, cleanDir+string(filepath.Separator))
}

func encodeMarkdownLinkPath(slashPath string) string {
	var b strings.Builder
	b.Grow(len(slashPath))
	for i := 0; i < len(slashPath); i++ {
		switch slashPath[i] {
		case ' ':
			b.WriteString("%20")
		case '(':
			b.WriteString("%28")
		case ')':
			b.WriteString("%29")
		case '[':
			b.WriteString("%5B")
		case ']':
			b.WriteString("%5D")
		case '%':
			b.WriteString("%25")
		case '#':
			b.WriteString("%23")
		case '?':
			b.WriteString("%3F")
		default:
			b.WriteByte(slashPath[i])
		}
	}
	return b.String()
}

func scanRoundDiskArtifacts(taskDir, wsRoot, project string, roundStart time.Time) []artifactEntry {
	if roundStart.IsZero() || wsRoot == "" {
		return nil
	}
	cutoff := roundStart.Add(-diskScanMtimeSlack)
	dirs := []string{filepath.Join(taskDir, "scratch")}
	projKey := activeProjectKey(project)
	if projKey != "" && projKey != workspace.DefaultProjectDir {
		dirs = append(dirs, filepath.Join(wsRoot, "projects", projKey, "artifacts"))
	}
	type diskHit struct {
		path    string
		modTime time.Time
	}
	var hits []diskHit
	for _, root := range dirs {
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if p != root && strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") {
				return nil
			}
			info, statErr := d.Info()
			if statErr == nil && !info.ModTime().Before(cutoff) {
				hits = append(hits, diskHit{path: p, modTime: info.ModTime()})
			}
			return nil
		})
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].modTime.Equal(hits[j].modTime) {
			return hits[i].path < hits[j].path
		}
		return hits[i].modTime.After(hits[j].modTime)
	})
	if len(hits) > maxDiskScannedArtifacts {
		hits = hits[:maxDiskScannedArtifacts]
	}
	out := make([]artifactEntry, 0, len(hits))
	for _, h := range hits {
		rel, err := filepath.Rel(filepath.Clean(wsRoot), filepath.Clean(h.path))
		if err != nil {
			continue
		}
		target := "/" + encodeMarkdownLinkPath(filepath.ToSlash(rel))
		out = append(out, artifactEntry{
			text:  "- [" + filepath.Base(h.path) + "](" + target + ")",
			links: []string{target},
		})
	}
	return out
}
