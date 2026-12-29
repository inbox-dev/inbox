package runner

import (
	"context"
	"errors"
	"hash/maphash"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/inbox-dev/inbox/internal/channel"
	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

const (
	closedStatMargin     = 2 * time.Second
	fullViewSyncInterval = 60 * time.Second
)

type pathStamp struct {
	exists bool
	info   os.FileInfo
}

type quiescentClosed struct {
	receiptInfo      os.FileInfo
	metaInfo         os.FileInfo
	runDirInfo       os.FileInfo
	replyInboxPath   string
	replyInbox       pathStamp
	sayPath          string
	sayDir           pathStamp
	subtasksPath     string
	subtasksFile     pathStamp
	subtaskIDs       []string
	retentionDueAt   time.Time
	retentionCleaned bool
}

type tickStateCache struct {
	seed           maphash.Seed
	configKey      string
	closed         map[string]*quiescentClosed
	hasViewSync    bool
	lastViewDigest uint64
	lastFullViews  time.Time
	lastWorkStyle  string
	lastWorkDirs   map[string]pathStamp
}

func (s *Service) cache() *tickStateCache {
	if s.tickCache == nil {
		s.tickCache = &tickStateCache{
			seed:         maphash.MakeSeed(),
			closed:       map[string]*quiescentClosed{},
			lastWorkDirs: map[string]pathStamp{},
		}
	}
	return s.tickCache
}

func (s *Service) resetCacheOnConfigChange(cfg settings.Config) {
	c := s.cache()
	key := s.configSourceHash + "|" + settings.ConfigDigest(cfg)
	if c.configKey == key {
		return
	}
	c.configKey = key
	clear(c.closed)
	c.hasViewSync = false
	if err := syncManagedAgentsMD(s.paths, cfg, false); err != nil {
		slog.Warn("managed AGENTS.md sync failed", "error", err)
	}
}

func statPathStamp(path string) (pathStamp, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return pathStamp{}, nil
	}
	if err != nil {
		return pathStamp{}, err
	}
	return pathStamp{exists: true, info: info}, nil
}

func samePathStamp(a, b pathStamp) bool {
	if a.exists != b.exists {
		return false
	}
	if !a.exists {
		return true
	}
	return a.info.Size() == b.info.Size() && a.info.ModTime().Equal(b.info.ModTime()) && os.SameFile(a.info, b.info)
}

func sameOptionalFileInfo(a, b os.FileInfo) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && os.SameFile(a, b)
}

func pathStampStable(st pathStamp, now time.Time) bool {
	return !st.exists || now.Sub(st.info.ModTime()) >= closedStatMargin
}

func dirHasNoMarkdown(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			return false
		}
	}
	return true
}

func (s *Service) syncInboundAndLoadTasks(ctx context.Context, cfg settings.Config) ([]workspace.Task, []workspace.TaskStamp, error) {
	var tasks []workspace.Task
	var stamps []workspace.TaskStamp
	loadTasks := func() error {
		if tasks != nil {
			return nil
		}
		var listErr error
		tasks, stamps, listErr = workspace.ListWithStamps(s.paths)
		return listErr
	}
	for _, source := range channels.InboundChannels() {
		name := source.ID()
		if name == "apple-notes" {
			name = "phone"
		} // Keep the existing status path.
		var syncErr error
		if aware, ok := source.(channel.TaskAwareInboundChannel); ok {
			if err := loadTasks(); err != nil {
				return nil, nil, err
			}
			syncErr = aware.SyncWithTasks(ctx, s.paths, cfg, tasks)
		} else {
			syncErr = source.Sync(ctx, s.paths, cfg)
		}
		syncBoundary(name, s.paths, syncErr)
	}
	if err := loadTasks(); err != nil {
		return nil, nil, err
	}
	return tasks, stamps, nil
}

func (s *Service) processTasksTick(ctx context.Context, cfg settings.Config, tasks []workspace.Task, stamps []workspace.TaskStamp, lazyIndex func() map[string]*workspace.Task, preloaded map[string]codexRoundMetrics, now time.Time) []bool {
	skippedClosed := make([]bool, len(tasks))
	c := s.cache()
	if len(c.closed) > len(tasks) {
		s.pruneClosedCache(lazyIndex())
	}
	for i := range tasks {
		task := &tasks[i]
		st := stamps[i]
		if s.canSkipClosedTask(task, st, lazyIndex, now) {
			skippedClosed[i] = true
			continue
		}
		if task.Meta.Naming != nil {
			if err := s.nameTask(ctx, cfg, *task); err != nil {
				slog.Warn("background naming deferred", "task", task.ID, "error", err)
			}
		}
		if err := s.publishReadyReceiptWithMetrics(cfg, *task, preloaded); err != nil {
			slog.Warn("receipt handoff deferred", "task", task.ID, "error", err)
		}
		taskMut := workspace.MutationSeq()
		if err := s.task(ctx, cfg, *task); err != nil {
			slog.Error("task tick failed", "task", task.ID, "error", err)
			_ = s.fail(task.Path, cfg, err.Error())
		} else if task.Status == "closed" && workspace.MutationSeq() == taskMut {
			s.recordClosedQuiescence(cfg, task, st, lazyIndex, now)
		}
	}
	return skippedClosed
}

