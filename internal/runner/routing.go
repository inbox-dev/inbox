package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var genericProjectTokens = map[string]bool{
	"home": true, "default": true, "general": true, "root": true,
	"app": true, "src": true, "code": true, "work": true,
	"docs": true, "test": true, "tmp": true, "temp": true,
}

func activeProjectKey(project string) string {
	p := strings.TrimSpace(project)
	if p == "" || strings.EqualFold(p, workspace.DefaultProjectDir) || strings.EqualFold(p, "none") {
		return workspace.DefaultProjectDir
	}
	return p
}

func resolveProjectDisplayDir(workspaceRoot string, cfg settings.Config, project string) string {
	p := strings.TrimSpace(project)
	if p == "" || strings.EqualFold(p, workspace.DefaultProjectDir) || strings.EqualFold(p, "none") {
		return workspaceRoot
	}
	if dir, ok := cfg.Projects[p]; ok && dir != "" {
		return dir
	}
	if expanded, ok := expandAbsoluteDir(p); ok {
		return expanded
	}
	return ""
}

// resolveProjectDir maps a task's project field to its execution working directory:
// empty / "_general" / "none" -> workspaceRoot; registered project -> cfg.Projects[p];
// absolute or ~/ path -> temporary unregistered directory (archived to _general).
func resolveProjectDir(workspaceRoot string, cfg settings.Config, project string) (string, error) {
	p := strings.TrimSpace(project)
	if p == "" || strings.EqualFold(p, workspace.DefaultProjectDir) || strings.EqualFold(p, "none") {
		return workspaceRoot, nil
	}
	if dir, ok := cfg.Projects[p]; ok && dir != "" {
		return verifyDir(p, dir)
	}
	if expanded, ok := expandAbsoluteDir(p); ok {
		return verifyDir(p, expanded)
	}
	return "", fmt.Errorf("project %q is not configured", p)
}

func expandAbsoluteDir(raw string) (string, bool) {
	if strings.HasPrefix(raw, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			return filepath.Join(home, raw[2:]), true
		}
	}
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw), true
	}
	return "", false
}

