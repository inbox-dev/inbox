package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

func statFileStamp(path string) (fileStamp, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return fileStamp{}, nil
	}
	if err != nil {
		return fileStamp{}, err
	}
	return fileStamp{exists: true, info: info}, nil
}

func stampMatches(a, b fileStamp) bool {
	if a.exists != b.exists {
		return false
	}
	if !a.exists {
		return true
	}
	return a.info.Size() == b.info.Size() && a.info.ModTime().Equal(b.info.ModTime()) && os.SameFile(a.info, b.info)
}

func stampIsStable(st fileStamp, readAt time.Time) bool {
	return !st.exists || readAt.Sub(st.info.ModTime()) >= racyStatMargin
}

func copyOrInitEntry(prev *taskCacheEntry, taskDir, id string) *taskCacheEntry {
	if prev != nil {
		cp := *prev
		return &cp
	}
	runDir := filepath.Join(taskDir, ".run")
	return &taskCacheEntry{
		id:          id,
		taskDir:     taskDir,
		receiptPath: filepath.Join(taskDir, "receipt.md"),
		metaPath:    filepath.Join(runDir, "session.json"),
		runDirPath:  runDir,
	}
}

func snapshotCacheEntries(wc *workspaceCache, ids []string) []*taskCacheEntry {
	cached := make([]*taskCacheEntry, len(ids))
	for i, id := range ids {
		cached[i] = wc.entries[id]
	}
	return cached
}

func taskEntryPaths(p Paths, id string, entry *taskCacheEntry) (taskDir, receiptPath, metaPath, runDirPath string) {
	if entry != nil {
		return entry.taskDir, entry.receiptPath, entry.metaPath, entry.runDirPath
	}
	taskDir = p.Task(id)
	runDirPath = filepath.Join(taskDir, ".run")
	return taskDir, filepath.Join(taskDir, "receipt.md"), filepath.Join(runDirPath, "session.json"), runDirPath
}

func refreshMetaStatAt(wc *workspaceCache, id string, expected *taskCacheEntry, now time.Time) {
	wc.mu.Lock()
	if cur := wc.entries[id]; cur == expected {
		next := *cur
		next.metaStatAt = now
		wc.entries[id] = &next
	}
	wc.mu.Unlock()
}

func storeTaskCacheEntry(
	wc *workspaceCache, id, taskDir string,
	rHit bool, rStamp fileStamp, rStatErr error, rStable bool, status, receiptProject string,
	mHit bool, mStamp fileStamp, mStatErr error, mStable bool, rawMeta Meta,
	runStamp fileStamp, runStatErr error, runStable bool, now time.Time,
) {
	wc.mu.Lock()
	next := copyOrInitEntry(wc.entries[id], taskDir, id)
	if !rHit && rStatErr == nil {
		next.receiptStamp, next.receiptStable, next.receiptErr = rStamp, rStable, false
		next.status, next.receiptProject = status, receiptProject
		next.hasSHA256, next.hasSummary = false, false
	}
	if !mHit && mStatErr == nil {
		next.metaStamp, next.metaStable, next.metaErr, next.metaStatAt = mStamp, mStable, false, now
		next.rawMeta = rawMeta
	} else if mHit {
		next.metaStatAt = now
	}
	if runStatErr == nil {
		next.runDirStamp, next.runDirStable = runStamp, runStable
	}
	wc.entries[id] = next
	wc.mu.Unlock()
}

type projectAssets struct {
	artifactCount  int
	knowledgeCount int
	topArtifacts   []string
	topKnowledge   []string
}

func cachedTaskSummaryLine(task Task, receiptInfo os.FileInfo) string {
	tasksDir, id := taskCacheKey(task.Path)
	wc := getWorkspaceCache(tasksDir)
	if receiptInfo != nil {
		cur := fileStamp{exists: true, info: receiptInfo}
		wc.mu.Lock()
		entry := wc.entries[id]
		wc.mu.Unlock()
		if entry != nil && entry.receiptStable && entry.hasSummary && stampMatches(entry.receiptStamp, cur) {
			return entry.summaryLine
		}
	}
	readAt := time.Now()
	summary := taskSummaryLine(task)
	if receiptInfo != nil {
		cur := fileStamp{exists: true, info: receiptInfo}
		wc.mu.Lock()
		if entry := wc.entries[id]; entry != nil && stampMatches(entry.receiptStamp, cur) {
			next := *entry
			next.summaryLine = summary
			next.hasSummary = true
			if !next.receiptStable && stampIsStable(cur, readAt) {
				next.receiptStable = true
			}
			wc.entries[id] = &next
		}
		wc.mu.Unlock()
	}
	return summary
}

func cachedTaskDisplayTitle(task Task) string {
	if strings.TrimSpace(task.Meta.Title) != "" {
		return strings.TrimSpace(task.Meta.Title)
	}
	reqPath := filepath.Join(task.Path, "request.md")
	cur, statErr := statFileStamp(reqPath)
	tasksDir, id := taskCacheKey(task.Path)
	wc := getWorkspaceCache(tasksDir)
	if statErr == nil {
		wc.mu.Lock()
		entry := wc.entries[id]
		wc.mu.Unlock()
		if entry != nil && entry.requestStable && entry.hasReqTitle && stampMatches(entry.requestStamp, cur) {
			return entry.requestTitle
		}
	}
	readAt := time.Now()
	title := taskDisplayTitle(task)
	if statErr == nil {
		wc.mu.Lock()
		next := copyOrInitEntry(wc.entries[id], task.Path, id)
		next.requestStamp = cur
		next.requestStable = stampIsStable(cur, readAt)
		next.requestTitle = title
		next.hasReqTitle = true
		wc.entries[id] = next
		wc.mu.Unlock()
	}
	return title
}

