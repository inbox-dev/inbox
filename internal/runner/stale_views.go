package runner

import (
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/inbox-dev/inbox/internal/i18n"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var (
	staleReceiptTaskPathRE = regexp.MustCompile(`(?:\(/\.inbox/tasks/|\b\.inbox/tasks/|\(/tasks/|\btasks/)([a-z0-9]+(?:-[a-z0-9]+)*)/\.run/`)
	staleReceiptSessionRE  = regexp.MustCompile("(?m)^(?:" + joinRegexAlts(i18n.AllValues("receipt.session.id_label")) + ")[:：]\\s*`([^`\\s]+)`")
)

// reconcileStaleViewFiles recovers replies saved into orphaned regular files
// inside status view directories (for example, when an editor saves an already
// open tab after background naming or a status transition replaced its symlink)
// and removes those orphaned receipt copies so views stay clean.
func (s *Service) reconcileStaleViewFiles(cfg settings.Config, tasks []workspace.Task) {
	s.reconcileStaleViewFilesWithStamps(cfg, tasks, nil)
}

func (s *Service) reconcileStaleViewFilesWithStamps(cfg settings.Config, tasks []workspace.Task, stamps []workspace.TaskStamp) bool {
	if len(tasks) == 0 {
		return false
	}
	var activeInfos, closedInfos []os.FileInfo
	loadedActive, loadedClosed := false, false
	isLiveReceipt := func(info os.FileInfo) bool {
		if !loadedActive {
			loadedActive = true
			activeInfos = collectReceiptInfos(tasks, stamps, false)
		}
		if isLiveReceiptHardlink(info, activeInfos) {
			return true
		}
		if !loadedClosed {
			loadedClosed = true
			closedInfos = collectReceiptInfos(tasks, stamps, true)
		}
		return isLiveReceiptHardlink(info, closedInfos)
	}
	changed := false
	for _, group := range workspace.AllViewDirs() {
		dir := filepath.Join(s.paths.Root, group)
		dirInfo, err := os.Lstat(dir)
		if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasSuffix(name, ".md") {
				continue
			}
			path := filepath.Join(dir, name)
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || isLiveReceipt(info) || info.Size() > 8<<20 {
				continue
			}
			if s.handleStaleViewFile(cfg, path, name, tasks) {
				changed = true
			}
		}
	}
	return changed
}

func collectReceiptInfos(tasks []workspace.Task, stamps []workspace.TaskStamp, wantClosed bool) []os.FileInfo {
	var out []os.FileInfo
	for i := range tasks {
		t := &tasks[i]
		if (t.Status == "closed") != wantClosed {
			continue
		}
		if i < len(stamps) && stamps[i].ReceiptInfo != nil {
			out = append(out, stamps[i].ReceiptInfo)
			continue
		}
		if ri, err := os.Stat(filepath.Join(t.Path, "receipt.md")); err == nil {
			out = append(out, ri)
		}
	}
	return out
}

func (s *Service) handleStaleViewFile(cfg settings.Config, path, name string, tasks []workspace.Task) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	text := string(data)
	if !looksLikeReceiptDocument(text) {
		return false
	}
	stem := strings.TrimSuffix(name, ".md")
	task, ok, ambiguous := resolveStaleViewTask(stem, text, tasks)
	if ambiguous {
		slog.Warn("skipping ambiguous stale view file", "path", path)
		return false
	}
	if !ok || !quiet(path, cfg.QuietSeconds) {
		return false
	}
	recovered, err := s.recoverStaleViewReply(path, text, task)
	if err != nil {
		slog.Error("failed to recover reply from stale view file; keeping file", "path", path, "task", task.ID, "error", err)
		return false
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		slog.Warn("failed to remove stale view file", "path", path, "task", task.ID, "error", err)
		return false
	}
	if recovered {
		slog.Warn("recovered reply from stale view file", "path", path, "task", task.ID)
	} else {
		slog.Info("removed stale view file", "path", path, "task", task.ID)
	}
	return true
}

