package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	racyStatMargin        = 2 * time.Second
	closedMetaRestatEvery = 30 * time.Second
)

// TaskStamp holds stat snapshots captured during a workspace listing so
// downstream stages can reuse them without re-stating every task file.
type TaskStamp struct {
	ReceiptInfo   os.FileInfo
	ReceiptStable bool
	MetaInfo      os.FileInfo
	MetaStable    bool
	RunDirInfo    os.FileInfo
	RunDirStable  bool
}

// CacheStats reports cumulative task-cache hits and disk reads for diagnostics and tests.
type CacheStats struct {
	MetaReads    uint64
	MetaHits     uint64
	ReceiptReads uint64
	ReceiptHits  uint64
	HashReads    uint64
	HashHits     uint64
}

type fileStamp struct {
	exists bool
	info   os.FileInfo
}

// taskCacheEntry is treated as immutable once stored in workspaceCache.entries
// so readers can inspect entries concurrently without holding the mutex during
// filesystem calls. Writers replace the pointer under wc.mu.
type taskCacheEntry struct {
	id          string
	taskDir     string
	receiptPath string
	metaPath    string
	runDirPath  string

	receiptStamp   fileStamp
	receiptStable  bool
	receiptErr     bool
	status         string
	receiptProject string
	receiptSHA256  string
	hasSHA256      bool
	summaryLine    string
	hasSummary     bool

	metaStamp  fileStamp
	metaStable bool
	metaErr    bool
	metaStatAt time.Time
	rawMeta    Meta

	runDirStamp  fileStamp
	runDirStable bool

	requestStamp  fileStamp
	requestStable bool
	requestTitle  string
	hasReqTitle   bool
}

type workspaceCache struct {
	mu             sync.Mutex
	tasksDirStamp  fileStamp
	tasksDirStable bool
	orderedIDs     []string
	entries        map[string]*taskCacheEntry
}

var (
	workspaceCaches      sync.Map // filepath.Clean(tasksDir) -> *workspaceCache
	workspaceMutationSeq atomic.Uint64
	cacheMetaReads       atomic.Uint64
	cacheMetaHits        atomic.Uint64
	cacheReceiptReads    atomic.Uint64
	cacheReceiptHits     atomic.Uint64
	cacheHashReads       atomic.Uint64
	cacheHashHits        atomic.Uint64
)

// MutationSeq returns a monotonically increasing counter bumped whenever
// workspace writers update task metadata, receipts, or subtask links.
func MutationSeq() uint64 { return workspaceMutationSeq.Load() }

// TaskCacheStats returns cumulative task cache counters.
func TaskCacheStats() CacheStats {
	return CacheStats{
		MetaReads:    cacheMetaReads.Load(),
		MetaHits:     cacheMetaHits.Load(),
		ReceiptReads: cacheReceiptReads.Load(),
		ReceiptHits:  cacheReceiptHits.Load(),
		HashReads:    cacheHashReads.Load(),
		HashHits:     cacheHashHits.Load(),
	}
}

func getWorkspaceCache(tasksDir string) *workspaceCache {
	key := filepath.Clean(tasksDir)
	if v, ok := workspaceCaches.Load(key); ok {
		return v.(*workspaceCache)
	}
	fresh := &workspaceCache{entries: map[string]*taskCacheEntry{}}
	actual, _ := workspaceCaches.LoadOrStore(key, fresh)
	return actual.(*workspaceCache)
}

func taskCacheKey(taskDir string) (tasksDir, id string) {
	clean := filepath.Clean(taskDir)
	return filepath.Dir(clean), filepath.Base(clean)
}

// InvalidateTaskCache drops cached metadata and derived receipt fields for one
// task directory and bumps the global workspace mutation sequence.
func InvalidateTaskCache(taskDir string) {
	workspaceMutationSeq.Add(1)
	tasksDir, id := taskCacheKey(taskDir)
	if v, ok := workspaceCaches.Load(filepath.Clean(tasksDir)); ok {
		wc := v.(*workspaceCache)
		wc.mu.Lock()
		delete(wc.entries, id)
		wc.mu.Unlock()
	}
}

