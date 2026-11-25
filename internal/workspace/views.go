package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ViewProjector publishes navigation links for stable task data.
type ViewProjector interface {
	Sync(Paths) error
}

// ViewNames maps task states to top-level navigation directory names.
type ViewNames struct {
	Errors   string
	NeedsYou string
	Later    string
	Running  string
	Done     string
}

// ViewsForStyle returns navigation directory names for a configured view style.
// "numbered" prefixes directories by workflow priority so alphabetical file
// explorers always show actionable tasks at the top.
func ViewsForStyle(style string) ViewNames {
	if style == "numbered" {
		return ViewNames{
			Errors:   "0-error",
			NeedsYou: "0-needs-you",
			Later:    "1-later",
			Running:  "2-running",
			Done:     "3-done",
		}
	}
	return ViewNames{
		Errors:   "errors",
		NeedsYou: "needs-you",
		Later:    "later",
		Running:  "running",
		Done:     "done",
	}
}

func (v ViewNames) all() []string {
	return []string{v.Errors, v.NeedsYou, v.Later, v.Running, v.Done}
}

func (v ViewNames) groupFor(status, fault string) string {
	switch status {
	case "needs-you", "your-todo":
		if fault != "" {
			return v.Errors
		}
		return v.NeedsYou
	case "review":
		return v.Done
	case "running":
		return v.Running
	case "later":
		return v.Later
	default:
		return ""
	}
}

// AllViewDirs returns every status navigation directory name across supported styles.
func AllViewDirs() []string {
	return []string{
		"errors", "needs-you", "later", "running", "done",
		"0-error", "0-needs-you", "1-later", "2-running", "3-done",
	}
}

type PortableViewProjector struct {
	Style string
}

func (v PortableViewProjector) Sync(p Paths) error { return syncPortableViews(p, v.Style) }

// SyncViews mirrors receipt status into navigation links. Task files stay put.
// Windows uses the editor tree because ordinary symlinks may require privileges.
func SyncViews(p Paths, style ...string) error {
	selected := ""
	if len(style) > 0 {
		selected = style[0]
	}
	return (PortableViewProjector{Style: selected}).Sync(p)
}

// ViewTarget returns the active navigation symlink for a task when it exists
// and resolves to the canonical receipt, falling back to tasks/<id>/receipt.md.
func ViewTarget(p Paths, style, id, status string, meta Meta) string {
	receipt := filepath.Join(p.Task(id), "receipt.md")
	if runtime.GOOS == "windows" {
		return receipt
	}
	group := ViewsForStyle(style).groupFor(status, meta.Fault)
	if group == "" {
		return receipt
	}
	canonical, err := filepath.EvalSymlinks(receipt)
	if err != nil {
		return receipt
	}
	candidates := []string{}
	if SafeID(meta.Title) {
		candidates = append(candidates, meta.Title+".md", meta.Title+"-"+id+".md")
	}
	candidates = append(candidates, id+".md")
	for _, name := range candidates {
		candidate := filepath.Join(p.Root, group, name)
		info, statErr := os.Lstat(candidate)
		if statErr != nil || info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		if resolved, resolveErr := filepath.EvalSymlinks(candidate); resolveErr == nil && resolved == canonical {
			return candidate
		}
	}
	return receipt
}

func syncPortableViews(p Paths, style string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	tasks, err := List(p)
	if err != nil {
		return err
	}
	active := ViewsForStyle(style)
	inactive := ViewsForStyle("numbered")
	if style == "numbered" {
		inactive = ViewsForStyle("plain")
	}
	wanted := map[string]string{}
	names := map[string]int{}
	for _, task := range tasks {
		name := task.ID
		if SafeID(task.Meta.Title) {
			name = task.Meta.Title
		}
		names[name]++
	}
	for _, task := range tasks {
		group := active.groupFor(task.Status, task.Meta.Fault)
		if group == "" {
			continue
		}
		name := task.ID
		if SafeID(task.Meta.Title) {
			name = task.Meta.Title
		}
		if names[name] > 1 {
			name += "-" + task.ID
		}
		view := filepath.Join(p.Root, group, name+".md")
		receipt := filepath.Join(task.Path, "receipt.md")
		wanted[view], err = filepath.Rel(filepath.Dir(view), receipt)
		if err != nil {
			return err
		}
	}
	for _, group := range active.all() {
		dir := filepath.Join(p.Root, group)
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			if err := os.Mkdir(dir, 0700); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("navigation path %s is not an owned directory", dir)
		}
		if err := pruneViewDir(p, dir, wanted); err != nil {
			return err
		}
	}
	// Clean stale symlinks from inactive view directories (e.g. after switching
	// view_style) and remove them only if they become empty.
	cleanupDirs := append([]string{filepath.Join("needs-you", "done")}, inactive.all()...)
	for _, group := range cleanupDirs {
		dir := filepath.Join(p.Root, group)
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if err := pruneViewDir(p, dir, wanted); err != nil {
			return err
		}
		if remaining, err := os.ReadDir(dir); err == nil && len(remaining) == 0 {
			_ = os.Remove(dir)
		}
	}
	var errs []error
	paths := make([]string, 0, len(wanted))
	for path := range wanted {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		target := wanted[path]
		info, err := os.Lstat(path)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				old, err := os.Readlink(path)
				if err == nil && old == target {
					continue
				}
			}
			errs = append(errs, fmt.Errorf("navigation path %s already exists; preserved", path))
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		if err := os.Symlink(target, path); err != nil {
			errs = append(errs, err)
		}
	}
	artifacts := filepath.Join(p.Root, "artifacts")
	if _, err := os.Lstat(artifacts); errors.Is(err, os.ErrNotExist) {
		if err := os.Symlink(filepath.Join("library", "artifacts"), artifacts); err != nil {
			errs = append(errs, err)
		}
	} else if err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func pruneViewDir(p Paths, dir string, wanted map[string]string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if _, ok := wanted[path]; ok {
			continue
		}
		if !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		target, err := os.Readlink(path)
		if err != nil {
			return err
		}
		resolved := filepath.Clean(filepath.Join(dir, target))
		rel, err := filepath.Rel(filepath.Join(p.Root, "tasks"), resolved)
		parts := strings.Split(rel, string(filepath.Separator))
		if err == nil && len(parts) == 2 && SafeID(parts[0]) && parts[1] == "receipt.md" {
			if err := os.Remove(path); err != nil {
				return err
			}
		}
	}
	return nil
}