func verifyDir(label, dir string) (string, error) {
	st, err := os.Stat(dir)
	if err != nil {
		return "", fmt.Errorf("project %q: %w", label, err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("project %q is not a directory", label)
	}
	return dir, nil
}

// matchDeterministicProject performs L1 zero-latency project routing from task text.
// Returns a project name only when a single registered project matches unambiguously.
func matchDeterministicProject(cfg settings.Config, text string) string {
	if len(cfg.Projects) == 0 || strings.TrimSpace(text) == "" {
		return ""
	}
	if matched := matchProjectByMentionedPath(cfg.Projects, text); matched != "" {
		return matched
	}
	return matchProjectByToken(cfg.Projects, text)
}

func matchProjectByMentionedPath(projects map[string]string, text string) string {
	home, _ := os.UserHomeDir()
	names := sortedProjectNames(projects)
	var hits []string
	for _, name := range names {
		dir := filepath.Clean(projects[name])
		if dir == "" || dir == home {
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

func matchProjectByToken(projects map[string]string, text string) string {
	lower := strings.ToLower(text)
	names := sortedProjectNames(projects)
	var hits []string
	for _, name := range names {
		tokens := candidateTokens(name, projects[name])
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

func candidateTokens(name, dir string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(raw string) {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if len(tok) < 3 || genericProjectTokens[tok] || seen[tok] {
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

func classifierSupported(cfg settings.Config) bool {
	adapter, ok := executors.Get(cfg.DefaultExecutor)
	if !ok {
		return false
	}
	_, ok = adapter.(executor.Classifier)
	return ok
}

func planIntakeNaming(cfg settings.Config, fm map[string]string, body, source, title, explicitSlug, parent string, compose, hasIdeas bool) (string, string, *workspace.PendingNaming) {
	clean := workspace.Document(fm, strings.TrimSpace(body)+"\n")
	needSlug := explicitSlug == "" && (compose || isAnonymousQueueTitle(title) || workspace.NewID(title) == "task")
	needProject := isAutoProject(cfg, fm["project"]) && len(cfg.Projects) > 0 && parent == ""
	needIdeas := parent == "" && hasIdeas
	if needProject {
		if matched := matchDeterministicProject(cfg, body); matched != "" {
			fm["project"] = matched
			clean = workspace.Document(fm, strings.TrimSpace(body)+"\n")
			needProject = false
		}
	}
	if (!needSlug && !needProject && !needIdeas) || !classifierSupported(cfg) {
		return title, clean, nil
	}
	naming := &workspace.PendingNaming{Slug: needSlug, Project: needProject, MatchIdeas: needIdeas, StartedAt: time.Now().Format(time.RFC3339Nano)}
	if needSlug {
		digestSource := source
		if compose {
			digestSource = filepath.Join(filepath.Dir(source), "new.md")
		}
		digest := sha256.Sum256([]byte(digestSource + "\x00" + clean))
		title = "pending-" + hex.EncodeToString(digest[:6])
	}
	return title, clean, naming
}

func (s *Service) resolveIntakeProject(cfg settings.Config, rawProject, parent, body string, naming *workspace.PendingNaming) (string, *workspace.PendingNaming) {
	project := strings.TrimSpace(rawProject)
	if !isAutoProject(cfg, project) {
		return project, naming
	}
	if parent != "" {
		if pmeta, err := workspace.ReadMeta(s.paths.Task(parent)); err == nil {
			return strings.TrimSpace(pmeta.Project), naming
		}
		return "", naming
	}
	if matched := matchDeterministicProject(cfg, body); matched != "" {
		if naming != nil {
			naming.Project = false
			if !naming.Slug && !naming.MatchIdeas {
				naming = nil
			}
		}
		return matched, naming
	}
	return "", naming
}

func (s *Service) dispatchCreatedTask(ctx context.Context, cfg settings.Config, taskPath, parent string, meta workspace.Meta, naming *workspace.PendingNaming) error {
	if naming.BlocksStart() {
		s.kickPreRouteClassification(ctx, cfg, taskPath)
		return nil
	}
	if meta.IsSubtask() && !s.canStartSubtask(cfg) {
		slog.Info("subtask queued for concurrency slot", "task", filepath.Base(taskPath), "parent", parent, "active_subtasks", s.activeSubtaskCount(), "limit", cfg.EffectiveSubtaskMaxConcurrent())
		return nil
	}
	return s.start(ctx, cfg, taskPath, "", false)
}

func (s *Service) kickPreRouteClassification(ctx context.Context, cfg settings.Config, taskPath string) {
	task := workspace.Task{ID: filepath.Base(taskPath), Path: taskPath}
	if err := s.nameTask(ctx, cfg, task); err != nil {
		slog.Warn("pre-route classification start deferred", "task", task.ID, "error", err)
	}
}

func (s *Service) handlePreRouteTimeout(task workspace.Task, meta *workspace.Meta, source, raw string) error {
	if !meta.Naming.BlocksStart() {
		return nil
	}
	failed := classificationFailed(s.paths.State(), source, raw)
	if !failed && !preRouteTimedOut(meta.Naming.StartedAt) {
		return nil
	}
	slog.Warn("pre-route classification unavailable; falling back to workspace root", "task", task.ID, "failed", failed)
	meta.Naming.RouteReleased = true
	return workspace.WriteMeta(task.Path, *meta)
}

func classificationFailed(stateDir, source, raw string) bool {
	path := filepath.Join(stateDir, "intake-classification", classificationKey(source, raw)+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return strings.Contains(string(data), `"error":`)
}

func preRouteTimedOut(startedAt string) bool {
	if preRouteTimeout <= 0 || strings.TrimSpace(startedAt) == "" {
		return false
	}
	ts, ok := workspace.ParseTimestamp(startedAt)
	if !ok {
		return false
	}
	return time.Since(ts) >= preRouteTimeout
}
