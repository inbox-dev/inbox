package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func matchesReceiptView(candidate string, receiptInfo os.FileInfo, canonical string) bool {
	info, err := os.Lstat(candidate)
	if err != nil {
		return false
	}
	if info.Mode().IsRegular() && os.SameFile(info, receiptInfo) {
		return true
	}
	if info.Mode()&os.ModeSymlink != 0 && canonical != "" {
		if resolved, resolveErr := filepath.EvalSymlinks(candidate); resolveErr == nil && resolved == canonical {
			return true
		}
	}
	return false
}

// WriteReceipt atomically replaces a task's canonical receipt.md and relinks
// any existing hard-linked view files that pointed to the previous inode so
// views stay in sync without clobbering concurrent editor atomic-saves.
func WriteReceipt(receiptPath string, data []byte, mode os.FileMode) error {
	oldInfo, statErr := os.Stat(receiptPath)
	if err := AtomicWrite(receiptPath, data, mode); err != nil {
		return err
	}
	if root := workspaceRootForReceipt(receiptPath); root != "" {
		InvalidateTaskCache(filepath.Dir(receiptPath))
		if statErr == nil {
			relinkSameFileViews(New(root), receiptPath, oldInfo)
		}
	}
	return nil
}

func workspaceRootForReceipt(receiptPath string) string {
	clean := filepath.Clean(receiptPath)
	if filepath.Base(clean) != "receipt.md" {
		return ""
	}
	taskDir := filepath.Dir(clean)
	tasksDir := filepath.Dir(taskDir)
	if filepath.Base(tasksDir) != "tasks" {
		return ""
	}
	inboxDir := filepath.Dir(tasksDir)
	if filepath.Base(inboxDir) != ".inbox" {
		return ""
	}
	return filepath.Dir(inboxDir)
}

func relinkSameFileViews(p Paths, receiptPath string, oldInfo os.FileInfo) {
	for _, group := range AllViewDirs() {
		dir := filepath.Join(p.Root, group)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			candidate := filepath.Join(dir, entry.Name())
			info, err := os.Lstat(candidate)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if os.SameFile(info, oldInfo) {
				_ = atomicHardlink(receiptPath, candidate)
			}
		}
	}
}

func ensureViewLink(p Paths, linkPath, receiptPath string, receiptInfo os.FileInfo, prevLinks, nextLinks map[string]string, conflictLabel string) error {
	var err error
	if receiptInfo == nil {
		receiptInfo, err = os.Stat(receiptPath)
		if err != nil {
			return err
		}
	}
	relKey := relSlash(p.Root, linkPath)
	info, err := os.Lstat(linkPath)
	if errors.Is(err, os.ErrNotExist) {
		return createViewLink(linkPath, receiptPath, receiptInfo, relKey, nextLinks)
	}
	if err != nil {
		return err
	}
	return updateExistingViewLink(p, linkPath, receiptPath, relKey, info, receiptInfo, prevLinks, nextLinks, conflictLabel)
}

func createViewLink(linkPath, receiptPath string, receiptInfo os.FileInfo, relKey string, nextLinks map[string]string) error {
	if err := atomicHardlink(receiptPath, linkPath); err == nil {
		recordViewHash(receiptPath, receiptInfo, relKey, nextLinks)
		return nil
	} else if runtime.GOOS == "windows" {
		return err
	}
	rel, err := filepath.Rel(filepath.Dir(linkPath), receiptPath)
	if err != nil {
		return err
	}
	return os.Symlink(rel, linkPath)
}

func updateExistingViewLink(p Paths, linkPath, receiptPath, relKey string, info, receiptInfo os.FileInfo, prevLinks, nextLinks map[string]string, conflictLabel string) error {
	if info.Mode().IsRegular() && os.SameFile(info, receiptInfo) {
		recordViewHash(receiptPath, receiptInfo, relKey, nextLinks)
		return nil
	}
	if info.Mode()&os.ModeSymlink != 0 && isManagedSymlink(linkPath, p.TasksDir()) {
		return upgradeLegacySymlink(linkPath, receiptPath, receiptInfo, relKey, nextLinks)
	}
	if info.Mode().IsRegular() && matchesTrackedHash(linkPath, relKey, prevLinks) {
		if err := atomicHardlink(receiptPath, linkPath); err == nil {
			recordViewHash(receiptPath, receiptInfo, relKey, nextLinks)
			return nil
		}
	}
	return fmt.Errorf("%s %s already exists; preserved", conflictLabel, linkPath)
}

func upgradeLegacySymlink(linkPath, receiptPath string, receiptInfo os.FileInfo, relKey string, nextLinks map[string]string) error {
	if err := atomicHardlink(receiptPath, linkPath); err == nil {
		recordViewHash(receiptPath, receiptInfo, relKey, nextLinks)
		return nil
	}
	rel, err := filepath.Rel(filepath.Dir(linkPath), receiptPath)
	if err != nil {
		return err
	}
	if old, readErr := os.Readlink(linkPath); readErr == nil && old == rel {
		return nil
	}
	_ = os.Remove(linkPath)
	return os.Symlink(rel, linkPath)
}

func matchesTrackedHash(path, relKey string, prevLinks map[string]string) bool {
	wantHash, tracked := prevLinks[relKey]
	if !tracked {
		return false
	}
	curHash, err := fileSHA256(path)
	return err == nil && curHash == wantHash
}

func recordViewHash(receiptPath string, receiptInfo os.FileInfo, relKey string, nextLinks map[string]string) {
	if sum, err := cachedReceiptSHA256(receiptPath, receiptInfo); err == nil {
		nextLinks[relKey] = sum
	}
}

func isManagedViewFile(p Paths, path string, info os.FileInfo, receiptInfos map[string]os.FileInfo, prevLinks map[string]string) bool {
	if info.Mode()&os.ModeSymlink != 0 {
		return isManagedSymlink(path, p.TasksDir())
	}
	if !info.Mode().IsRegular() {
		return false
	}
	for _, ri := range receiptInfos {
		if os.SameFile(info, ri) {
			return true
		}
	}
	return matchesTrackedHash(path, relSlash(p.Root, path), prevLinks)
}

func isManagedSymlink(path, tasksDir string) bool {
	target, err := os.Readlink(path)
	if err != nil {
		return false
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(path), target))
	rel, err := filepath.Rel(tasksDir, resolved)
	if err != nil {
		return false
	}
	parts := strings.Split(rel, string(filepath.Separator))
	return len(parts) == 2 && SafeID(parts[0]) && parts[1] == "receipt.md"
}

func atomicHardlink(target, linkPath string) error {
	tmp, err := os.CreateTemp(filepath.Dir(linkPath), ".link-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(tmpPath)
	if err := os.Link(target, tmpPath); err != nil {
		return err
	}
	if err := atomicRename(tmpPath, linkPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func relSlash(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return filepath.ToSlash(path)
	}
	return filepath.ToSlash(rel)
}

func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func viewLinksPath(p Paths) string {
	return filepath.Join(p.State(), "view-links.json")
}

func readViewLinks(p Paths) map[string]string {
	data, err := os.ReadFile(viewLinksPath(p))
	if err != nil {
		return map[string]string{}
	}
	out := map[string]string{}
	if err := json.Unmarshal(data, &out); err != nil {
		return map[string]string{}
	}
	return out
}

func writeViewLinks(p Paths, links map[string]string) error {
	if err := os.MkdirAll(p.State(), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(links, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWrite(viewLinksPath(p), append(data, '\n'), 0600)
}
