package runner

import (
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

func syncReceiptMetaFields(meta *workspace.Meta, cfg settings.Config) {
	meta.ReceiptEngine, meta.ReceiptModel, meta.ReceiptEffort = receiptModelFields(cfg, *meta)
	meta.ReceiptProject = activeProjectKey(meta.Project)
}

func applyResolvedNaming(paths workspace.Paths, taskPath string, cfg settings.Config, meta *workspace.Meta, chosen classification) error {
	if meta.Naming.Slug {
		meta.Title = chosen.Slug
	}
	projectUpdated := false
	if meta.Naming.Project && strings.TrimSpace(meta.Project) == "" {
		meta.Project = chosen.Project
		projectUpdated = true
	}
	if meta.Naming.MatchIdeas && meta.Round == 0 {
		meta.MatchedIdeas = applyMatchedIdeas(paths, chosen.MatchedIdeas)
	}
	if meta.Round == 0 && meta.Schedule == "" && !meta.IsSubtask() {
		meta.MatchedPins = applyMatchedPins(paths, meta.Project, chosen.MatchedPins)
	}
	meta.Naming = nil
	if projectUpdated {
		meta.ReceiptProject = activeProjectKey(meta.Project)
	}
	if err := workspace.WriteMeta(taskPath, *meta); err != nil {
		return err
	}
	if projectUpdated {
		_ = refreshSessionReceipt(taskPath, cfg, *meta)
	}
	return nil
}

func (s *Service) syncTaskFrontmatter(cfg settings.Config, t workspace.Task, taskPath string, meta *workspace.Meta, receiptText string, active *process) (bool, error) {
	if handled, err := s.syncTaskModel(cfg, t, taskPath, meta, receiptText, active); err != nil || handled {
		return handled, err
	}
	return s.syncTaskProject(cfg, t, taskPath, meta, receiptText, active)
}

func resolveUserProjectInput(cfg settings.Config, raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" || strings.EqualFold(p, workspace.DefaultProjectDir) || strings.EqualFold(p, "none") {
		return ""
	}
	if cfg.Projects[p] != "" {
		return p
	}
	compact := strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(p))
	var match string
	for _, name := range sortedProjectNames(cfg.Projects) {
		if strings.EqualFold(name, p) {
			return name
		}
		if strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(name)) == compact {
			if match != "" {
				return p
			}
			match = name
		}
	}
	if match != "" {
		return match
	}
	return p
}

func (s *Service) syncTaskProject(cfg settings.Config, t workspace.Task, taskPath string, meta *workspace.Meta, receiptText string, active *process) (bool, error) {
	fm, _ := workspace.ReadDocument(receiptText)
	rawProject, hasProject := fm["project"]
	if !hasProject {
		return false, nil
	}
	fmProject := strings.TrimSpace(rawProject)
	if fmProject == "" || strings.EqualFold(fmProject, "auto") {
		return false, nil
	}
	curKey := activeProjectKey(meta.Project)
	refProject := meta.ReceiptProject
	if refProject == "" {
		refProject = curKey
	}
	if fmProject == refProject {
		return false, nil
	}
	receiptPath := filepath.Join(taskPath, "receipt.md")
	if !quiet(receiptPath, cfg.QuietSeconds) {
		return false, nil
	}
	target := resolveUserProjectInput(cfg, fmProject)
	if _, err := resolveProjectDir(s.paths.Root, cfg, target); err != nil {
		if active != nil {
			s.interrupt(t.ID)
		}
		return true, s.setStatus(taskPath, cfg, "needs-you", i18n.Tf(cfg.Language, "runner.project.invalid", err.Error()))
	}
	newKey := activeProjectKey(target)
	meta.Project = target
	meta.ReceiptProject = newKey
	if meta.Naming != nil {
		meta.Naming.Project = false
		if !meta.Naming.Slug && !meta.Naming.MatchIdeas {
			meta.Naming = nil
		}
	}
	if newKey == curKey {
		if err := workspace.WriteMeta(taskPath, *meta); err != nil {
			return false, err
		}
		if err := refreshSessionReceipt(taskPath, cfg, *meta); err != nil {
			return false, err
		}
		return false, nil
	}
	if active != nil {
		if meta.Schedule == "" && !meta.IsSubtask() {
			meta.MatchedPins = reconcilePinsForProjectSwitch(s.paths, meta.MatchedPins, target)
		}
		if active.state != nil && active.state.answer != "" {
			if meta.Pending == "" {
				meta.Pending = active.state.answer
			}
		} else {
			meta.Queued = true
		}
		meta.ResetSession()
		if err := workspace.WriteMeta(taskPath, *meta); err != nil {
			return false, err
		}
		s.interrupt(t.ID)
		slog.Info("task project switched during run", "task", t.ID, "project", newKey)
		return true, s.setStatus(taskPath, cfg, "running", i18n.Tf(cfg.Language, "runner.project.switched", newKey))
	}
	if meta.Schedule == "" && !meta.IsSubtask() {
		meta.MatchedPins = reconcilePinsForProjectSwitch(s.paths, meta.MatchedPins, target)
	}
	if err := workspace.WriteMeta(taskPath, *meta); err != nil {
		return false, err
	}
	if err := refreshSessionReceipt(taskPath, cfg, *meta); err != nil {
		return false, err
	}
	slog.Info("task project updated", "task", t.ID, "project", newKey)
	return false, nil
}