func readMetaFromDisk(task string) (Meta, error) {
	cacheMetaReads.Add(1)
	var m Meta
	data, err := os.ReadFile(filepath.Join(task, ".run", "session.json"))
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(data, &m)
	if err == nil {
		clipMetaSlices(&m)
	}
	return m, err
}

func readMetaCached(task string) (Meta, error) {
	tasksDir, id := taskCacheKey(task)
	wc := getWorkspaceCache(tasksDir)
	mStamp, statErr := statFileStamp(filepath.Join(task, ".run", "session.json"))
	if statErr == nil {
		wc.mu.Lock()
		entry := wc.entries[id]
		wc.mu.Unlock()
		if entry != nil && entry.metaStable && !entry.metaErr && stampMatches(entry.metaStamp, mStamp) {
			cacheMetaHits.Add(1)
			return cloneMetaFull(entry.rawMeta), nil
		}
	}
	readAt := time.Now()
	m, err := readMetaFromDisk(task)
	wc.mu.Lock()
	next := copyOrInitEntry(wc.entries[id], task, id)
	if err != nil || statErr != nil {
		next.metaStable, next.metaErr = false, true
		wc.entries[id] = next
		wc.mu.Unlock()
		return m, err
	}
	next.metaStamp, next.metaStable, next.metaErr, next.metaStatAt = mStamp, stampIsStable(mStamp, readAt), false, readAt
	next.rawMeta = m
	wc.entries[id] = next
	wc.mu.Unlock()
	return cloneMetaFull(m), nil
}

func listTaskIDsCached(wc *workspaceCache, p Paths) ([]string, []*taskCacheEntry, error) {
	dirPath := p.TasksDir()
	dirStamp, statErr := statFileStamp(dirPath)
	wc.mu.Lock()
	if statErr == nil && wc.tasksDirStable && stampMatches(wc.tasksDirStamp, dirStamp) {
		ids := wc.orderedIDs
		cached := snapshotCacheEntries(wc, ids)
		wc.mu.Unlock()
		return ids, cached, nil
	}
	wc.mu.Unlock()

	readAt := time.Now()
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return nil, nil, err
	}
	ids := make([]string, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		if !SafeID(id) {
			slog.Warn("skipping invalid task directory", "task", id)
			continue
		}
		ids = append(ids, id)
		seen[id] = struct{}{}
	}
	wc.mu.Lock()
	for id := range wc.entries {
		if _, ok := seen[id]; !ok {
			delete(wc.entries, id)
		}
	}
	wc.orderedIDs = ids
	wc.tasksDirStamp = dirStamp
	wc.tasksDirStable = statErr == nil && stampIsStable(dirStamp, readAt)
	cached := snapshotCacheEntries(wc, ids)
	wc.mu.Unlock()
	return ids, cached, nil
}

// ListWithStamps lists all valid tasks in the workspace alongside parallel stat
// snapshots for each task's receipt.md, .run/session.json, and .run directory.
func ListWithStamps(p Paths) ([]Task, []TaskStamp, error) {
	wc := getWorkspaceCache(p.TasksDir())
	ids, cached, err := listTaskIDsCached(wc, p)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	out := make([]Task, len(ids))
	stamps := make([]TaskStamp, len(ids))
	for i, id := range ids {
		out[i], stamps[i] = loadTaskCached(wc, p, id, cached[i], now)
	}
	return out, stamps, nil
}

