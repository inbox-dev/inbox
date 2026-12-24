package runner

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/inbox-dev/inbox/internal/settings"
)

var genericProjectTokens = map[string]bool{
	"home": true, "default": true, "general": true, "root": true,
	"app": true, "src": true, "code": true, "work": true,
	"docs": true, "test": true, "tmp": true, "temp": true,
	"users": true,
}

var internalWorkspacePathRE = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_-])(?:\.inbox|attachments|attach|scratch)[/\\][^\s)\]>'"` + "`" + `]*`)

// matchDeterministicProject performs L1 zero-latency project routing from task text.
// Returns a project name only when a single registered project matches unambiguously.
func matchDeterministicProject(workspaceRoot string, cfg settings.Config, text string) string {
	if len(cfg.Projects) == 0 || strings.TrimSpace(text) == "" {
		return ""
	}
	if matched := matchProjectByMentionedPath(workspaceRoot, cfg.Projects, text); matched != "" {
		return matched
	}
	return matchProjectByToken(workspaceRoot, cfg.Projects, stripWorkspaceAndInternalPaths(workspaceRoot, text))
}

func isWorkspaceDir(dir, workspaceRoot string) bool {
	return workspaceRoot != "" && dir == filepath.Clean(workspaceRoot)
}

func stripWorkspaceAndInternalPaths(workspaceRoot, text string) string {
	cleaned := text
	if ws := strings.TrimSpace(workspaceRoot); ws != "" {
		wsClean := filepath.Clean(ws)
		candidates := []string{wsClean}
		if slash := filepath.ToSlash(wsClean); slash != wsClean {
			candidates = append(candidates, slash)
		}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			homeClean := filepath.Clean(home)
			if strings.HasPrefix(wsClean, homeClean+string(filepath.Separator)) {
				tilde := "~" + strings.TrimPrefix(wsClean, homeClean)
				candidates = append(candidates, tilde)
				if tildeSlash := filepath.ToSlash(tilde); tildeSlash != tilde {
					candidates = append(candidates, tildeSlash)
				}
			}
		}
		for _, cand := range candidates {
			cleaned = stripPathPrefixOccurrences(cleaned, cand)
		}
	}
	cleaned = internalWorkspacePathRE.ReplaceAllStringFunc(cleaned, func(m string) string {
		if len(m) > 0 && (m[0] == '(' || m[0] == '[' || m[0] == '<' || m[0] == '\'' || m[0] == '"' || m[0] == '`') {
			return m[:1]
		}
		return " "
	})
	return cleaned
}

func stripPathPrefixOccurrences(text, prefix string) string {
	if prefix == "" || !strings.Contains(text, prefix) {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		idx := strings.Index(text[i:], prefix)
		if idx < 0 {
			b.WriteString(text[i:])
			break
		}
		pos := i + idx
		end := pos + len(prefix)
		if end < len(text) && isASCIIWordRune(rune(text[end])) {
			b.WriteString(text[i:end])
			i = end
			continue
		}
		b.WriteString(text[i:pos])
		if end < len(text) && (text[end] == '/' || text[end] == '\\') {
			end++
		}
		i = end
	}
	return b.String()
}

func isHomeOrRootDir(dir, home string) bool {
	if dir == "" || dir == "." || dir == string(filepath.Separator) || dir == filepath.VolumeName(dir)+string(filepath.Separator) {
		return true
	}
	return home != "" && dir == home
}

func matchProjectByMentionedPath(workspaceRoot string, projects map[string]string, text string) string {
	home, _ := os.UserHomeDir()
	if home != "" {
		home = filepath.Clean(home)
	}
	names := sortedProjectNames(projects)
	var hits []string
	for _, name := range names {
		dir := filepath.Clean(projects[name])
		if isHomeOrRootDir(dir, home) || isWorkspaceDir(dir, workspaceRoot) {
			continue
		}
		if containsPathMention(text, dir) {
			hits = append(hits, name)
			continue
		}
		if home != "" && strings.HasPrefix(dir, home+string(filepath.Separator)) {
			tilde := "~" + strings.TrimPrefix(dir, home)
			if containsPathMention(text, tilde) {
				hits = append(hits, name)
			}
		}
	}
	if len(hits) == 0 {
		return ""
	}
	if len(hits) == 1 {
		return hits[0]
	}
	// If all hits are nested prefixes of one deepest path, pick the deepest.
	deepest := hits[0]
	for _, name := range hits[1:] {
		if len(projects[name]) > len(projects[deepest]) {
			deepest = name
		}
	}
	for _, name := range hits {
		if name == deepest {
			continue
		}
		if !strings.HasPrefix(filepath.Clean(projects[deepest])+string(filepath.Separator), filepath.Clean(projects[name])+string(filepath.Separator)) {
			return ""
		}
	}
	return deepest
}

func containsPathMention(text, candidate string) bool {
	slash := filepath.ToSlash(candidate)
	if strings.Contains(text, candidate) || (slash != candidate && strings.Contains(text, slash)) {
		return true
	}
	return false
}

func matchProjectByToken(workspaceRoot string, projects map[string]string, text string) string {
	home, _ := os.UserHomeDir()
	homeBase := ""
	if home != "" {
		home = filepath.Clean(home)
		homeBase = strings.ToLower(strings.TrimSpace(filepath.Base(home)))
	}
	lower := strings.ToLower(text)
	names := sortedProjectNames(projects)
	var hits []string
	for _, name := range names {
		dir := filepath.Clean(projects[name])
		if isHomeOrRootDir(dir, home) || isWorkspaceDir(dir, workspaceRoot) {
			continue
		}
		tokens := candidateTokens(name, dir, homeBase)
		for _, tok := range tokens {
			if hasWordToken(lower, tok) {
				hits = append(hits, name)
				break
			}
		}
	}
	if len(hits) == 1 {
		return hits[0]
	}
	return ""
}

func candidateTokens(name, dir, homeBase string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if len(tok) < 3 || genericProjectTokens[tok] || (homeBase != "" && tok == homeBase) || seen[tok] {
			return
		}
		seen[tok] = true
		out = append(out, tok)
	}
	addWithCompact := func(raw string) {
		add(raw)
		compact := strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(strings.TrimSpace(raw)))
		if compact != strings.ToLower(strings.TrimSpace(raw)) {
			add(compact)
		}
	}
	addWithCompact(name)
	addWithCompact(filepath.Base(filepath.Clean(dir)))
	return out
}

func hasWordToken(lowerText, token string) bool {
	start := 0
	for {
		idx := strings.Index(lowerText[start:], token)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(token)
		if isTokenBoundary(lowerText, pos, true) && isTokenBoundary(lowerText, end, false) {
			return true
		}
		start = pos + 1
	}
}

func isTokenBoundary(s string, idx int, before bool) bool {
	if before {
		if idx <= 0 {
			return true
		}
		r, _ := utf8.DecodeLastRuneInString(s[:idx])
		return !isASCIIWordRune(r)
	}
	if idx >= len(s) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(s[idx:])
	return !isASCIIWordRune(r)
}

func isASCIIWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_'
}

func sortedProjectNames(projects map[string]string) []string {
	names := make([]string, 0, len(projects))
	for name := range projects {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
