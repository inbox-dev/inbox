package remote

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/inbox-dev/inbox/internal/settings"
	"github.com/inbox-dev/inbox/internal/workspace"
)

var mdLinkRE = regexp.MustCompile(`(!?\[[^\]]*\]\()([^)\s]+)(\))`)

func syncProjectIndexes(p workspace.Paths, remoteDir string, st *syncState) {
	candidates := []string{"projects/INDEX.md"}
	if entries, err := os.ReadDir(p.ProjectsDir()); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				candidates = append(candidates, filepath.ToSlash(filepath.Join("projects", entry.Name(), "INDEX.md")))
			}
		}
	}
	seen := map[string]bool{}
	for _, rel := range candidates {
		src := filepath.Join(p.Root, filepath.FromSlash(rel))
		data, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		seen[rel] = true
		h := hashBytes(data)
		dst := filepath.Join(remoteDir, filepath.FromSlash(rel))
		if st.Index[rel] == h {
			if _, statErr := os.Stat(dst); statErr == nil {
				continue
			}
		}
		if err := workspace.AtomicWrite(dst, data, 0600); err == nil {
			st.Index[rel] = h
		}
	}
	for rel, prevHash := range st.Index {
		if seen[rel] {
			continue
		}
		removeIfUnmodified(filepath.Join(remoteDir, filepath.FromSlash(rel)), prevHash, remoteDir)
		delete(st.Index, rel)
	}
}

// mirrorTaskFiles copies small local attachments and project artifacts referenced
// in an active receipt to matching paths inside remoteDir and rewrites links
// to portable relative paths (../...) for mirrored targets.
func mirrorTaskFiles(p workspace.Paths, task workspace.Task, receipt, remoteDir string, cfg settings.Config, st *syncState, activeCache map[string]bool, now int64) string {
	maxBytes := int64(cfg.Remote.EffectiveMaxArtifactKB()) * 1024
	return mdLinkRE.ReplaceAllStringFunc(receipt, func(match string) string {
		parts := mdLinkRE.FindStringSubmatch(match)
		if len(parts) != 4 {
			return match
		}
		localPath, remoteRel, ok := resolveMirrorTarget(p, task, parts[2])
		if !ok {
			return match
		}
		if syncedRel, ready := ensureMirroredFile(p, localPath, remoteDir, remoteRel, maxBytes, st, now); ready {
			activeCache[syncedRel] = true
			return parts[1] + "../" + syncedRel + parts[3]
		}
		return match
	})
}

func resolveMirrorTarget(p workspace.Paths, task workspace.Task, href string) (localPath, remoteRel string, ok bool) {
	if strings.Contains(href, "://") || strings.HasPrefix(href, "#") || strings.HasPrefix(href, "mailto:") {
		return "", "", false
	}
	cleanHref := strings.SplitN(strings.SplitN(href, "#", 2)[0], "?", 2)[0]
	if strings.HasPrefix(cleanHref, "/projects/") {
		return safeLocalFile(p.Root, strings.TrimPrefix(cleanHref, "/"))
	}
	taskPrefix := "/.inbox/tasks/" + task.ID + "/"
	if strings.HasPrefix(cleanHref, taskPrefix) {
		return resolveTaskLocalTarget(p, task.ID, strings.TrimPrefix(cleanHref, taskPrefix))
	}
	if strings.HasPrefix(cleanHref, "attachments/") || strings.HasPrefix(cleanHref, "scratch/") {
		return resolveTaskLocalTarget(p, task.ID, cleanHref)
	}
	return "", "", false
}

func resolveTaskLocalTarget(p workspace.Paths, taskID, sub string) (string, string, bool) {
	sub = filepath.ToSlash(filepath.Clean(sub))
	if strings.HasPrefix(sub, "../") || sub == ".." {
		return "", "", false
	}
	if strings.HasPrefix(sub, "attachments/") || strings.HasPrefix(sub, "scratch/") {
		local := filepath.Join(p.Task(taskID), filepath.FromSlash(sub))
		return local, filepath.ToSlash(filepath.Join("tasks", taskID, sub)), true
	}
	return "", "", false
}

func safeLocalFile(root, rel string) (string, string, bool) {
	cleaned := filepath.ToSlash(filepath.Clean(rel))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", "", false
	}
	local := filepath.Join(root, filepath.FromSlash(cleaned))
	if !isSubPath(root, local) {
		return "", "", false
	}
	return local, cleaned, true
}

