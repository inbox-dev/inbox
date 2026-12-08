package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func ensureWorkViewDirs(p Paths, active ViewNames, groupCount map[string]int) error {
	for _, group := range active.all() {
		dir := filepath.Join(p.Root, group)
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			if active.autoHideEmpty(group) && groupCount[group] == 0 {
				continue
			}
			if err := os.Mkdir(dir, 0700); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("navigation path %s is not an owned directory", dir)
		}
	}
	return nil
}

// relocateWorkViewLinks atomically renames existing hard-linked work views
// across status buckets or background renames so editors like Obsidian follow
// the file in place instead of closing the active tab on delete+create.
func relocateWorkViewLinks(p Paths, activeGroups, cleanupGroups []string, wanted map[string]string, receiptInfos map[string]os.FileInfo) {
	seenDirs := map[string]bool{}
	allGroups := make([]string, 0, len(activeGroups)+len(cleanupGroups))
	for _, g := range append(append([]string{}, activeGroups...), cleanupGroups...) {
		if seenDirs[g] {
			continue
		}
		seenDirs[g] = true
		allGroups = append(allGroups, g)
	}
	staleByTask := map[string]string{}
	for _, group := range allGroups {
		dir := filepath.Join(p.Root, group)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".md") {
				continue
			}
			oldPath := filepath.Join(dir, entry.Name())
			if _, keep := wanted[oldPath]; keep {
				continue
			}
			info, err := os.Lstat(oldPath)
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			for taskID, ri := range receiptInfos {
				if _, already := staleByTask[taskID]; already {
					continue
				}
				if os.SameFile(info, ri) {
					staleByTask[taskID] = oldPath
					break
				}
			}
		}
	}
	if len(staleByTask) == 0 {
		return
	}
	paths := make([]string, 0, len(wanted))
	for dst := range wanted {
		paths = append(paths, dst)
	}
	sort.Strings(paths)
	for _, dst := range paths {
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		taskID := filepath.Base(filepath.Dir(wanted[dst]))
		src, ok := staleByTask[taskID]
		if !ok || src == dst {
			continue
		}
		if err := os.Rename(src, dst); err == nil {
			delete(staleByTask, taskID)
		}
	}
}