func loadTaskCached(wc *workspaceCache, p Paths, id string, entry *taskCacheEntry, now time.Time) (Task, TaskStamp) {
	taskDir, receiptPath, metaPath, runDirPath := taskEntryPaths(p, id, entry)
	rStamp, rStatErr := statFileStamp(receiptPath)
	if rStatErr != nil || !rStamp.exists {
		if _, err := os.ReadFile(receiptPath); err != nil {
			return Task{ID: id, Path: taskDir, Status: "needs-you", Meta: Meta{Fault: fmt.Sprintf("receipt unreadable: %v", err)}}, TaskStamp{}
		}
		rStamp, rStatErr = statFileStamp(receiptPath)
	}
	runStamp, runStatErr := statFileStamp(runDirPath)
	runHit := entry != nil && entry.runDirStable && runStatErr == nil && stampMatches(entry.runDirStamp, runStamp)
	rHit := entry != nil && entry.receiptStable && !entry.receiptErr && rStatErr == nil && stampMatches(entry.receiptStamp, rStamp)

	skipMetaStat := rHit && runHit && entry.status == "closed" && entry.metaStable && !entry.metaErr && now.Sub(entry.metaStatAt) < closedMetaRestatEvery
	var mStamp fileStamp
	var mStatErr error
	var mHit bool
	if skipMetaStat {
		mStamp, mHit = entry.metaStamp, true
	} else {
		mStamp, mStatErr = statFileStamp(metaPath)
		mHit = entry != nil && entry.metaStable && !entry.metaErr && mStatErr == nil && stampMatches(entry.metaStamp, mStamp)
	}

	if rHit && mHit && runHit {
		if !skipMetaStat && entry.status == "closed" {
			refreshMetaStatAt(wc, id, entry, now)
		}
		meta := cloneMetaLight(entry.rawMeta)
		if SafeProjectName(entry.receiptProject) {
			meta.Project = entry.receiptProject
		}
		cacheReceiptHits.Add(1)
		cacheMetaHits.Add(1)
		return Task{ID: id, Path: taskDir, Status: entry.status, Meta: meta}, TaskStamp{
			ReceiptInfo: rStamp.info, ReceiptStable: true,
			MetaInfo: mStamp.info, MetaStable: true,
			RunDirInfo: runStamp.info, RunDirStable: true,
		}
	}
	return loadTaskCacheMiss(wc, entry, id, taskDir, receiptPath, rStamp, rStatErr, rHit, mStamp, mStatErr, mHit, runStamp, runStatErr, runHit, now)
}

func loadTaskCacheMiss(
	wc *workspaceCache, entry *taskCacheEntry, id, taskDir, receiptPath string,
	rStamp fileStamp, rStatErr error, rHit bool,
	mStamp fileStamp, mStatErr error, mHit bool,
	runStamp fileStamp, runStatErr error, runHit bool,
	now time.Time,
) (Task, TaskStamp) {
	var status, receiptProject string
	var rawMeta Meta
	if rHit {
		status, receiptProject = entry.status, entry.receiptProject
		cacheReceiptHits.Add(1)
	} else {
		cacheReceiptReads.Add(1)
		data, err := os.ReadFile(receiptPath)
		if err != nil {
			return Task{ID: id, Path: taskDir, Status: "needs-you", Meta: Meta{Fault: fmt.Sprintf("receipt unreadable: %v", err)}}, TaskStamp{}
		}
		fields, _ := ReadDocument(string(data))
		status, receiptProject = fields["status"], strings.TrimSpace(fields["project"])
	}
	if mHit {
		rawMeta = entry.rawMeta
		cacheMetaHits.Add(1)
	} else {
		var err error
		rawMeta, err = readMetaFromDisk(taskDir)
		if err != nil {
			return Task{ID: id, Path: taskDir, Status: "needs-you", Meta: Meta{Fault: fmt.Sprintf("metadata unreadable: %v", err)}}, TaskStamp{ReceiptInfo: rStamp.info}
		}
	}

	rStable := rHit || (rStatErr == nil && stampIsStable(rStamp, now))
	mStable := mHit || (mStatErr == nil && stampIsStable(mStamp, now))
	runStable := runHit || (runStatErr == nil && stampIsStable(runStamp, now))
	storeTaskCacheEntry(wc, id, taskDir, rHit, rStamp, rStatErr, rStable, status, receiptProject, mHit, mStamp, mStatErr, mStable, rawMeta, runStamp, runStatErr, runStable, now)

	meta := cloneMetaLight(rawMeta)
	if SafeProjectName(receiptProject) {
		meta.Project = receiptProject
	}
	return Task{ID: id, Path: taskDir, Status: status, Meta: meta}, TaskStamp{
		ReceiptInfo: rStamp.info, ReceiptStable: rStable,
		MetaInfo: mStamp.info, MetaStable: mStable,
		RunDirInfo: runStamp.info, RunDirStable: runStable,
	}
}