func ensureMirroredFile(p workspace.Paths, localPath, remoteDir, remoteRel string, maxBytes int64, st *syncState, now int64) (string, bool) {
	info, err := os.Stat(localPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return "", false
	}
	dst := filepath.Join(remoteDir, filepath.FromSlash(remoteRel))
	if existing, ok := st.Cache[remoteRel]; ok {
		if curRemote, readErr := os.ReadFile(dst); readErr == nil && hashBytes(curRemote) != existing.Hash {
			return remoteRel, true
		}
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return "", false
	}
	h := hashBytes(data)
	if prev, ok := st.Cache[remoteRel]; ok && prev.Hash == h {
		if _, statErr := os.Stat(dst); statErr == nil {
			prev.SyncedAt = now
			st.Cache[remoteRel] = prev
			return remoteRel, true
		}
	}
	if err := workspace.AtomicWrite(dst, data, 0600); err != nil {
		return "", false
	}
	localRel, _ := filepath.Rel(p.Root, localPath)
	st.Cache[remoteRel] = cacheRecord{LocalRel: filepath.ToSlash(localRel), Hash: h, SyncedAt: now}
	return remoteRel, true
}

func evictExpiredCache(remoteDir string, cfg settings.Config, st *syncState, activeCache map[string]bool, now int64) {
	ttl := int64(cfg.Remote.EffectiveCacheDays()) * 86400
	keys := make([]string, 0, len(st.Cache))
	for k := range st.Cache {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, rel := range keys {
		if activeCache[rel] {
			continue
		}
		rec := st.Cache[rel]
		if now-rec.SyncedAt < ttl {
			continue
		}
		if removeIfUnmodified(filepath.Join(remoteDir, filepath.FromSlash(rel)), rec.Hash, remoteDir) {
			delete(st.Cache, rel)
		}
	}
}

func removeIfUnmodified(path, expectedHash, stopRoot string) bool {
	return removeIfUnmodifiedOrTaken(path, expectedHash, "", stopRoot)
}

func removeIfUnmodifiedOrTaken(path, expectedHash, takenHash, stopRoot string) bool {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	curHash := hashBytes(data)
	if expectedHash != "" && curHash != expectedHash && (takenHash == "" || curHash != takenHash) {
		return false
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	pruneEmptyParents(filepath.Dir(path), stopRoot)
	return true
}

func pruneEmptyParents(dir, stopRoot string) {
	cleanStop := filepath.Clean(stopRoot)
	for cur := filepath.Clean(dir); cur != cleanStop && isSubPath(cleanStop, cur); cur = filepath.Dir(cur) {
		entries, err := os.ReadDir(cur)
		if err != nil || len(entries) > 0 {
			return
		}
		_ = os.Remove(cur)
	}
}

func isQuietFile(path string, quietSeconds int, now int64) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return now-info.ModTime().Unix() >= int64(quietSeconds)
}

func copyRemoteImages(remoteDir, docPath, destDir, linkPrefix, body string) (string, error) {
	var copyErr error
	rewritten := mdLinkRE.ReplaceAllStringFunc(body, func(match string) string {
		if copyErr != nil {
			return match
		}
		parts := mdLinkRE.FindStringSubmatch(match)
		if len(parts) != 4 || !strings.HasPrefix(parts[1], "![") {
			return match
		}
		href := parts[2]
		if strings.Contains(href, "://") || strings.HasPrefix(href, "/") {
			return match
		}
		src := filepath.Clean(filepath.Join(filepath.Dir(docPath), filepath.FromSlash(href)))
		if !isSubPath(remoteDir, src) {
			return match
		}
		data, err := os.ReadFile(src)
		if err != nil || len(data) > 15*1024*1024 {
			return match
		}
		name := "remote-" + hashBytes(data)[:12] + strings.ToLower(filepath.Ext(src))
		if err := os.MkdirAll(destDir, 0700); err != nil {
			copyErr = err
			return match
		}
		if err := workspace.AtomicWrite(filepath.Join(destDir, name), data, 0600); err != nil {
			copyErr = err
			return match
		}
		return parts[1] + linkPrefix + name + parts[3]
	})
	return rewritten, copyErr
}
