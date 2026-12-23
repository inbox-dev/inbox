package runner

import (
	"encoding/binary"
	"hash/maphash"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

type viewSyncMode uint8

const (
	viewSyncFull viewSyncMode = iota
	viewSyncWorkOnly
	viewSyncSkip
)

type viewSyncPlan struct {
	mode       viewSyncMode
	style      string
	configHash string
	tasks      []workspace.Task
	stamps     []workspace.TaskStamp
	reuseTasks bool
	digest     uint64
}

func computeViewDigest(seed maphash.Seed, style, configHash string, tasks []workspace.Task, stamps []workspace.TaskStamp) uint64 {
	var h maphash.Hash
	h.SetSeed(seed)
	writeStr := func(v string) {
		_, _ = h.WriteString(v)
		_ = h.WriteByte(0)
	}
	var num [8]byte
	writeInt64 := func(v int64) {
		binary.LittleEndian.PutUint64(num[:], uint64(v))
		_, _ = h.Write(num[:])
	}
	writeStr(style)
	writeStr(configHash)
	writeInt64(int64(len(tasks)))
	for i := range tasks {
		t := &tasks[i]
		writeStr(t.ID)
		writeStr(t.Status)
		writeStr(t.Meta.Title)
		writeStr(t.Meta.Fault)
		writeStr(t.Meta.Project)
		writeStr(t.Meta.Updated)
		writeStr(t.Meta.Started)
		writeStr(t.Meta.Schedule)
		writeStr(t.Meta.Parent)
		if i < len(stamps) && stamps[i].ReceiptInfo != nil {
			info := stamps[i].ReceiptInfo
			writeInt64(info.Size())
			writeInt64(info.ModTime().UnixNano())
		} else {
			writeInt64(-1)
		}
	}
	return h.Sum64()
}

func snapshotWorkViewDirs(p workspace.Paths, style string) map[string]pathStamp {
	views := workspace.ViewsForStyle(style)
	dirs := []string{views.Action, views.Doing, views.Done, views.Later}
	out := make(map[string]pathStamp, len(dirs))
	for _, name := range dirs {
		st, err := statPathStamp(filepath.Join(p.Root, name))
		if err == nil {
			out[name] = st
		}
	}
	return out
}

func (s *Service) workViewDirsChanged(style string, now time.Time) bool {
	c := s.cache()
	if c.lastWorkStyle != style || len(c.lastWorkDirs) == 0 {
		return true
	}
	cur := snapshotWorkViewDirs(s.paths, style)
	if len(cur) != len(c.lastWorkDirs) {
		return true
	}
	for name, prev := range c.lastWorkDirs {
		next, ok := cur[name]
		if !ok || !samePathStamp(prev, next) || !pathStampStable(next, now) {
			return true
		}
	}
	return false
}

func (s *Service) buildViewSyncPlan(cfg settings.Config, tasks []workspace.Task, stamps []workspace.TaskStamp, mutated bool, now time.Time) viewSyncPlan {
	c := s.cache()
	digest := computeViewDigest(c.seed, cfg.ViewStyle, s.configSourceHash, tasks, stamps)
	needFull := !c.hasViewSync || s.onceMode || mutated || digest != c.lastViewDigest || now.Sub(c.lastFullViews) >= fullViewSyncInterval
	if needFull {
		return viewSyncPlan{
			mode:       viewSyncFull,
			style:      cfg.ViewStyle,
			configHash: s.configSourceHash,
			tasks:      tasks,
			stamps:     stamps,
			reuseTasks: !mutated,
			digest:     digest,
		}
	}
	if s.workViewDirsChanged(cfg.ViewStyle, now) {
		return viewSyncPlan{
			mode:   viewSyncWorkOnly,
			style:  cfg.ViewStyle,
			tasks:  tasks,
			stamps: stamps,
		}
	}
	return viewSyncPlan{mode: viewSyncSkip}
}

func (s *Service) runViewSync(plan viewSyncPlan) {
	if plan.mode == viewSyncSkip {
		return
	}
	style := plan.style
	if style == "" {
		style = s.currentViewStyle()
	}
	c := s.cache()
	if plan.mode == viewSyncWorkOnly {
		if err := workspace.SyncWorkViewsWithTasks(s.paths, style, plan.tasks, plan.stamps); err != nil {
			slog.Warn("navigation sync failed", "error", err)
		}
		c.lastWorkStyle = style
		c.lastWorkDirs = snapshotWorkViewDirs(s.paths, style)
		return
	}
	if plan.reuseTasks && plan.tasks != nil {
		if err := workspace.SyncViewsWithTasks(s.paths, style, plan.tasks, plan.stamps); err != nil {
			slog.Warn("navigation sync failed", "error", err)
		}
		c.hasViewSync = true
		c.lastViewDigest = plan.digest
		c.lastFullViews = time.Now()
		c.lastWorkStyle = style
		c.lastWorkDirs = snapshotWorkViewDirs(s.paths, style)
		return
	}
	tasks, stamps, err := workspace.ListWithStamps(s.paths)
	if err != nil {
		if syncErr := workspace.SyncViews(s.paths, style); syncErr != nil {
			slog.Warn("navigation sync failed", "error", syncErr)
		}
		return
	}
	if err := workspace.SyncViewsWithTasks(s.paths, style, tasks, stamps); err != nil {
		slog.Warn("navigation sync failed", "error", err)
	}
	c.hasViewSync = true
	c.lastViewDigest = computeViewDigest(c.seed, style, plan.configHash, tasks, stamps)
	c.lastFullViews = time.Now()
	c.lastWorkStyle = style
	c.lastWorkDirs = snapshotWorkViewDirs(s.paths, style)
}