func (s *Service) canSkipClosedTask(task *workspace.Task, st workspace.TaskStamp, lazyIndex func() map[string]*workspace.Task, now time.Time) bool {
	c := s.cache()
	if task.Status != "closed" {
		delete(c.closed, task.ID)
		return false
	}
	if task.Meta.Naming != nil || task.Meta.PID != 0 || task.Meta.Queued || (task.Meta.Keep != nil && task.Meta.Keep.Status == "pending") {
		delete(c.closed, task.ID)
		return false
	}
	s.mu.Lock()
	active := s.active[task.ID] != nil
	s.mu.Unlock()
	if active {
		delete(c.closed, task.ID)
		return false
	}
	entry := c.closed[task.ID]
	if entry == nil || !st.ReceiptStable || !st.MetaStable || !st.RunDirStable {
		return false
	}
	if !sameOptionalFileInfo(entry.receiptInfo, st.ReceiptInfo) || !sameOptionalFileInfo(entry.metaInfo, st.MetaInfo) || !sameOptionalFileInfo(entry.runDirInfo, st.RunDirInfo) {
		return false
	}
	if !entry.retentionCleaned && !entry.retentionDueAt.IsZero() && !now.Before(entry.retentionDueAt) {
		return false
	}
	return closedSubdirsUnchanged(entry, lazyIndex)
}

func closedSubdirsUnchanged(entry *quiescentClosed, lazyIndex func() map[string]*workspace.Task) bool {
	if entry.replyInbox.exists {
		curInbox, err := statPathStamp(entry.replyInboxPath)
		if err != nil || !samePathStamp(entry.replyInbox, curInbox) {
			return false
		}
	}
	if entry.sayDir.exists {
		curSay, err := statPathStamp(entry.sayPath)
		if err != nil || !samePathStamp(entry.sayDir, curSay) {
			return false
		}
	}
	if entry.subtasksFile.exists {
		curSub, err := statPathStamp(entry.subtasksPath)
		if err != nil || !samePathStamp(entry.subtasksFile, curSub) {
			return false
		}
		tasksByID := lazyIndex()
		for _, cid := range entry.subtaskIDs {
			if child, ok := tasksByID[cid]; ok && child.Status != "closed" {
				return false
			}
		}
	}
	return true
}

func (s *Service) recordClosedQuiescence(cfg settings.Config, task *workspace.Task, st workspace.TaskStamp, lazyIndex func() map[string]*workspace.Task, now time.Time) {
	c := s.cache()
	if task.Status != "closed" || st.ReceiptInfo == nil || !st.ReceiptStable || !st.MetaStable || !st.RunDirStable {
		delete(c.closed, task.ID)
		return
	}
	if task.Meta.Naming != nil || task.Meta.PID != 0 || task.Meta.Queued || (task.Meta.Keep != nil && task.Meta.Keep.Status == "pending") {
		delete(c.closed, task.ID)
		return
	}
	s.mu.Lock()
	active := s.active[task.ID] != nil
	s.mu.Unlock()
	if active {
		delete(c.closed, task.ID)
		return
	}
	quietSec := cfg.QuietSeconds
	if quietSec < 0 {
		quietSec = 0
	}
	if now.Sub(st.ReceiptInfo.ModTime()) < time.Duration(quietSec)*time.Second {
		delete(c.closed, task.ID)
		return
	}
	entry, ok := captureClosedEntry(cfg, task, st, lazyIndex, now)
	if !ok {
		delete(c.closed, task.ID)
		return
	}
	c.closed[task.ID] = entry
}

func captureClosedEntry(cfg settings.Config, task *workspace.Task, st workspace.TaskStamp, lazyIndex func() map[string]*workspace.Task, now time.Time) (*quiescentClosed, bool) {
	runDir := filepath.Join(task.Path, ".run")
	inboxPath := filepath.Join(runDir, "reply-inbox")
	inboxStamp, err := statPathStamp(inboxPath)
	if err != nil || !pathStampStable(inboxStamp, now) || (inboxStamp.exists && !dirHasNoMarkdown(inboxPath)) {
		return nil, false
	}
	sayPath := filepath.Join(runDir, "say")
	sayStamp, err := statPathStamp(sayPath)
	if err != nil || !pathStampStable(sayStamp, now) || (sayStamp.exists && !dirHasNoMarkdown(sayPath)) {
		return nil, false
	}
	subPath := filepath.Join(runDir, "subtasks.jsonl")
	subStamp, err := statPathStamp(subPath)
	if err != nil || !pathStampStable(subStamp, now) {
		return nil, false
	}
	var subtaskIDs []string
	if subStamp.exists {
		refs, err := workspace.ReadSubtasks(task.Path)
		if err != nil {
			return nil, false
		}
		tasksByID := lazyIndex()
		for _, ref := range refs {
			if child, ok := tasksByID[ref.ID]; ok && child.Status != "closed" {
				return nil, false
			}
			subtaskIDs = append(subtaskIDs, ref.ID)
		}
	}
	retention := time.Duration(cfg.ScratchDays) * 24 * time.Hour
	updated, hasUpdated := closedTaskUpdatedTime(task.Path, task.Meta)
	cleaned := !hasUpdated || now.Sub(updated) >= retention
	var dueAt time.Time
	if !cleaned {
		dueAt = updated.Add(retention)
	}
	return &quiescentClosed{
		receiptInfo:      st.ReceiptInfo,
		metaInfo:         st.MetaInfo,
		runDirInfo:       st.RunDirInfo,
		replyInboxPath:   inboxPath,
		replyInbox:       inboxStamp,
		sayPath:          sayPath,
		sayDir:           sayStamp,
		subtasksPath:     subPath,
		subtasksFile:     subStamp,
		subtaskIDs:       subtaskIDs,
		retentionDueAt:   dueAt,
		retentionCleaned: cleaned,
	}, true
}

func (s *Service) pruneClosedCache(tasksByID map[string]*workspace.Task) {
	c := s.cache()
	for id := range c.closed {
		if _, ok := tasksByID[id]; !ok {
			delete(c.closed, id)
		}
	}
}