func isLiveReceiptHardlink(info os.FileInfo, receiptInfos []os.FileInfo) bool {
	for _, ri := range receiptInfos {
		if os.SameFile(info, ri) {
			return true
		}
	}
	return false
}

func (s *Service) recoverStaleViewReply(path, text string, task workspace.Task) (bool, error) {
	_, rawAnswer := workspace.SplitAnswer(text)
	answer := cleanAnswer(rawAnswer)
	if answer == "" {
		return false, nil
	}
	meta, err := workspace.ReadMeta(task.Path)
	if err != nil {
		return false, err
	}
	var currentAnswer string
	if receiptData, readErr := os.ReadFile(filepath.Join(task.Path, "receipt.md")); readErr == nil {
		_, currentRaw := workspace.SplitAnswer(string(receiptData))
		currentAnswer = cleanAnswer(currentRaw)
	}
	if answer == meta.LastAnswer || (currentAnswer != "" && answer == currentAnswer) {
		return false, nil
	}
	rewritten, copiedSources, err := copyAttachmentsWithCleanup(s.paths.Root, path, task.Path, answer)
	if err != nil {
		return false, err
	}
	if rewritten == meta.LastAnswer || (currentAnswer != "" && rewritten == currentAnswer) {
		return false, nil
	}
	if err := workspace.QueueReply(task.Path, rewritten); err != nil {
		return false, err
	}
	cleanupAttachments(copiedSources)
	return true, nil
}

func looksLikeReceiptDocument(text string) bool {
	fields, _ := workspace.ReadDocument(text)
	if !workspace.IsValidStatus(fields["status"]) {
		return false
	}
	head, _ := workspace.SplitAnswer(text)
	return len(head) < len(text) || workspace.HasSessionSection(text)
}

func resolveStaleViewTask(stem, text string, tasks []workspace.Task) (task workspace.Task, ok bool, ambiguous bool) {
	var candidates []workspace.Task
	for _, candidate := range tasks {
		if staleViewMatchesName(stem, candidate) {
			candidates = append(candidates, candidate)
		}
	}
	if len(candidates) == 0 {
		return workspace.Task{}, false, false
	}
	hintIDs := staleReceiptTaskIDs(text)
	if len(candidates) == 1 {
		if len(hintIDs) > 0 {
			for _, id := range hintIDs {
				if id != candidates[0].ID {
					return workspace.Task{}, false, false
				}
			}
		}
		return candidates[0], true, false
	}
	if len(hintIDs) == 1 {
		for _, candidate := range candidates {
			if candidate.ID == hintIDs[0] {
				return candidate, true, false
			}
		}
	}
	if sessionID := staleReceiptSessionID(text); sessionID != "" {
		var matched []workspace.Task
		for _, candidate := range candidates {
			if candidate.Meta.SessionID == sessionID {
				matched = append(matched, candidate)
			}
		}
		if len(matched) == 1 {
			return matched[0], true, false
		}
	}
	return workspace.Task{}, false, true
}

func staleViewMatchesName(stem string, task workspace.Task) bool {
	stem = strings.TrimPrefix(stem, "error-")
	if stem == task.ID {
		return true
	}
	if workspace.SafeID(task.Meta.Title) {
		if stem == task.Meta.Title || stem == task.Meta.Title+"-"+task.ID {
			return true
		}
	}
	return false
}

func staleReceiptTaskIDs(text string) []string {
	matches := staleReceiptTaskPathRE.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var ids []string
	for _, match := range matches {
		id := match[1]
		if workspace.SafeID(id) && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

func staleReceiptSessionID(text string) string {
	match := staleReceiptSessionRE.FindStringSubmatch(text)
	if len(match) < 2 {
		return ""
	}
	return strings.TrimSpace(match[1])
}
