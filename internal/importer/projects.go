package importer

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// ProjectCandidate is a local repository or project directory discovered from
// an external tool (Codex, VS Code, Cursor) or a directory scan.
type ProjectCandidate struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Source      string `json:"source"`
	HasAgentsMD bool   `json:"has_agents_md"`
}

// DiscoverOptions controls project discovery and noise filtering.
type DiscoverOptions struct {
	HomeDir       string
	WorkspaceRoot string
	Source        string // "", "auto", "all", "codex", "vscode", "cursor"
	ScanDir       string
	Existing      map[string]string
}

type rawCandidate struct {
	path   string
	source string
}

// DiscoverProjects collects unique, noise-filtered local project directories
// from external tools (read-only) or a directory scan.
func DiscoverProjects(opts DiscoverOptions) []ProjectCandidate {
	home := opts.HomeDir
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	var raw []rawCandidate
	if strings.TrimSpace(opts.ScanDir) != "" {
		raw = scanGitRepos(opts.ScanDir, 2)
	} else {
		src := strings.ToLower(strings.TrimSpace(opts.Source))
		if src == "" || src == "auto" || src == "all" || src == "codex" {
			raw = append(raw, discoverCodexProjects(home)...)
		}
		if src == "" || src == "auto" || src == "all" || src == "vscode" {
			raw = append(raw, discoverEditorProjects(editorStoragePath(home, "Code"), "vscode")...)
		}
		if src == "" || src == "auto" || src == "all" || src == "cursor" {
			raw = append(raw, discoverEditorProjects(editorStoragePath(home, "Cursor"), "cursor")...)
		}
	}
	return filterCandidates(raw, home, opts.WorkspaceRoot, opts.ScanDir, opts.Existing)
}

func filterCandidates(raw []rawCandidate, home, wsRoot, scanDir string, existing map[string]string) []ProjectCandidate {
	canonHome := cleanCanonical(home)
	canonWS := cleanCanonical(wsRoot)
	canonScan := cleanCanonical(scanDir)
	registered := map[string]bool{}
	usedNames := map[string]bool{}
	for name, dir := range existing {
		usedNames[strings.ToLower(name)] = true
		if c := cleanCanonical(dir); c != "" {
			registered[c] = true
		}
	}
	seen := map[string]bool{}
	var out []ProjectCandidate
	for _, item := range raw {
		canon := cleanCanonical(item.path)
		if canon == "" || seen[canon] || registered[canon] {
			continue
		}
		if isNoisyProjectPath(canon, canonHome, canonWS, canonScan) {
			continue
		}
		st, err := os.Stat(canon)
		if err != nil || !st.IsDir() {
			continue
		}
		seen[canon] = true
		name := SuggestProjectName(canon, usedNames)
		usedNames[strings.ToLower(name)] = true
		out = append(out, ProjectCandidate{
			Name:        name,
			Path:        canon,
			Source:      item.source,
			HasAgentsMD: hasAgentsFile(canon),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HasAgentsMD != out[j].HasAgentsMD {
			return out[i].HasAgentsMD
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// SuggestProjectName converts a directory path into a safe, unique project slug.
func SuggestProjectName(dir string, used map[string]bool) string {
	base := slugifyProjectName(filepath.Base(filepath.Clean(dir)))
	if base == "" {
		base = "project"
	}
	if used == nil || !used[strings.ToLower(base)] {
		return base
	}
	for n := 2; ; n++ {
		candidate := base + "-" + strconv.Itoa(n)
		if !used[strings.ToLower(candidate)] {
			return candidate
		}
	}
}

func slugifyProjectName(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func hasAgentsFile(dir string) bool {
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
			return true
		}
	}
	return false
}

func isNoisyProjectPath(canon, canonHome, canonWS, canonScan string) bool {
	if canon == "/" || canon == canonHome || (canonWS != "" && canon == canonWS) {
		return true
	}
	slash := filepath.ToSlash(canon)
	noisy := []string{
		"/.codex/worktrees/",
		"/Documents/Codex/",
		"/.worktrees/",
		"/node_modules/",
		"/.git/",
	}
	for _, marker := range noisy {
		if strings.Contains(slash, marker) {
			return true
		}
	}
	if canonScan != "" && (canon == canonScan || strings.HasPrefix(canon, canonScan+string(filepath.Separator))) {
		return false
	}
	if canonHome != "" && strings.HasPrefix(canon, canonHome+string(filepath.Separator)) {
		return false
	}
	return strings.HasPrefix(slash, "/tmp/") || strings.HasPrefix(slash, "/private/tmp/") || strings.HasPrefix(slash, "/var/")
}

func cleanCanonical(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return filepath.Clean(p)
}