func scanProjectDir(dir, base string, limit int) (int, []string) {
	type fileEntry struct {
		rel string
		mod time.Time
	}
	var found []fileEntry
	count := 0
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "_archive" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		count++
		rel, relErr := filepath.Rel(base, path)
		if relErr != nil {
			return nil
		}
		var mod time.Time
		if info, infoErr := d.Info(); infoErr == nil {
			mod = info.ModTime()
		}
		found = append(found, fileEntry{rel: filepath.ToSlash(rel), mod: mod})
		return nil
	})
	sort.Slice(found, func(i, j int) bool {
		if !found[i].mod.Equal(found[j].mod) {
			return found[i].mod.After(found[j].mod)
		}
		return found[i].rel < found[j].rel
	})
	if len(found) > limit {
		found = found[:limit]
	}
	out := make([]string, len(found))
	for i, f := range found {
		out[i] = f.rel
	}
	return count, out
}

func collectProjectAssets(p Paths, projects []string) map[string]projectAssets {
	out := make(map[string]projectAssets, len(projects))
	for _, name := range projects {
		dir := p.Project(name)
		artCount, topArt := scanProjectDir(filepath.Join(dir, "artifacts"), dir, 20)
		knowCount, topKnow := scanProjectDir(filepath.Join(dir, "knowledge"), dir, 20)
		out[name] = projectAssets{
			artifactCount:  artCount,
			knowledgeCount: knowCount,
			topArtifacts:   topArt,
			topKnowledge:   topKnow,
		}
	}
	return out
}

func cachedReceiptSHA256(receiptPath string, receiptInfo os.FileInfo) (string, error) {
	if receiptInfo == nil || filepath.Base(receiptPath) != "receipt.md" {
		cacheHashReads.Add(1)
		return fileSHA256(receiptPath)
	}
	tasksDir, id := taskCacheKey(filepath.Dir(receiptPath))
	wc := getWorkspaceCache(tasksDir)
	cur := fileStamp{exists: true, info: receiptInfo}
	wc.mu.Lock()
	entry := wc.entries[id]
	wc.mu.Unlock()
	if entry != nil && entry.receiptStable && entry.hasSHA256 && stampMatches(entry.receiptStamp, cur) {
		cacheHashHits.Add(1)
		return entry.receiptSHA256, nil
	}

	readAt := time.Now()
	cacheHashReads.Add(1)
	sum, err := fileSHA256(receiptPath)
	if err != nil {
		return "", err
	}
	wc.mu.Lock()
	if entry = wc.entries[id]; entry != nil && stampMatches(entry.receiptStamp, cur) {
		next := *entry
		next.receiptSHA256 = sum
		next.hasSHA256 = true
		if !next.receiptStable && stampIsStable(cur, readAt) {
			next.receiptStable = true
		}
		wc.entries[id] = &next
	}
	wc.mu.Unlock()
	return sum, nil
}

func clipMetaSlices(m *Meta) {
	if m.Runs != nil {
		m.Runs = m.Runs[:len(m.Runs):len(m.Runs)]
	}
	if m.Quota != nil {
		m.Quota = m.Quota[:len(m.Quota):len(m.Quota)]
	}
	if m.Usage != nil {
		m.Usage = m.Usage[:len(m.Usage):len(m.Usage)]
	}
	if m.QueuedReplies != nil {
		m.QueuedReplies = m.QueuedReplies[:len(m.QueuedReplies):len(m.QueuedReplies)]
	}
	if m.MatchedIdeas != nil {
		m.MatchedIdeas = m.MatchedIdeas[:len(m.MatchedIdeas):len(m.MatchedIdeas)]
	}
	if m.MatchedPins != nil {
		m.MatchedPins = m.MatchedPins[:len(m.MatchedPins):len(m.MatchedPins)]
	}
	if m.Artifacts != nil {
		m.Artifacts = m.Artifacts[:len(m.Artifacts):len(m.Artifacts)]
	}
	if m.ExpandedCommands != nil {
		m.ExpandedCommands = m.ExpandedCommands[:len(m.ExpandedCommands):len(m.ExpandedCommands)]
	}
}

func cloneMetaLight(m Meta) Meta {
	if m.Naming != nil {
		cp := *m.Naming
		m.Naming = &cp
	}
	if m.AgyStartRetry != nil {
		cp := *m.AgyStartRetry
		m.AgyStartRetry = &cp
	}
	if m.Keep != nil {
		cp := *m.Keep
		m.Keep = &cp
	}
	return m
}

func cloneMetaFull(m Meta) Meta {
	m = cloneMetaLight(m)
	if len(m.Runs) > 0 {
		cp := make([]ExecutionRun, len(m.Runs))
		copy(cp, m.Runs)
		m.Runs = cp
	}
	return m
}

func hasAnyRegularFile(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || d.Name() == "_archive" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasPrefix(d.Name(), ".") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}
