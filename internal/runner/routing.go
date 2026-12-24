package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/executor"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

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

func classifierSupported(cfg settings.Config) bool {
	adapter, ok := executors.Get(cfg.DefaultExecutor)
	if !ok {
		return false
	}
	_, ok = adapter.(executor.Classifier)
	return ok
}

func hasPreStartMemory(paths workspace.Paths, cfg settings.Config, rawProject, body string) bool {
	if workspace.HasActiveIdeas(paths) {
		return true
	}
	known := strings.TrimSpace(rawProject)
	if isAutoProject(cfg, known) {
		known = matchDeterministicProject(paths.Root, cfg, body)
	}
	return workspace.HasSemanticPins(paths, known)
}

func planIntakeNaming(workspaceRoot string, cfg settings.Config, fm map[string]string, body, source, title, explicitSlug, parent string, compose, hasIdeas bool) (string, string, *workspace.PendingNaming) {
	clean := workspace.Document(fm, strings.TrimSpace(body)+"\n")
	needSlug := explicitSlug == "" && (compose || isAnonymousQueueTitle(title) || workspace.NewID(title) == "task")
	needProject := isAutoProject(cfg, fm["project"]) && len(cfg.Projects) > 0 && parent == ""
	needIdeas := parent == "" && hasIdeas
	if needProject {
		if matched := matchDeterministicProject(workspaceRoot, cfg, body); matched != "" {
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
	if matched := matchDeterministicProject(s.paths.Root, cfg, body); matched != "" {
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
	if meta.Round == 0 && meta.Schedule == "" && !meta.IsSubtask() && len(meta.MatchedPins) == 0 && strings.TrimSpace(meta.Project) != "" {
		if pins := applyMatchedPins(s.paths, meta.Project, nil); len(pins) > 0 {
			meta.MatchedPins = pins
			_ = workspace.WriteMeta(taskPath, meta)
		}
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
	if meta.Round == 0 && meta.Schedule == "" && !meta.IsSubtask() && len(meta.MatchedPins) == 0 && strings.TrimSpace(meta.Project) != "" {
		meta.MatchedPins = applyMatchedPins(s.paths, meta.Project, nil)
	}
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
