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

var autoMirrorExts = map[string]bool{
	".md": true, ".html": true, ".htm": true, ".pdf": true,
	".png": true, ".jpg": true, ".jpeg": true, ".webp": true, ".gif": true, ".svg": true,
}

func cleanupRetiredIndexMirrors(remoteDir string, st *syncState) {
	for rel, prevHash := range st.Index {
		if removeIfUnmodified(filepath.Join(remoteDir, filepath.FromSlash(rel)), prevHash, remoteDir) {
			delete(st.Index, rel)
		}
	}
}

// mirrorTaskFiles copies small human-readable Markdown/image files referenced by
// active action/done receipts to matching paths inside remoteDir and rewrites
// their links to portable relative paths (../...) or, when remote.preview is
// enabled, to tokenized read-only HTTP preview URLs for browser-native viewing.
func mirrorTaskFiles(p workspace.Paths, task workspace.Task, receipt, remoteDir string, cfg settings.Config, st *syncState, activeCache map[string]bool, now int64) string {
	previewBase := ""
	previewToken := ""
	if cfg.Remote.Preview.Enabled {
		if base := cfg.Remote.Preview.EffectiveBaseURL(); base != "" {
			if tok, err := ensurePreviewToken(p); err == nil {
				previewBase, previewToken = base, tok
			}
		}
	}
	canMirror := task.Status != "later" && task.Status != "running"
	if !canMirror && previewBase == "" {
		return receipt
	}
	maxBytes := int64(cfg.Remote.EffectiveMaxArtifactKB()) * 1024
	return mdLinkRE.ReplaceAllStringFunc(receipt, func(match string) string {
		parts := mdLinkRE.FindStringSubmatch(match)
		if len(parts) != 4 {
			return match
		}
		isImageEmbed := strings.HasPrefix(parts[1], "![")
		href := parts[2]
		ext := strings.ToLower(filepath.Ext(strings.SplitN(strings.SplitN(href, "#", 2)[0], "?", 2)[0]))
		// When preview is enabled, keep .md notes and inline ![image] embeds mirrored
		// for native Obsidian reading, and route all other files (.html, .mp3, .mp4,
		// .pdf, .log, external editor project links, etc.) to the browser preview server.
		if previewBase != "" && !isImageEmbed && (ext != ".md" || strings.HasPrefix(href, "/.inbox/tasks/") || isExternalLocalHref(cfg, href)) {
			if previewURL, ok := resolvePreviewURLForHref(p, cfg, task, href, previewBase, previewToken); ok {
				return parts[1] + previewURL + parts[3]
			}
		}
		if canMirror {
			if localPath, remoteRel, ok := resolveMirrorTarget(p, task, href); ok {
				if syncedRel, ready := ensureMirroredFile(p, localPath, remoteDir, remoteRel, maxBytes, st, now); ready {
					activeCache[syncedRel] = true
					return parts[1] + "../" + syncedRel + parts[3]
				}
			}
		}
		if previewBase != "" {
			if previewURL, ok := resolvePreviewURLForHref(p, cfg, task, href, previewBase, previewToken); ok {
				return parts[1] + previewURL + parts[3]
			}
		}
		return match
	})
}

func resolveMirrorTarget(p workspace.Paths, task workspace.Task, href string) (localPath, remoteRel string, ok bool) {
	if strings.Contains(href, "://") || strings.HasPrefix(href, "#") || strings.HasPrefix(href, "mailto:") {
		return "", "", false
	}
	cleanHref := strings.SplitN(strings.SplitN(href, "#", 2)[0], "?", 2)[0]
	if !autoMirrorExts[strings.ToLower(filepath.Ext(cleanHref))] {
		return "", "", false
	}
	if strings.HasPrefix(cleanHref, "/projects/") {
		return safeLocalFile(p.Root, strings.TrimPrefix(cleanHref, "/"))
	}
	taskPrefix := "/.inbox/tasks/" + task.ID + "/"
	if strings.HasPrefix(cleanHref, taskPrefix) {
		return resolveTaskAttachmentTarget(p, task.ID, strings.TrimPrefix(cleanHref, taskPrefix))
	}
	if strings.HasPrefix(cleanHref, "attachments/") {
		return resolveTaskAttachmentTarget(p, task.ID, cleanHref)
	}
	return "", "", false
}

func resolveTaskAttachmentTarget(p workspace.Paths, taskID, sub string) (string, string, bool) {
	sub = filepath.ToSlash(filepath.Clean(sub))
	if strings.HasPrefix(sub, "../") || sub == ".." || !strings.HasPrefix(sub, "attachments/") {
		return "", "", false
	}
	local := filepath.Join(p.Task(taskID), filepath.FromSlash(sub))
	return local, filepath.ToSlash(filepath.Join("tasks", taskID, sub)), true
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
		if curRemote, ready, readErr := readRemoteFile(dst); readErr == nil && ready && hashBytes(curRemote) != existing.Hash {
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

func evictStaleCache(remoteDir string, cfg settings.Config, st *syncState, activeCache map[string]bool, now int64) {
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
		// Explicitly pulled files live until TTL; unreferenced auto-mirrored files clean up immediately.
		if rec.Pulled && now-rec.SyncedAt < ttl {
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
	data, ready, err := readRemoteFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil || !ready {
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
		data, ready, err := readRemoteFile(src)
		if err != nil || !ready || len(data) > 15*1024*1024 {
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
